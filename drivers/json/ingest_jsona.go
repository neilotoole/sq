package json

import (
	"bytes"
	"context"
	stdj "encoding/json"
	"io"
	"math"
	"time"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/scannerz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// DetectJSONA returns a files.TypeDetectFunc for TypeJSONA.
// Each line of input must be a valid JSON array. A single array of
// objects is reserved for JSON unless the caller explicitly selects JSONA.
func DetectJSONA(sampleSize int) files.TypeDetectFunc {
	return func(ctx context.Context, newRdrFn files.NewReaderFunc) (detected drivertype.Type,
		score float32, err error,
	) {
		log := lg.FromContext(ctx)
		start := time.Now()
		defer func() {
			log.Debug("JSONA detection complete", lga.Elapsed, time.Since(start), lga.Score, score)
		}()

		var r1, r2 io.ReadCloser

		r1, err = newRdrFn(ctx)
		if err != nil {
			return drivertype.None, 0, errz.Err(err)
		}
		defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r1)
		if cannotBeJSON(r1) {
			return drivertype.None, 0, nil
		}

		r2, err = newRdrFn(ctx)
		if err != nil {
			return drivertype.None, 0, errz.Err(err)
		}
		defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r2)

		sc := scannerz.NewScanner(ctx, r2)

		var validLines int
		var singleObjectArray bool

		for sc.Scan() {
			select {
			case <-ctx.Done():
				return drivertype.None, 0, ctx.Err()
			default:
			}

			line := sc.Bytes()
			if len(line) == 0 {
				continue
			}

			if line[0] != '[' {
				return drivertype.None, 0, nil
			}
			_, objectsOnly, decodeErr := decodeJSONARow(line)
			if decodeErr != nil {
				return drivertype.None, 0, nil
			}

			validLines++
			// A single array of objects is also a JSON document. Even with
			// a sample size of one, look for a second row in this case.
			singleObjectArray = validLines == 1 && objectsOnly
			if validLines >= sampleSize && !singleObjectArray {
				break
			}
		}

		if err = sc.Err(); err != nil {
			return drivertype.None, 0, errz.Wrap(err, "jsona")
		}

		if validLines == 0 || singleObjectArray {
			return drivertype.None, 0, nil
		}

		return drivertype.JSONA, 1.0, nil
	}
}

func ingestJSONA(ctx context.Context, job *ingestJob) error {
	log := lg.FromContext(ctx)

	predictR, err := job.newRdrFn(ctx)
	if err != nil {
		return errz.Err(err)
	}

	defer lg.WarnIfCloseError(log, lgm.CloseFileReader, predictR)

	dl := job.destGrip.SQLDriver().Dialect()
	sampleSize := job.sampleSize
	if !dl.CanWidenIngest {
		sampleSize = math.MaxInt
	}
	colKinds, readMungeFns, detectors, err := detectColKindsJSONA(ctx, predictR, sampleSize, dl.IngestDecimal)
	if err != nil {
		return err
	}

	if len(colKinds) == 0 || len(readMungeFns) == 0 {
		return errz.Errorf("import %s: number of fields is zero", drivertype.JSONA)
	}

	colNames := make([]string, len(colKinds))
	for i := range colNames {
		colNames[i] = stringz.GenerateAlphaColName(i, true)
	}

	// And now we need to create the dest table in destGrip
	tblDef := schema.NewTable(source.MonotableName, colNames, colKinds)
	db, err := job.destGrip.DB(ctx)
	if err != nil {
		return err
	}

	err = job.destGrip.SQLDriver().CreateTable(ctx, db, tblDef)
	if err != nil {
		return errz.Wrapf(err, "import %s: failed to create dest scratch table", drivertype.JSONA)
	}

	r, err := job.newRdrFn(ctx)
	if err != nil {
		return errz.Err(err)
	}
	w := libsq.NewIngestWriter(libsq.MsgIngestRecords, job.destGrip, tblDef, libsq.IngestOptions{
		Detectors:   detectors,
		MungeFuncs:  readMungeFns,
		SampleValue: maybeFloatToInt,
	})
	inserted, err := execInsertJSONA(ctx, w, tblDef, r)
	if err != nil {
		return err
	}

	log.Debug(
		"Inserted rows",
		lga.Count, inserted,
		lga.Target, source.Target(job.destGrip.Source(), tblDef.Name),
	)
	return nil
}

