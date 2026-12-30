package driver

import (
	"context"
	"regexp"
	"slices"
	"strconv"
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
	"github.com/neilotoole/sq/libsq/driver/internal/headermodel"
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
to detect the header. But if every column is text and there's no header, set
it to false: otherwise the first row can be taken for the column names.`,
	options.TagSource,
	options.TagIngestMutate,
)

// DetectHeaderKinds detects column kinds for header comparison only.
// Sample each column in order, since earlier values can rule out Decimal
// and change how later numbers are parsed. UUIDs count as text and all
// numeric kinds compare alike, even when storage requires Text (gh1486).
// Numbers such as "23,045" and "$5" count as numbers here; see plainNumber.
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
			if strings.TrimSpace(v) == "" {
				v = "" // Only spaces: blank, rather than text.
			}
			detectors[i].Sample(plainNumber(v))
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

// formattedNumberRegex matches a number that has separators between thousands,
// a dollar sign or a percent sign, but also one without these.
var formattedNumberRegex = regexp.MustCompile(
	`^\s*[+-]?\s*\$?\s*(\d{1,3}(,\d{3})+|\d+)?(\.\d+)?\s*%?\s*$`,
)

// plainNumber returns s without its formatting if it's a number such as
// "23,045", "$5" or "12%". Any other value is returned as is. The ingesters store
// such numbers as text, but a name over them is as good a sign of a header row as
// it is over plain numbers.
func plainNumber(s string) string {
	const marks = ",$% "
	if !strings.ContainsAny(s, marks) || !strings.ContainsFunc(s, unicode.IsDigit) ||
		!formattedNumberRegex.MatchString(s) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(marks, r) {
			return -1
		}
		return r
	}, s)
}

// DetectHeaderRow reports whether the first of the sample rows is a header
// row. The CSV and XLSX drivers use this.
//
// Some samples are clear enough for a rule. There's no header row if there are no
// values below the first row, or if every column is text and the first row has a
// date, an email address, a URL, a null marker or a number with an exponent; see
// isSureData. It is a header
// row if only its first value is blank, over a column that counts up by one, or
// if it has consecutive years as names; see hasRowNumbers and hasYearNames.
//
// Otherwise a small model decides, from how the first row differs from the rows
// below it, and from what headerEvidence finds. See package headermodel.
//
// That can be wrong either way, mostly if every column is text and there are few
// rows. The user can set OptIngestHeader.
func DetectHeaderRow(rows [][]string) (bool, error) {
	if len(rows) < 2 || len(rows[0]) == 0 || !hasAnyValueBelow(rows) {
		return false, nil
	}
	if hasRowNumbers(rows) {
		return true, nil
	}

	ev, err := headerEvidence(rows)
	if err != nil {
		return false, err
	}
	if ev != headermodel.OtherKind && hasYearNames(rows) {
		return true, nil
	}
	if ev.IsAllText() && slices.ContainsFunc(rows[0], isSureData) {
		return false, nil
	}
	return headermodel.IsHeader(rows, ev)
}

// headerEvidence compares the kinds of the values in the first row with those of
// the values below it.
//
// The result is headermodel.OtherKind if in some column the first row's value is
// a different kind from the values below it, and doesn't fit them: including it
// changes the kind of the column. A percentage above plain numbers counts too.
// These columns give no evidence either way: one whose first cell is blank, one
// that is blank below the first row, and one that is text (or UUID) below the
// first row, as any value fits text. A missing cell in a ragged row counts as
// blank.
//
// So a text value over numbers is evidence for a header row, while a number over
// text isn't, as the number fits a text column. Nor is a date in a layout that
// differs from the dates below it, as it is still a date.
//
// If every column that has values below the first row is text, there's nothing to
// compare, and the result depends on the first row; see textEvidence. In any
// other case, it's headermodel.SameKinds.
func headerEvidence(rows [][]string) (headermodel.Evidence, error) {
	first, err := DetectHeaderKinds(rows[:1])
	if err != nil {
		return 0, err
	}
	all, err := DetectHeaderKinds(rows)
	if err != nil {
		return 0, err
	}
	below, err := DetectHeaderKinds(rows[1:])
	if err != nil {
		return 0, err
	}

	isAllText := len(rows[0]) >= len(below)
	for c := range below {
		if !hasValueBelow(rows, c) || below[c] == kind.Text {
			continue
		}
		isAllText = false
		if c < len(rows[0]) && strings.TrimSpace(rows[0][c]) != "" &&
			((first[c] != below[c] && all[c] != below[c]) || isOnlyPercent(rows, c)) {
			return headermodel.OtherKind, nil
		}
	}
	if !isAllText {
		return headermodel.SameKinds, nil
	}
	return textEvidence(rows)
}

// isOnlyPercent reports whether the first row has a percentage in column c, and
// no other row does. That's a name, such as "25%" for a quartile.
func isOnlyPercent(rows [][]string, c int) bool {
	for i, row := range rows {
		if isPercent := c < len(row) && strings.HasSuffix(strings.TrimSpace(row[c]), "%"); isPercent != (i == 0) {
			return false
		}
	}
	return true
}

// hasRowNumbers reports whether the first row has a name for every column but
// the first, and the first column counts up by one. That's how pandas and R
// write a table with its row numbers.
func hasRowNumbers(rows [][]string) bool {
	if len(rows) < 3 || len(rows[0]) < 2 {
		return false
	}
	for c, v := range rows[0] {
		if isBlank := strings.TrimSpace(v) == ""; isBlank != (c == 0) {
			return false
		}
	}
	var last int
	for i, row := range rows[1:] {
		if len(row) == 0 {
			return false
		}
		n, err := strconv.Atoi(strings.TrimSpace(row[0]))
		if err != nil || (i > 0 && n != last+1) {
			return false
		}
		last = n
	}
	return true
}

// hasYearNames reports whether two neighbors in the first row are consecutive
// years, over columns that don't hold years themselves. A table with a column
// per year has such names.
func hasYearNames(rows [][]string) bool {
	year := func(s string) (int, bool) {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		return n, err == nil && n >= 1900 && n <= 2100
	}
	holdsYears := func(c int) bool {
		var years, filled int
		for _, row := range rows[1:] {
			if c >= len(row) || strings.TrimSpace(row[c]) == "" {
				continue
			}
			filled++
			if _, ok := year(row[c]); ok {
				years++
			}
		}
		return 2*years >= filled // Also if the column is blank.
	}

	for c := 1; c < len(rows[0]); c++ {
		a, okA := year(rows[0][c-1])
		b, okB := year(rows[0][c])
		if okA && okB && (b-a == 1 || a-b == 1) && !holdsYears(c-1) && !holdsYears(c) {
			return true
		}
	}
	return false
}

// maxHeaderNameLen is the length in characters above which textEvidence takes
// a value for data rather than a column name.
const maxHeaderNameLen = 100

// textEvidence is headerEvidence for a table whose columns are all text below the
// first row. The result is headermodel.OddName if a value in the first row is
// blank, is longer than maxHeaderNameLen, has no letters, such as "01/02/2024",
// "$5.00" or a phone number, or is of a kind other than text, such as "no".
// Duplicate names don't count, as they're common in the output of a join.
func textEvidence(rows [][]string) (headermodel.Evidence, error) {
	for _, v := range rows[0] {
		name := plainSpaces(v)
		if utf8.RuneCountInString(name) > maxHeaderNameLen || !strings.ContainsFunc(name, unicode.IsLetter) {
			return headermodel.OddName, nil
		}

		d := kind.NewHeaderDetector()
		d.Sample(name)
		k, _, err := d.Detect()
		if err != nil {
			return 0, err
		}
		if k != kind.Text {
			return headermodel.OddName, nil
		}
	}
	for c := range rows[0] {
		if repeatsBelow(rows, c) {
			return headermodel.Repeats, nil
		}
	}
	return headermodel.AllText, nil
}

// plainSpaces returns s without the space around it, and with every other kind
// of space replaced by ' '. Some locales write a narrow no-break space (U+202F)
// between a time and "PM".
func plainSpaces(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, s))
}

// repeatsBelow reports whether the first row's value in column c appears
// again in that column, ignoring any space around the values.
func repeatsBelow(rows [][]string, c int) bool {
	name := strings.TrimSpace(rows[0][c])
	return slices.ContainsFunc(rows[1:], func(row []string) bool {
		return c < len(row) && strings.TrimSpace(row[c]) == name
	})
}

var (
	emailRegex = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	urlRegex   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.\-]*://\S+$`)
	// expNumRegex matches a number with an exponent. The kind detector returns
	// text for one that overflows float64, such as "1e309".
	expNumRegex = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)[eE][+-]?\d+$`)
	// nullRegex matches the ways that exports commonly write a null.
	nullRegex = regexp.MustCompile(`^(?i:null|n/a|\\n)$`)
	dateRegex = newDateRegex()
)

// newDateRegex returns a regex for dates and times that contain letters, in
// layouts that the kind detector doesn't know, and so takes for text.
//
// A date and a time with seconds is a timestamp, whatever follows it, such as
// a time zone or a log message. Otherwise, the whole value must match, so
// "2024-01-02 10:00 to 11:00" doesn't. These don't match either, as they're
// common column names: a month and a year, such as "Jan 2024", and an hour,
// such as "9am". Only English names of months and weekdays are known.
func newDateRegex() *regexp.Regexp {
	const (
		weekday = `((mon|tues?|wed(nes)?|thu(rs?)?|fri|sat(ur)?|sun)(day)?[ ,]+)?`
		month   = `(jan(uary)?|feb(ruary)?|mar(ch)?|apr(il)?|may|june?|july?|aug(ust)?|` +
			`sept?(ember)?|oct(ober)?|nov(ember)?|dec(ember)?)\.?`
		day  = `\d{1,2}(st|nd|rd|th)?`
		year = `(\d{4}|\d{2})`
		date = `(` +
			`\d{1,4}[-/.]\d{1,2}[-/.]\d{1,4}|` + // 01/02/2024
			day + `[ ./-]*` + month + `[ ,/-]*` + year + `|` + // 1 Jan 2024, 02JAN24
			month + `[ /-]+` + day + `[ ,/-]+` + year + `|` + // January 2, 2024
			`\d{4}[ ./-]*` + month + `[ ./-]*` + day + // 2024-Jan-02
			`)`
		dateTimeSep = `([ ,:t]+| at )`

		clock  = `\d{1,2}([:.]\d{2}){1,2}([:.,]\d+)?( ?[ap]\.?m\.?)?` // 15:04, 3:04:05 PM
		hour   = `\d{1,2} ?[ap]\.?m\.?`                               // 3 PM
		offset = `(utc|gmt)?[+-]\d{1,2}(:?\d{2})?`
		// After a date, any abbreviation in capitals is taken for a zone.
		zone = `( ?` + offset + `)?( ?(z|(?-i:[A-Z]{2,5})|[a-z]+(/[a-z_]+)+))?`
		// On its own, a time is more likely to be part of a name, such as
		// "09:00 MON", so only the best-known zones count.
		clockZone = `( ?(z|` + offset + `|utc|gmt|[ecmp][sd]t))?`
	)

	return regexp.MustCompile(`^(?i:` +
		weekday + date + dateTimeSep + `\d{1,2}[:.]\d{2}[:.]\d{2}(\D.*)?|` +
		weekday + date + `(` + dateTimeSep + `(` + clock + `|` + hour + `)` + zone + `)?|` +
		weekday + month + ` +\d{1,2} +` + clock + zone + `( \d{4})?|` + // Jan 3 15:04:05 UTC 2024
		clock + clockZone + `|` +
		`\d{8}t\d{4,6}(\.\d+)?(z|` + offset + `)?` + // 20240102T100000Z
		`)$`)
}

// isSureData reports whether s is something that isn't used as a column name: a
// date or time in a layout that the kind detector doesn't know, a null marker such
// as "NULL" or "N/A", an email address, a URL, or a number with an exponent.
func isSureData(s string) bool {
	s = plainSpaces(s)
	return emailRegex.MatchString(s) || urlRegex.MatchString(s) || expNumRegex.MatchString(s) ||
		nullRegex.MatchString(s) || dateRegex.MatchString(s)
}

// hasAnyValueBelow reports whether any row after the first has a value that isn't
// blank.
func hasAnyValueBelow(rows [][]string) bool {
	for _, row := range rows[1:] {
		for _, v := range row {
			if strings.TrimSpace(v) != "" {
				return true
			}
		}
	}
	return false
}

// hasValueBelow reports whether any row after the first has a non-blank
// value in column c. A cell that has only spaces counts as blank.
func hasValueBelow(rows [][]string, c int) bool {
	for _, row := range rows[1:] {
		if c < len(row) && strings.TrimSpace(row[c]) != "" {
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
then 1 for the next instance, and so on. If another column already has the
resulting name, ".Recurrence" increases until the name is free. It increases
at most as many times as there are columns.`,
	options.TagSource,
	options.TagIngestMutate,
)

