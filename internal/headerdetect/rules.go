package headerdetect

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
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
			switch {
			case strings.TrimSpace(v) == "":
				v = "" // Only spaces: blank, rather than text.
			case isLongText(v):
				v = "text" // The same kind, but much faster to detect.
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

// numberChars are the characters of a number, with its formatting.
const numberChars = "0123456789+-.,$% \t\n\f\r"

// isLongText reports whether s is text because it's too long to be a number or a
// time. The kind detector would try s as a time in every layout that it knows, and
// each try copies s into an error. That's slow for a value such as the outline of
// a map.
//
// A number only has numberChars and an exponent. A time can be this long only if
// it has many digits in a fraction of a second, or many spaces.
func isLongText(s string) bool {
	if len(s) <= 100 {
		return false
	}
	var run int // How many digits and spaces there are in a row.
	var isOther bool
	for _, r := range s {
		if r == ' ' || (r >= '0' && r <= '9') {
			if run++; run > 20 {
				return false
			}
			continue
		}
		run = 0
		isOther = isOther || (r != 'e' && r != 'E' && !strings.ContainsRune(numberChars, r))
	}
	return isOther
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
	const marks = ",$% \t\n\f\r"
	// Checking the bytes is much faster than the regex, which most text would fail.
	for i := range len(s) {
		if !strings.ContainsRune(numberChars, rune(s[i])) {
			return s
		}
	}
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

// headerEvidence compares the kinds of the values in the first row with those of
// the values below it.
//
// The result is OtherKind if in some column the first row's value is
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
// other case, it's SameKinds.
func headerEvidence(rows [][]string) (Evidence, error) {
	first, err := DetectHeaderKinds(rows[:1])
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
		if c >= len(rows[0]) || strings.TrimSpace(rows[0][c]) == "" || isNullMarker(rows[0][c]) {
			continue
		}
		if isOnlyPercent(rows, c) {
			return OtherKind, nil
		}
		if first[c] == below[c] {
			continue
		}
		all, err := columnKind(rows, c)
		if err != nil {
			return 0, err
		}
		if all != below[c] {
			return OtherKind, nil
		}
	}
	if !isAllText {
		return SameKinds, nil
	}
	return textEvidence(rows)
}

// columnKind returns the kind of column c of rows, as DetectHeaderKinds does.
func columnKind(rows [][]string, c int) (kind.Kind, error) {
	column := make([][]string, 0, len(rows))
	for _, row := range rows {
		if c < len(row) {
			column = append(column, row[c:c+1])
		}
	}
	kinds, err := DetectHeaderKinds(column)
	if err != nil {
		return kind.Unknown, err
	}
	return kinds[0], nil
}

// isNullMarker reports whether s is a common way to write a null, such as "N/A".
func isNullMarker(s string) bool {
	return nullRegex.MatchString(plainSpaces(s))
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
// the first, and the first column counts up by one from 0 or 1. That's how pandas
// and R write a table with its row numbers. If it starts at another number, the
// first row can be a record whose own number is missing.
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
		if err != nil || (i == 0 && n != 0 && n != 1) || (i > 0 && n != last+1) {
			return false
		}
		last = n
	}
	return true
}

// minYearNames is how many consecutive years in the first row are sure to be
// names. Two neighbors can also be two counts that happen to look like years, so
// the model decides about those.
const minYearNames = 3