// execInsertJSONA sends each non-empty JSONA line to w and closes r. The writer
// samples whole floats as integers, as detectColKindsJSONA does.
func execInsertJSONA(ctx context.Context, w libsq.RecordWriter, tbl *schema.Table, r io.ReadCloser) (int64, error) {
	interrupt, closeReader := files.IngestReaderCleanup(ctx, r)
	defer closeReader()
	read := func(ctx context.Context, send func(record.Record) error) error {
		sc := scannerz.NewScanner(ctx, r)
		var lineNum int
		for sc.Scan() {
			lineNum++
			line := sc.Bytes()
			if len(line) == 0 {
				continue
			}
			if line[0] != '[' {
				return errz.New("malformed JSONA input")
			}

			rec, _, err := decodeJSONARow(line)
			if err != nil {
				return err
			}
			if len(rec) != len(tbl.Cols) {
				return errz.Errorf("jsona: inconsistent field count: expected %d but got %d at line %d",
					len(tbl.Cols), len(rec), lineNum)
			}
			if err := send(rec); err != nil {
				return err
			}
		}
		return errz.Err(sc.Err())
	}
	return libsq.WriteIngestRecords(ctx, w, tbl, interrupt, read)
}

// detectColKindsJSONA reads JSONA lines from r, and returns
// the kind of each field. The []readMungeFunc may contain a munge
// func that should be applied to each value (or the element may be nil).
// It also returns the detectors, which hold the samples, for use with
// kind.NewWidener.
func detectColKindsJSONA(ctx context.Context, r io.Reader, sampleSize int, decimals kind.DecimalRange,
) ([]kind.Kind, []kind.MungeFunc, []*kind.Detector, error) {
	var (
		totalLineCount int
		// jLineCount is the number of JSONA lines (totalLineCount minus empty lines)
		jLineCount int
		line       []byte
		kinds      []kind.Kind
		detectors  []*kind.Detector
		mungeFns   []kind.MungeFunc
	)

	sc := scannerz.NewScanner(ctx, r)
	// Once the sample is complete, another Scan could block on an open pipe
	// before the writer has even seen the first row.
	for jLineCount < sampleSize && sc.Scan() {
		select {
		case <-ctx.Done():
			return nil, nil, nil, errz.Err(ctx.Err())
		default:
		}

		line = sc.Bytes()
		totalLineCount++
		if len(line) == 0 {
			// Probably want to skip blank lines? Maybe
			continue
		}

		jLineCount++

		// Each line of JSONA must open with left bracket
		if line[0] != '[' {
			return nil, nil, nil, errz.New("jsona: line does not begin with left bracket '['")
		}

		vals, _, err := decodeJSONARow(line)
		if err != nil {
			return nil, nil, nil, err
		}

		if len(vals) == 0 {
			return nil, nil, nil, errz.Errorf("jsona: zero field count at line %d", totalLineCount)
		}

		if kinds == nil {
			kinds = make([]kind.Kind, len(vals))
			mungeFns = make([]kind.MungeFunc, len(vals))
			detectors = make([]*kind.Detector, len(vals))
			for i := range detectors {
				detectors[i] = kind.NewDetectorWithDecimal(decimals)
			}
		}

		if len(vals) != len(kinds) {
			return nil, nil, nil, errz.Errorf("jsona: inconsistent field count: expected %d but got %d at line %d",
				len(kinds), len(vals), totalLineCount)
		}

		for i, val := range vals {
			val = maybeFloatToInt(val)
			detectors[i].Sample(val)
		}
	}

	if err := sc.Err(); err != nil {
		return nil, nil, nil, errz.Wrap(err, "jsona")
	}
	if jLineCount == 0 {
		return nil, nil, nil, errz.New("jsona: empty JSONA input")
	}

	for i := range kinds {
		var err error
		kinds[i], mungeFns[i], err = detectors[i].Detect()
		if err != nil {
			return nil, nil, nil, err
		}
		kinds[i] = kind.IngestKind(kinds[i])
	}

	return kinds, mungeFns, detectors, nil
}

// decodeJSONARow decodes a row for detection, sampling and insertion. The
// boolean reports whether the row consists entirely of JSON objects.
func decodeJSONARow(line []byte) (record.Record, bool, error) {
	var fields []stdj.RawMessage
	if err := stdj.Unmarshal(line, &fields); err != nil {
		return nil, false, errz.Err(err)
	}

	rec := make(record.Record, len(fields))
	objectsOnly := len(fields) > 0
	var buf bytes.Buffer
	for i, field := range fields {
		objectsOnly = objectsOnly && field[0] == '{'
		switch field[0] {
		case '[', '{':
			// Compact the raw JSON to preserve number literals and key order.
			buf.Reset()
			if err := stdj.Compact(&buf, field); err != nil {
				return nil, false, errz.Err(err)
			}
			rec[i] = buf.String()
		case '"', 't', 'f', 'n':
			if err := stdj.Unmarshal(field, &rec[i]); err != nil {
				return nil, false, errz.Err(err)
			}
		default:
			// Decode scalar numbers without rounding integers through float64.
			n, err := normalizeNumbers(stdj.Number(field))
			if err != nil {
				return nil, false, err
			}
			rec[i] = n
		}
	}
	return rec, objectsOnly, nil
}