// MungeIngestColNames transforms ingest data column names, per the template
// defined in the option driver.OptIngestColRename found on the context.
// It is the ingest counterpart of MungeResultColNames.
//
// For example, given a CSV file with header [actor_id, first_name, actor_id],
// the columns might be renamed to [actor_id, first_name, actor_id_1].
// If two names are still the same after that, .Recurrence is increased for the
// later one until its name is free.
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

// resolveColNameCollisions changes colNames so that no two are the same,
// ignoring case, if tpl allows it. For example, given header [id, id, id_1],
// the default template renames the second column to "id_1" too. Increasing the
// column's Recurrence until its name is free gives [id, id_2, id_1].
//
// A column whose name was unique in the header, that is, one whose Recurrence
// is 0, takes precedence over a renamed duplicate. Among equals, the first
// column does. Each column gets as many tries as there are columns, which is
// enough if tpl gives a different name for each Recurrence. If none is free,
// such as when tpl doesn't use Recurrence, the name is left as it was.
//
// The args cols and colNames are parallel: colNames is cols rendered with tpl.
func resolveColNameCollisions(tpl *template.Template, cols []columnRenameTemplateData, colNames []string) error {
	taken := make(map[string]bool, len(cols))
	claim := func(i int, name string) bool {
		key := strings.ToLower(name)
		if taken[key] {
			return false
		}
		taken[key] = true
		colNames[i] = name
		return true
	}

	var pending []int
	for i := range cols {
		if cols[i].Recurrence > 0 || !claim(i, colNames[i]) {
			pending = append(pending, i)
		}
	}

	for _, i := range pending {
		candidate := cols[i]
		claimed := claim(i, colNames[i])
		for try := 0; !claimed && try < len(cols); try++ {
			candidate.Recurrence++
			names, err := renderColNames(tpl, []columnRenameTemplateData{candidate})
			if err != nil {
				return err
			}
			claimed = claim(i, names[0])
		}
	}
	return nil
}

// IngestColChange describes a column whose kind changes during ingest.
type IngestColChange struct {
	Name string
	From kind.Kind
	To   kind.Kind
}

// ConvertIngestBools has drvr convert the strings in the named boolean columns
// of tbl to booleans, if drvr is an IngestBoolConverter. Call it after the last
// row is written, and before the commit. It can't be done sooner: if a later
// value changes a column to text, the column must have each value as it was in
// the source, such as "TRUE" or "F".
func ConvertIngestBools(ctx context.Context, drvr SQLDriver, db sqlz.DB, tbl string, colNames []string) error {
	c, ok := drvr.(IngestBoolConverter)
	if !ok || len(colNames) == 0 {
		return nil
	}
	return c.ConvertIngestBools(ctx, db, tbl, colNames)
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
