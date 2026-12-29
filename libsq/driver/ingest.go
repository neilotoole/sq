package driver

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"text/template"
	"unicode"
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/templatez"
)

// OptIngestHeader specifies whether ingested data has a header row or not.
// If not set, the ingester *may* try to detect if the input has a header.
var OptIngestHeader = options.NewBool(
	"ingest.header",
	nil,
	false,
	"Ingest data has a header row",
	`Specifies whether ingested data has a header row or not.
If not set, the ingester *may* try to detect if the input has a header.
Generally it is best to leave this option unset and allow the ingester
to detect the header.`,
	options.TagSource,
	options.TagIngestMutate,
)

// DetectHeaderKinds detects column kinds for header comparison only.
// Sample each column in order, since earlier values can rule out Decimal
// and change how later numbers are parsed. UUIDs count as text and all
// numeric kinds compare alike, even when storage requires Text (gh1486).
// The result has one kind per column of the widest row; rows may be ragged
// or empty. It is an error for rows itself to be empty.
func DetectHeaderKinds(rows [][]string) ([]kind.Kind, error) {
	if len(rows) == 0 {
		return nil, errz.New("no records")
	}

	var detectors []*kind.Detector
	for _, row := range rows {
		for len(detectors) < len(row) {
			detectors = append(detectors, kind.NewHeaderDetector())
		}
		for i, v := range row {
			detectors[i].Sample(v)
		}
	}

	kinds := make([]kind.Kind, len(detectors))
	for i, d := range detectors {
		k, _, err := d.Detect()
		if err != nil {
			return nil, err
		}
		kinds[i] = HeaderDetectKind(k)
	}
	return kinds, nil
}

// DetectHeaderRow reports whether the first of the sample rows is a header
// row. The CSV and XLSX drivers use this rule.
//
// It is, if in some column the first row's value is a different kind from the
// values below it, and doesn't fit them: including it changes the kind of the
// column. These columns give no evidence either way: one whose first cell is
// blank, one that is blank below the first row, and one that is text (or UUID)
// below the first row, as any value fits text. A missing cell in a ragged row
// counts as blank.
//
// So a text value over numbers marks a header, while a number over text
// doesn't, as the number fits a text column. Nor does a date in a layout
// that differs from the dates below it, as it is still a date.
//
// If every column that has values below the first row is text, there's nothing
// to compare. The first row is then taken for a header unless it looks like
// data; see isTextHeader. That can be wrong either way: the first row of
// headerless data such as country names is taken for a header, and a real
// header with a blank name, or a name such as "2024" or "no" (a bool), isn't
// detected. The user can set OptIngestHeader.
func DetectHeaderRow(rows [][]string) (bool, error) {
	if len(rows) < 2 || len(rows[0]) == 0 {
		return false, nil
	}

	first, err := DetectHeaderKinds(rows[:1])
	if err != nil {
		return false, err
	}
	all, err := DetectHeaderKinds(rows)
	if err != nil {
		return false, err
	}
	below, err := DetectHeaderKinds(rows[1:])
	if err != nil {
		return false, err
	}

	for c := range all {
		if c >= len(first) || c >= len(below) || below[c] == kind.Text ||
			rows[0][c] == "" || !hasValueBelow(rows, c) {
			// A text column below fits any first value, and a blank column
			// gives no evidence.
			continue
		}
		if first[c] != below[c] && all[c] != below[c] {
			return true, nil
		}
	}

	return isTextHeader(rows, below)
}

// maxHeaderNameLen is the length in characters above which isTextHeader takes
// a value for data rather than a column name.
const maxHeaderNameLen = 100