// hasYearNames reports whether the first row has at least minYearNames
// consecutive years in neighboring columns, over columns that don't hold years
// themselves. A table with a column per year has such names.
func hasYearNames(rows [][]string) bool {
	year := func(s string) (int, bool) {
		s = strings.TrimSpace(s)
		n, err := strconv.Atoi(s)
		return n, err == nil && len(s) == 4 && n >= 1900 && n <= 2100 // Not "+2024".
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

	// run is how many years up to column c go up, or down, by one each.
	var run, last, step int
	for c, v := range rows[0] {
		y, ok := year(v)
		if !ok || holdsYears(c) {
			run = 0
			continue
		}
		switch d := y - last; {
		case run == 0 || (d != 1 && d != -1):
			run = 1
		case run == 1 || d == step:
			run, step = run+1, d
		default:
			run, step = 2, d // The run turns around, and starts at the last year.
		}
		last = y
		if run >= minYearNames {
			return true
		}
	}
	return false
}

// minStepNames is how many numbers in the first row that go up by the same step
// are sure to be names, if something else stands out too.
const minStepNames = 3

// hasStepNames reports whether the first row has at least minStepNames whole
// numbers in neighboring columns that go up by the same step, such as 1, 2, 3 or
// 5, 10, 15, and no other number. A table with a column per month, week or hour
// has such names. They can also be values, so this is only sure if ev is
// OtherKind. In a row of data with more numbers, such a run is often chance.
func hasStepNames(rows [][]string) bool {
	var nums []int
	lastCol := -1
	for c, v := range rows[0] {
		v = strings.TrimSpace(v)
		n, err := strconv.Atoi(v)
		if err != nil {
			if _, err = strconv.ParseFloat(v, 64); err == nil {
				return false
			}
			continue
		}
		if len(nums) > 0 && c != lastCol+1 {
			return false
		}
		nums, lastCol = append(nums, n), c
	}
	if len(nums) < minStepNames || nums[1] <= nums[0] {
		return false
	}
	for i := 2; i < len(nums); i++ {
		if nums[i]-nums[i-1] != nums[1]-nums[0] {
			return false
		}
	}
	return true
}

// minPercentNames is how many values that end in "%" are sure to be names. A
// single one can also be a value that only the first record has written so.
const minPercentNames = 2

// hasPercentNames reports whether at least minPercentNames columns of numbers
// have a value that ends in "%" in the first row, and none below it. These are
// names such as "25%" for a quartile, or "Growth in %".
func hasPercentNames(rows [][]string) bool {
	var found int
	for c := range rows[0] {
		if !isOnlyPercent(rows, c) || !hasValueBelow(rows, c) {
			continue
		}
		if k, err := columnKind(rows[1:], c); err != nil || k != kind.Float {
			continue
		}
		if found++; found >= minPercentNames {
			return true
		}
	}
	return false
}

// minDateNames is how many dates, times or months above numbers are sure to be
// names. A single one can also be a value that only the first record has.
const minDateNames = 2

// hasDateNames reports whether at least minDateNames columns of numbers have a
// date, a time or a month in the first row. A table with a column per day, hour
// or month has such names.
func hasDateNames(rows [][]string) bool {
	var found int
	for c, v := range rows[0] {
		if !isDateName(v) || !hasValueBelow(rows, c) {
			continue
		}
		if k, err := columnKind(rows[1:], c); err != nil || k != kind.Float {
			continue
		}
		if found++; found >= minDateNames {
			return true
		}
	}
	return false
}

// isDateName reports whether s is a date, with or without a year, a time, or a
// month with its year. A number, such as "4.54" or "20240102", isn't one, although it can be a date.
func isDateName(s string) bool {
	s = plainSpaces(s)
	if _, err := strconv.ParseFloat(plainNumber(s), 64); err == nil {
		return false
	}
	if dateRegex.MatchString(s) || shortDateRegex.MatchString(s) {
		return true
	}
	d := kind.NewHeaderDetector()
	d.Sample(s)
	k, _, err := d.Detect()
	return err == nil && (k == kind.Date || k == kind.Datetime || k == kind.Time)
}

// maxHeaderNameLen is the length in characters above which textEvidence takes
// a value for data rather than a column name.
const maxHeaderNameLen = 100

// textEvidence is headerEvidence for a table whose columns are all text below the
// first row. The result is OddName if a value in the first row is
// blank, is longer than maxHeaderNameLen, has no letters, such as "01/02/2024",
// "$5.00" or a phone number, or is of a kind other than text, such as "no".
// Duplicate names don't count, as they're common in the output of a join.
func textEvidence(rows [][]string) (Evidence, error) {
	for _, v := range rows[0] {
		name := plainSpaces(v)
		if utf8.RuneCountInString(name) > maxHeaderNameLen || !strings.ContainsFunc(name, unicode.IsLetter) {
			return OddName, nil
		}

		d := kind.NewHeaderDetector()
		d.Sample(name)
		k, _, err := d.Detect()
		if err != nil {
			return 0, err
		}
		if k != kind.Text {
			return OddName, nil
		}
	}
	for c := range rows[0] {
		if repeatsBelow(rows, c) {
			return Repeats, nil
		}
	}
	return AllText, nil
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
	// nullRegex matches the ways that exports commonly write a null. "Null" isn't
	// one of them: it's a column name in what DESCRIBE prints in MySQL.
	nullRegex = regexp.MustCompile(`^(NULL|null|N/A|n/a|\\N)$`)
	dateRegex = newDateRegex()
	// shortDateRegex matches a month with its year, such as "2024-01", "01/2024" or
	// "Jan 2024", and a date without a year or a day, such as "1/31" or "7/24".
	shortDateRegex = regexp.MustCompile(`^(?i:` +
		`(19|20)\d{2}[-/.](0?[1-9]|1[0-2])|(0?[1-9]|1[0-2])[-/.](19|20)\d{2}|` +
		monthName + `[ /-]*((19|20)\d{2}|'?\d{2})|` +
		`(0?[1-9]|[12]\d|3[01])/(0?[1-9]|[1-9]\d)` +
		`)$`)
)

// monthName is a regex for the English name of a month.
const monthName = `(jan(uary)?|feb(ruary)?|mar(ch)?|apr(il)?|may|june?|july?|aug(ust)?|` +
	`sept?(ember)?|oct(ober)?|nov(ember)?|dec(ember)?)\.?`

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
		month   = monthName
		day     = `\d{1,2}(st|nd|rd|th)?`
		year    = `(\d{4}|\d{2})`
		date    = `(` +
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
// a header; Detect treats it as it would any text column. Every other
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
