package sqlite3

import (
	"reflect"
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

// offsetFormats are the formats, other than mattn's SQLiteTimestampFormats, that
// parseTimeText accepts. SQLiteTimestampFormats has an offset only after the
// seconds, as -07:00 and with no space before it.
//
// If such a date were returned as text, then inserting it into DuckDB or Postgres
// would drop its offset without an error, and so store the wrong time.
var offsetFormats = func() []string {
	var formats []string
	for _, base := range []string{
		"2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02T15:04",
	} {
		for _, offset := range []string{"-07:00", " -07:00", "-0700", " -0700", "-07", " -07"} {
			formats = append(formats, base+offset)
		}
	}
	return formats
}()

// parseTimeText parses s using mattn's SQLiteTimestampFormats, the same set
// mattn applies to date/datetime/timestamp columns, and then offsetFormats. It
// returns false if none of them matches.
func parseTimeText(s string) (t time.Time, ok bool) {
	s = strings.TrimSuffix(s, "Z")
	for _, formats := range [][]string{mattn.SQLiteTimestampFormats, offsetFormats} {
		for _, format := range formats {
			if t, err := time.ParseInLocation(format, s, time.UTC); err == nil {
				return t, true
			}
		}
	}
	return time.Time{}, false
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