// isTextHeader reports whether the first of rows is a header, for a table
// whose columns are all text below the first row. The arg below has the kinds
// of those columns, from DetectHeaderKinds, which counts UUIDs as text. A
// column with no values below the first row is ignored here, but if there are
// no other columns, or any column isn't text, the result is false.
//
// The first row is a header unless one of its values looks like data: it is
// blank or missing, is longer than maxHeaderNameLen, appears again in the same
// column, or satisfies isDataValue. Duplicate names are allowed, as they're
// common in the output of a join.
func isTextHeader(rows [][]string, below []kind.Kind) (bool, error) {
	var hasText bool
	for c := range below {
		if !hasValueBelow(rows, c) {
			continue
		}
		if below[c] != kind.Text {
			return false, nil
		}
		hasText = true
	}
	if !hasText || len(rows[0]) < len(below) {
		return false, nil
	}

	for c, v := range rows[0] {
		name := strings.TrimSpace(v)
		if name == "" || utf8.RuneCountInString(name) > maxHeaderNameLen || repeatsBelow(rows, c) {
			return false, nil
		}
		if isData, err := isDataValue(name); err != nil || isData {
			return false, err
		}
	}
	return true, nil
}

// repeatsBelow reports whether the first row's value in column c appears
// again in that column.
func repeatsBelow(rows [][]string, c int) bool {
	return slices.ContainsFunc(rows[1:], func(row []string) bool {
		return c < len(row) && row[c] == rows[0][c]
	})
}

var (
	emailRegex = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	urlRegex   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.\-]*://\S+$`)
	// expNumRegex matches a number with an exponent. The kind detector returns
	// text for one that overflows float64, such as "1e309".
	expNumRegex = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)[eE][+-]?\d+$`)

	// dateRegexes match dates and times that contain letters, in layouts that
	// the kind detector doesn't know, and so takes for text. A month and a year
	// alone, such as "Jan 2024", don't match, as that's a common column name.
	dateRegexes = []*regexp.Regexp{
		// 01/02/2024 3:04 PM, 2024-01-02 10:00:00 UTC.
		regexp.MustCompile(`^\d{1,4}[-/.]\d{1,2}[-/.]\d{1,4}[ T]+\d{1,2}:\d{2}`),
		// 3:04 PM.
		regexp.MustCompile(`(?i)^\d{1,2}:\d{2}(:\d{2})? ?[ap]\.?m\.?$`),
		// 1 Jan 2024, 1-Jan-24, 10/Oct/2023:13:55:36 +0000.
		regexp.MustCompile(`(?i)^` + weekdayPattern + `\d{1,2}(st|nd|rd|th)?[ /-]+` + monthPattern +
			`[ ,/-]+(\d{4}|\d{2})([ ,:T]+\d{1,2}:\d{2}.*)?$`),
		// Jan 2 2024, Wednesday, January 3, 2024.
		regexp.MustCompile(`(?i)^` + weekdayPattern + monthPattern +
			`[ /-]+\d{1,2}(st|nd|rd|th)?[ ,/-]+\d{4}([ ,:T]+\d{1,2}:\d{2}.*)?$`),
		// Jan 3 15:04:05, Wed Jan 3 15:04:05 UTC 2024.
		regexp.MustCompile(`(?i)^` + weekdayPattern + monthPattern + ` +\d{1,2} +\d{1,2}:\d{2}`),
	}
)

const (
	// weekdayPattern matches an optional weekday and the separator after it.
	weekdayPattern = `((mon|tues?|wed(nes)?|thu(rs?)?|fri|sat(ur)?|sun)(day)?[ ,]+)?`
	// monthPattern matches the name of a month, or its abbreviation.
	monthPattern = `(jan(uary)?|feb(ruary)?|mar(ch)?|apr(il)?|may|june?|july?|aug(ust)?|` +
		`sept?(ember)?|oct(ober)?|nov(ember)?|dec(ember)?)\.?`
)

// isDataValue reports whether s is more likely to be data than a column name:
// it is of a kind other than text (UUID included), is a date or time in another
// layout, is an email address or a URL, or has no letters, such as
// "01/02/2024", "$5.00" or a phone number.
func isDataValue(s string) (bool, error) {
	if !strings.ContainsFunc(s, unicode.IsLetter) ||
		emailRegex.MatchString(s) || urlRegex.MatchString(s) || expNumRegex.MatchString(s) {
		return true, nil
	}
	for _, re := range dateRegexes {
		if re.MatchString(s) {
			return true, nil
		}
	}

	d := kind.NewHeaderDetector()
	d.Sample(s)
	k, _, err := d.Detect()
	if err != nil {
		return false, err
	}
	return k != kind.Text, nil
}

// hasValueBelow reports whether any row after the first has a non-blank
// value in column c.
func hasValueBelow(rows [][]string, c int) bool {
	for _, row := range rows[1:] {
		if c < len(row) && row[c] != "" {
			return true
		}
	}
	return false
}

// HeaderDetectKind returns the kind that header row detection compares in
// place of k. kind.UUID counts as kind.Text, and kind.Int and kind.Decimal
// count as kind.Float. Otherwise a decimal in a headerless first row, where
// the rows below have whole numbers, would look like a header and be lost.
// Likewise, a UUID column on its own isn't evidence that free text above it is
// a header; DetectHeaderRow treats it as it would any text column. Every other
// kind is returned as is. The result is for comparison only; it is not a
// column's ingest kind.
func HeaderDetectKind(k kind.Kind) kind.Kind {
	switch k { //nolint:exhaustive
	case kind.UUID:
		return kind.Text
	case kind.Int, kind.Decimal:
		return kind.Float
	default:
		return k
	}
}

// OptIngestCache specifies whether ingested data is cached or not.
var OptIngestCache = options.NewBool(
	"ingest.cache",
	&options.Flag{
		Name:   "no-cache",
		Invert: true,
		Usage:  "Don't cache ingest data",
	},
	true,
	"Cache ingest data",
	`Specifies whether ingested data is cached or not, on a default or per-source
