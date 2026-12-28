package csv

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// OptEmptyAsNull determines if an empty CSV field is treated as NULL
// or as the zero value for the kind of that field.
var OptEmptyAsNull = options.NewBool(
	"driver.csv.empty-as-null",
	nil,
	true,
	"Treat ingest empty CSV fields as NULL",
	`When true, empty CSV fields are treated as NULL. When false,
the zero value for that type is used, e.g. empty string or 0.`,
	options.TagSource,
	options.TagIngestMutate,
	string(drivertype.CSV),
	string(drivertype.TSV),
)

// OptDelim specifies the CSV delimiter to use. It applies to TSV sources too;
// see OptDelimTSV.
var OptDelim = newOptDelim(delimCommaKey)

// OptDelimTSV is OptDelim as it applies to a TSV source: it has the same key,
// but its default is "tab". It isn't registered; code that lists the options
// of a TSV source uses it in place of OptDelim, so that the default it shows
// is the delimiter the TSV driver actually uses.
var OptDelimTSV = newOptDelim(delimTabKey)

func newOptDelim(defaultDelim string) options.String {
	return options.NewString(
		"driver.csv.delim",
		nil,
		defaultDelim,
		nil,
		"Delimiter for ingest CSV data",
		`Delimiter to use for CSV and TSV files. Default is "comma" for CSV and
"tab" for TSV. The value is one of comma, space, pipe, tab, colon, semi or
period, or a single ASCII character such as "|", other than a double quote,
CR or LF.`,
		options.TagSource,
		options.TagIngestMutate,
		string(drivertype.CSV),
		string(drivertype.TSV),
	)
}

// OptTextColumns names the CSV columns whose values are ingested as text,
// without detecting their kind.
var OptTextColumns = options.NewString(
	"driver.csv.text-columns",
	nil,
	"",
	nil,
	"Ingest these CSV columns as text",
	`Comma-separated names of CSV columns whose values are ingested as text,
instead of detecting each column's kind. Use it for identifiers such as 001 or
9876543210987654, which look like numbers but whose leading zeros or digits
matter. The kinds of the other columns are still detected. An empty field in
a named column is ingested per driver.csv.empty-as-null.

A name is matched against the column names after ingest.column.rename is
applied: the columns of data without a header row are named A, B, C, etc.
Spaces around a name are ignored. A name that isn't a column is an error.

  $ sq --driver.csv.text-columns=ExternalID '.data' < inventory.csv
  $ sq config set --src @inventory driver.csv.text-columns ExternalID,Zip`,
	options.TagSource,
	options.TagIngestMutate,
	string(drivertype.CSV),
	string(drivertype.TSV),
)

