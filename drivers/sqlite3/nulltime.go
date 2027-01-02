package sqlite3

import (
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	mattn "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// rtypeNullTime is the reflect.Type of nullTime. setScanType uses it as the
// scan destination for SQLite columns mapped to kind.Datetime or kind.Date.
var rtypeNullTime = reflect.TypeFor[nullTime]()

// nullTime is the scan destination for SQLite columns mapped to a time kind
// (kind.Datetime, kind.Date). It exists because mattn/go-sqlite3 only converts
// a cell to time.Time when the column's declared type is exactly "date",
// "datetime", "timestamp" or "timestamp with time zone": it does not strip a
// parameterized suffix such as "datetime(6)" (as written by Rails). For such
// columns mattn returns the raw string or int instead. For the exact types, wrappedRows returns the raw
// string if it isn't a date. Neither can scan into *sql.NullTime, producing:
//
//	unsupported Scan, storing driver.Value type string into type *time.Time
//
// nullTime accepts whatever mattn returns and, for string/[]byte values, uses
// parseTimeText to recover a proper time.Time.
// Genuinely unparseable text is preserved verbatim in String.
type nullTime struct {
	Time   time.Time
	String string
	Valid  bool // a non-NULL value was scanned
	IsTime bool // value resolved to a time.Time (else use String)
}

// Scan implements sql.Scanner.
func (n *nullTime) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*n = nullTime{}
		return nil
	case time.Time:
		*n = nullTime{Time: v, Valid: true, IsTime: true}
		return nil
	case string:
		n.scanText(v)
		return nil
	case []byte:
		n.scanText(string(v))
		return nil
	case int64:
		*n = nullTime{Time: epochToTime(v), Valid: true, IsTime: true}
		return nil
	case float64:
		// SQLite REAL storage (e.g. a Julian day) for a time column. mattn
		// returns these as float64 with no conversion. We don't interpret them
		// as instants; we preserve the value rather than hard-failing the query
		// (the goal of #471). It is deliberately rendered as text, not kept as a
		// float64: the column's kind stays Datetime/Date, and the datetime
		// encoders in the JSON and YAML writers accept only time.Time or string
		// — handing them a float64 would reintroduce the very scan failure this
		// change removes. Text is the one form every output writer renders.
		*n = nullTime{String: strconv.FormatFloat(v, 'f', -1, 64), Valid: true}
		return nil
	default:
		return errz.Errorf("sqlite3: cannot scan %T into nullTime", src)
	}
}

// scanText parses s using parseTimeText. On success the value resolves to a
// time.Time; otherwise the raw text is preserved in String.
func (n *nullTime) scanText(s string) {
	if t, ok := parseTimeText(s); ok {
		*n = nullTime{Time: t, Valid: true, IsTime: true}
		return
	}
	*n = nullTime{String: s, Valid: true}
}

// offsetRegex matches a date with a UTC offset, including in the forms that
// mattn's SQLiteTimestampFormats doesn't have: an offset such as -0400 or -04, one
// with a space before it, one after a time with no seconds, and trailing space.
// The offset can be up to 14 hours, as in SQLite's own date functions.
//
// If such a date were returned as text, then inserting it into DuckDB or Postgres
// could drop its offset without an error, and so store the wrong time.
var offsetRegex = regexp.MustCompile(
	`^(\d{4}-\d\d-\d\d)[ T](\d{1,2}:\d\d)(:\d\d(?:\.\d+)?)? *([-+](?:0\d|1[0-4])):?([0-5]\d)? *$`,
)

// parseTimeText parses s using mattn's SQLiteTimestampFormats, the same set
// mattn applies to date/datetime/timestamp columns, and then offsetRegex. It
// returns false if none of them matches.
func parseTimeText(s string) (t time.Time, ok bool) {
	// Each format that fails allocates an error, so first rule out text that can't
	// match any of them. They all start with a date such as 2006-01-02.
	if len(s) < len(time.DateOnly) || s[4] != '-' || s[7] != '-' {
		return time.Time{}, false
	}

	// They also all end in a digit, after the Z that mattn removes.
	if v := strings.TrimSuffix(s, "Z"); v[len(v)-1] >= '0' && v[len(v)-1] <= '9' {
		for _, format := range mattn.SQLiteTimestampFormats {
			if parsed, err := time.ParseInLocation(format, v, time.UTC); err == nil {
				return parsed, true
			}
		}
	}

	m := offsetRegex.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, false
	}
	date, hourMin, secs, offsetHour, offsetMin := m[1], m[2], m[3], m[4], m[5]
	if secs == "" {
		secs = ":00"
	}
	if offsetMin == "" {
		offsetMin = "00"
	}
	t, err := time.ParseInLocation("2006-01-02 15:04:05-07:00",
		date+" "+hourMin+secs+offsetHour+":"+offsetMin, time.UTC)
	return t, err == nil
}

// epochToTime converts an integer epoch to a time.Time, mirroring
// mattn/go-sqlite3's heuristic: magnitudes above 1e12 are treated as
// milliseconds, otherwise as seconds.
func epochToTime(v int64) time.Time {
	if v > 1e12 || v < -1e12 {
		return time.Unix(0, v*int64(time.Millisecond)).UTC()
	}
	return time.Unix(v, 0).UTC()
}