basis. When data is ingested from a document source, it is stored in a cache DB.
Subsequent uses of that same source will use that cached DB instead of ingesting
the data again, unless this option is set to false, in which case, the data is
ingested each time. The data of a remote source is also ingested each time if
download.cache is false.

  # Set default ingest caching behavior
  $ sq config set ingest.cache false

  # Set ingest caching behavior for a specific source
  $ sq config set --src @actor ingest.cache false`,
	options.TagSource,
)

// OptIngestSampleSize sets the initial sample size for document ingest.
var OptIngestSampleSize = options.NewInt(
	"ingest.sample-size",
	nil,
	256,
	func(i int) error {
		if i < 1 {
			return errz.Errorf("invalid value for {ingest.sample-size}: %d: must be at least 1", i)
		}
		return nil
	},
	"Initial sample size for document ingest",
	`Set the initial number of rows to sample. Must be at least 1.
CSV, TSV and Excel use this sample to detect a header row.

sq infers column types from the sample and widens columns as needed
when inserting later rows.`,
	options.TagSource,
	options.TagIngestMutate,
)

// OptIngestColRename transforms a column name in ingested data.
var OptIngestColRename = options.NewString(
	"ingest.column.rename",
	nil,
	"{{.Name}}{{with .Recurrence}}_{{.}}{{end}}",
	func(s string) error {
		return templatez.ValidTemplate("ingest.column.rename", s)
	},
	"Template to rename ingest columns",
	`This Go text template is executed on ingested column names.
Its primary purpose is to rename duplicate header column names in the
ingested data. For example, given a CSV file with header row:

  actor_id, first_name, actor_id

The default template renames the columns to:

  actor_id, first_name, actor_id_1

The fields available in the template are:

  .Name         column header name
  .Index        zero-based index of the column in the header row
  .Alpha        alphabetical index of the column, e.g. [A, B ... Z, AA, AB]
  .Recurrence   nth recurrence of the column name in the header row