// ingestCSV loads the src CSV data into destGrip.
func (d *driveri) ingestCSV(ctx context.Context, src *source.Source, destGrip driver.Grip) error {
	log := lg.FromContext(ctx)
	startUTC := time.Now().UTC()

	dialect := destGrip.SQLDriver().Dialect()
	open := func(ctx context.Context) (io.ReadCloser, error) {
		return d.files.NewReader(ctx, src, true)
	}
	if !dialect.CanWidenIngest {
		twoPass, cleanup, err := d.files.TwoPassReader(ctx, src)
		if err != nil {
			return err
		}
		defer cleanup()
		open = twoPass
	}
	rc, err := open(ctx)
	if err != nil {
		return err
	}

	interrupt, closeReader := files.IngestReaderCleanup(ctx, rc)
	defer closeReader()

	delim, err := getDelimiter(src)
	if err != nil {
		return err
	}

	cr := newCSVReader(rc, delim)

	sampleSize := driver.OptIngestSampleSize.Get(src.Options)
	if driver.OptIngestHeader.Get(src.Options) && sampleSize < math.MaxInt {
		// An explicit header row doesn't count toward the sample. Otherwise,
		// with a sample size of 1, the sample would hold only the header, and
		// every column would be typed as text.
		sampleSize++
	}

	recs, err := readRecords(cr, sampleSize)
	if err != nil {
		return err
	}

	if len(recs) == 0 {
		return driver.NewEmptyDataError("csv: source {%s} has no data", src.Handle)
	}

	headerPresent, err := hasHeaderRow(ctx, recs, src.Options)
	if err != nil {
		return err
	}

	var header []string
	if headerPresent {
		header = recs[0]

		// We're done with the first row
		recs = recs[1:]
	} else {
		// The CSV file does not have a header record. We will generate
		// col names [A,B,C...].
		header = make([]string, len(recs[0]))
		for i := range recs[0] {
			header[i] = stringz.GenerateAlphaColName(i, false)
		}
	}

	if header, err = driver.MungeIngestColNames(ctx, header); err != nil {
		return err
	}

	var (
		kinds     []kind.Kind
		mungers   []kind.MungeFunc
		detectors []*kind.Detector
	)
	if len(recs) == 0 {
		// The source holds only a header row: the sample would otherwise
		// include at least one data row. There are no values to detect kinds
		// from, so ingest an empty table of text columns, as the xlsx driver
		// does for a header-only sheet.
		kinds = make([]kind.Kind, len(header))
		for i := range kinds {
			kinds[i] = kind.Text
		}
		mungers = make([]kind.MungeFunc, len(header))
	} else {
		var rest *csv.Reader
		if !dialect.CanWidenIngest {
			rest = cr
		}
		kinds, mungers, detectors, err = detectColKinds(ctx, recs, rest, dialect.IngestDecimal)
		if err != nil {
			return err
		}
	}

	if !dialect.CanWidenIngest {
		replay, openErr := open(ctx)
		if openErr != nil {
			return openErr
		}
		defer replay.Close()
		cr = newCSVReader(replay, delim)
		if headerPresent {
			if _, err = cr.Read(); err != nil {
				return errz.Err(err)
			}
		}
		recs = nil
	}

	textCols, err := textColumns(header, OptTextColumns.Get(src.Options))
	if err != nil {
		return err
	}
	for _, i := range textCols {
		// The column's values are inserted as they are, and it never widens.
		kinds[i] = kind.Text
		mungers[i] = nil
		if detectors != nil {
			detectors[i] = nil
		}
	}

	// And now we need to create the dest table in scratchDB
	tblDef := schema.NewTable(source.MonotableName, header, kinds)

	db, err := destGrip.DB(ctx)
	if err != nil {
		return err
	}

	err = destGrip.SQLDriver().CreateTable(ctx, db, tblDef)
	if err != nil {
		return errz.Wrap(err, "csv: failed to create dest scratch table")
	}

	emptyAsNull := OptEmptyAsNull.Get(src.Options)
	w := libsq.NewIngestWriter(libsq.MsgIngestRecords, destGrip, tblDef, libsq.IngestOptions{
		Detectors:  detectors,
		MungeFuncs: mungers,
		KeepEmpty:  !emptyAsNull,
	})
	inserted, err := execInsert(ctx, w, tblDef, emptyAsNull, recs, cr, interrupt)
	if err != nil {
		return err
	}

	log.Info(
		"Ingested rows",
		lga.Count, inserted,
		lga.Elapsed, time.Since(startUTC).Round(time.Millisecond),
		lga.Target, source.Target(destGrip.Source(), tblDef.Name),
	)
	return nil
}

// textColumns returns the index in header of each column named by names, a
// comma-separated list, per OptTextColumns. It returns an error if a name
// isn't in header.
func textColumns(header []string, names string) ([]int, error) {
	var cols []int
	for name := range strings.SplitSeq(names, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}

		i := slices.Index(header, name)
		if i < 0 {
			return nil, errz.Errorf("csv: {%s}: no column {%s}: columns are: %s",
				OptTextColumns.Key(), name, strings.Join(header, ", "))
		}
		cols = append(cols, i)
	}
	return cols, nil
}