For a unique column name, e.g. "first_name" above, ".Recurrence" will be 0.
For duplicate column names, ".Recurrence" will be 0 for the first instance,
then 1 for the next instance, and so on. If the resulting name is already
taken by another column, ".Recurrence" increases until the name is free.`,
	options.TagSource,
	options.TagIngestMutate,
)

// MungeIngestColNames transforms ingest data column names, per the template
// defined in the option driver.OptIngestColRename found on the context.
// It is the ingest counterpart of MungeResultColNames.
//
// For example, given a CSV file with header [actor_id, first_name, actor_id],
// the columns might be renamed to [actor_id, first_name, actor_id_1].
// A renamed column doesn't take a name that another column already has.
//
// MungeIngestColNames should be invoked by each ingester impl that may
// encounter duplicate col names in the ingest data.
func MungeIngestColNames(ctx context.Context, ogColNames []string) (colNames []string, err error) {
	if len(ogColNames) == 0 {
		return ogColNames, nil
	}

	o := options.FromContext(ctx)
	tplText := OptIngestColRename.Get(o)
	if tplText == "" {
		return ogColNames, nil
	}

	tpl, err := templatez.NewTemplate(OptIngestColRename.Key(), tplText)
	if err != nil {
		return nil, errz.Wrap(err, "config: ")
	}

	cols := newColumnRenameData(ogColNames)
	if colNames, err = renderColNames(tpl, cols); err != nil {
		return nil, err
	}
	if err = resolveColNameCollisions(tpl, cols, colNames); err != nil {
		return nil, err
	}
	return colNames, nil
}

// resolveColNameCollisions changes, in colNames, each renamed duplicate whose
// new name another column already has. Given header [id, id, id_1], the default
// template renames the second column to "id_1" too. Increasing the column's
// Recurrence until its name is free gives [id, id_2, id_1]. Names are compared
// without regard to case, as in newColumnRenameData. A column whose name can't
// be made unique, such as when the template doesn't use Recurrence, is left as
// it was.
//
// The args cols and colNames are parallel: colNames is cols rendered with tpl.
func resolveColNameCollisions(tpl *template.Template, cols []columnRenameTemplateData, colNames []string) error {
	// Columns that aren't duplicates keep their names, wherever they are.
	taken := make(map[string]bool, len(cols))
	for i := range cols {
		if cols[i].Recurrence == 0 {
			taken[strings.ToLower(colNames[i])] = true
		}
	}

	for i := range cols {
		if cols[i].Recurrence == 0 {
			continue
		}

		// There are fewer than len(cols) other names to avoid, so if Recurrence
		// changes the name, one of this many tries is free.
		candidate := cols[i]
		name := colNames[i]
		for range cols {
			if !taken[strings.ToLower(name)] {
				colNames[i] = name
				break
			}
			candidate.Recurrence++
			names, err := renderColNames(tpl, []columnRenameTemplateData{candidate})
			if err != nil {
				return err
			}
			name = names[0]
		}
		taken[strings.ToLower(colNames[i])] = true
	}
	return nil
}

// IngestColChange describes a column whose kind changes during ingest.
type IngestColChange struct {
	Name string
	From kind.Kind
	To   kind.Kind
}

// AlterIngestColKinds applies all changes for a row before inserting it.
// When a sample contained only blanks, the column was created as Text.
// Apply the same blank handling as DefaultInsertMungeFunc. A native UUID
// column needs NULL, while a UUID stored as text can keep an empty string.
func AlterIngestColKinds(ctx context.Context, drvr SQLDriver, db sqlz.DB, tbl string,
	changes []IngestColChange, keepEmpty bool,
) error {
	dialect := drvr.Dialect()
	enquote := dialect.Enquote
	names := make([]string, len(changes))
	kinds := make([]kind.Kind, len(changes))
	for i, c := range changes {
		names[i], kinds[i] = c.Name, c.To
		if c.From != kind.Text || c.To == kind.Text || (keepEmpty && slices.Contains(dialect.TextKinds, c.To)) {
			continue
		}

		col := enquote(c.Name)
		q := "UPDATE " + enquote(tbl) + " SET " + col + " = NULL WHERE " + col + " = ''"
		if _, err := db.ExecContext(ctx, q); err != nil {
			return errz.Wrapf(err, "ingest: set blank values of column {%s.%s} to null", tbl, c.Name)
		}
	}

	if err := drvr.AlterTableColumnKinds(ctx, db, tbl, names, kinds); err != nil {
		return err
	}
	lg.FromContext(ctx).Debug("Widened column kinds to fit values after the ingest sample",
		lga.Table, tbl, lga.Col, names, lga.Kind, kinds)
	return nil
}