const (
	delimCommaKey  = "comma"
	delimComma     = ','
	delimSpaceKey  = "space"
	delimSpace     = ' '
	delimPipeKey   = "pipe"
	delimPipe      = '|'
	delimTabKey    = "tab"
	delimTab       = '\t'
	delimColonKey  = "colon"
	delimColon     = ':'
	delimSemiKey   = "semi"
	delimSemi      = ';'
	delimPeriodKey = "period"
	delimPeriod    = '.'
)

// NamedDelims returns the named delimiters, such as [comma, tab, pipe...].
func NamedDelims() []string {
	return []string{
		delimCommaKey,
		delimTabKey,
		delimSemiKey,
		delimColonKey,
		delimSpaceKey,
		delimPipeKey,
		delimPeriodKey,
	}
}

// namedDelimiters is map of named delimiter strings to
// rune value. For example, "comma" maps to ',' and "pipe" maps to '|'.
var namedDelimiters = map[string]rune{
	delimCommaKey:  delimComma,
	delimSpaceKey:  delimSpace,
	delimPipeKey:   delimPipe,
	delimTabKey:    delimTab,
	delimColonKey:  delimColon,
	delimSemiKey:   delimSemi,
	delimPeriodKey: delimPeriod,
}

// getDelimiter returns the delimiter for src: the value of driver.csv.delim in
// src.Options, or the default for the source's driver type ("tab" for TSV,
// "comma" otherwise) if the option is absent or null.
func getDelimiter(src *source.Source) (rune, error) {
	opt := OptDelim
	if src.Type() == drivertype.TSV {
		opt = OptDelimTSV
	}

	val := opt.Get(src.Options)
	if len(val) == 1 {
		r, _ := utf8.DecodeRuneInString(val)
		return r, nil
	}

	r, ok := namedDelimiters[val]
	if !ok {
		return 0, errz.Errorf("unknown delimiter constant {%s}", val)
	}

	return r, nil
}

func newCSVReader(r io.Reader, delim rune) *csv.Reader {
	// We add the CR filter reader to deal with CSV files exported
	// from Excel which can have the DOS-style \r EOL markers.
	cr := csv.NewReader(&crFilterReader{r: skipBOM(r)})
	cr.Comma = delim
	return cr
}

// utf8BOM is the UTF-8 byte order mark, which some tools (notably Excel's
// "CSV UTF-8" export) write at the start of a file.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// skipBOM returns a reader that yields the contents of r without a leading
// UTF-8 byte order mark. Otherwise the BOM would become part of the first
// field, e.g. the first column name, and a quoted first field would be
// rejected by the CSV parser.
func skipBOM(r io.Reader) io.Reader {
	br := bufio.NewReader(r)
	if b, err := br.Peek(len(utf8BOM)); err == nil && bytes.Equal(b, utf8BOM) {
		_, _ = br.Discard(len(utf8BOM))
	}
	return br
}

// crFilterReader is a reader whose Read method converts
// standalone carriage return '\r' bytes to newline '\n'.
// CRLF "\r\n" sequences are untouched.
// This is useful for reading from DOS format, e.g. a TSV
// file exported by Microsoft Excel.
type crFilterReader struct {
	r io.Reader
}

func (r *crFilterReader) Read(p []byte) (n int, err error) {
	n, err = r.r.Read(p)

	for i := 0; i < n; i++ {
		if p[i] == 13 {
			if i+1 < n && p[i+1] == 10 {
				continue // it's \r\n
			}
			// it's just \r by itself, replace
			p[i] = 10
		}
	}

	return n, err
}

// readRecords reads a maximum of n records from cr.
func readRecords(cr *csv.Reader, n int) ([][]string, error) {
	// Don't preallocate from n: it's user-configured, and may be far larger
	// than the input, or too large to allocate at all.
	recs := make([][]string, 0, min(n, 1024))

	for range n {
		rec, err := cr.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return recs, nil
			}

			return nil, errz.Err(err)
		}
		recs = append(recs, rec)
	}

	return recs, nil
}
