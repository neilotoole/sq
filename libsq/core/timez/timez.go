// Package timez contains time functionality.
package timez

import (
	"regexp"
	"strings"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
)

const (
	// ISO8601 is (our definition of) the ISO8601 timestamp with millisecond
	// precision.
	ISO8601 = "2006-01-02T15:04:05.000Z07:00"

	// ISO8601Z is the same as ISO8601, but in zulu time.
	ISO8601Z = "2006-01-02T15:04:05.000Z"

	// RFC3339Variant is a variant using "-0700" suffix.
	RFC3339Variant = "2006-01-02T15:04:05-0700"

	// RFC3339Z is an RFC3339 format, in zulu time.
	RFC3339Z = "2006-01-02T15:04:05Z"

	// RFC3339NanoZ is time.RFC3339Nano in zulu time.
	RFC3339NanoZ = "2006-01-02T15:04:05.999999999Z"

	// ExcelLongDate is the "long date" used by Excel.
	ExcelLongDate = "Monday, January 2, 2006"

	// ExcelDatetimeMDYNoSeconds is a datetime format used by Excel.
	// The date part is MM/D/YY.
	ExcelDatetimeMDYNoSeconds = "01/2/06 15:04"

	// ExcelDatetimeMDYSeconds is similar to ExcelDatetimeMDYNoSeconds,
	// but includes a seconds component in the time.
	ExcelDatetimeMDYSeconds = "01/2/06 15:04:05"

	// DateHourMinuteSecond has date followed by time, including seconds.
	DateHourMinuteSecond = "2006-01-02 15:04:05"

	// DateHourMinute has date followed by time, not including seconds.
	DateHourMinute = "2006-01-02 15:04"
)

// TimestampUTC returns the ISO8601 representation of t in UTC.
func TimestampUTC(t time.Time) string {
	return t.UTC().Format(ISO8601)
}

// DateUTC returns a date representation (2020-10-31) of t in UTC.
func DateUTC(t time.Time) string {
	return t.UTC().Format(time.DateOnly)
}

// TimestampToRFC3339 takes a timestamp in any format accepted by
// ParseTimestampUTC (ISO8601, RFC3339, or the RFC3339 "-0700" variant),
// and returns RFC3339. That is, the milliseconds are dropped.
// On error, the empty string is returned.
func TimestampToRFC3339(s string) string {
	t, err := ParseTimestampUTC(s)
	if err != nil {
		return ""
	}
	return t.UTC().Format(RFC3339Z)
}

// TimestampToDate takes a timestamp in any format accepted by
// ParseTimestampUTC (ISO8601, RFC3339, or the RFC3339 "-0700" variant),
// and returns just the date component.
// On error, the empty string is returned.
func TimestampToDate(s string) string {
	t, err := ParseTimestampUTC(s)
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.DateOnly)
}

// ParseTimestampUTC is the counterpart of TimestampUTC. It attempts
// to parse s first in ISO8601, then time.RFC3339 format, falling
// back to the subtly different variants.
func ParseTimestampUTC(s string) (time.Time, error) {
	t, err := time.Parse(ISO8601, s)
	if err == nil {
		return t.UTC(), nil
	}

	// Fallback to RFC3339
	t, err = time.Parse(time.RFC3339, s)
	if err == nil {
		return t.UTC(), nil
	}

	t, err = time.Parse(RFC3339Variant, s)
	if err == nil {
		return t.UTC(), nil
	}

	return time.Time{}, errz.Errorf("failed to parse timestamp {%s}", s)
}

// ParseLocalDate accepts a date string s, returning the local midnight
// time of that date. Arg s must be in format "2006-01-02".
func ParseLocalDate(s string) (time.Time, error) {
	if strings.ContainsRune(s, 'T') {
		// There's a 'T' in s, which means it's probably a timestamp.
		return time.Time{}, errz.Errorf("invalid date format: %s", s)
	}

	t, err := time.ParseInLocation(time.DateOnly, s, time.Local)
	return t, errz.Err(err)
}

// ParseDateUTC accepts a date string s, returning the UTC midnight
// time of that date. Arg s must be in format "2006-01-02".
func ParseDateUTC(s string) (time.Time, error) {
	if strings.ContainsRune(s, 'T') {
		// There's a 'T' in s, which means it's probably a timestamp.
		return time.Time{}, errz.Errorf("invalid date format: %s", s)
	}

	t, err := time.ParseInLocation(time.DateOnly, s, time.UTC)
	return t, errz.Err(err)
}

// ParseDateOrTimestampUTC attempts to parse s as either
// a date (see ParseDateUTC), or timestamp (see ParseTimestampUTC).
// The returned time is in UTC.
func ParseDateOrTimestampUTC(s string) (time.Time, error) {
	if strings.ContainsRune(s, 'T') {
		return ParseTimestampUTC(s)
	}

	t, err := ParseDateUTC(s)
	return t.UTC(), err
}

// timeOfDayLayouts are the layouts accepted by ParseTimeOfDay. Each also
// accepts fractional seconds, if it has seconds.
var timeOfDayLayouts = []string{
	time.TimeOnly,
	"15:04",
	"15:04:05Z07:00",
	"15:04:05Z07",
	"15:04:05Z07:00:00",
	"15:04Z07:00",
	"15:04Z07",
}

// timeOfDayRegex matches a time with a valid UTC offset, if it has one.
// [time.Parse] checks the time itself, but accepts an offset such as "+24:60".
var timeOfDayRegex = regexp.MustCompile(`^[0-9:.,]+(Z|[+-]([01][0-9]|2[0-3])(:[0-5][0-9]){0,2})?$`)

// ParseTimeOfDay parses s as a time of day, such as "13:14:15.5", with an
// optional UTC offset, as in "13:14:15+02". It returns false if s isn't one.
// The returned time is on 0001-01-01, the date that drivers such as DuckDB use
// for a time of day, and is in UTC if s has no offset. The result doesn't
// depend on the local time zone.
func ParseTimeOfDay(s string) (time.Time, bool) {
	if !timeOfDayRegex.MatchString(s) {
		return time.Time{}, false
	}
	for _, layout := range timeOfDayLayouts {
		// time.Parse would use the local time zone if it has the same offset.
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			// A layout without a date gives a date of 0000-01-01.
			return t.AddDate(1, 0, 0), true
		}
	}
	return time.Time{}, false
}

// MustParse is like time.Parse, but panics on error.
func MustParse(layout, value string) time.Time {
	t, err := time.Parse(layout, value)
	if err != nil {
		panic(err)
	}
	return t
}

// TimestampLayouts is a map of timestamp layout names to layout string.
var TimestampLayouts = map[string]string{
	"RFC3339":                   time.RFC3339,
	"RFC3339Z":                  RFC3339Z,
	"ISO8601":                   ISO8601,
	"ISO8601Z":                  ISO8601Z,
	"RFC3339Nano":               time.RFC3339Nano,
	"RFC3339NanoZ":              RFC3339NanoZ,
	"ANSIC":                     time.ANSIC,
	"UnixDate":                  time.UnixDate,
	"RubyDate":                  time.RubyDate,
	"RFC822":                    time.RFC822,
	"RFC822Z":                   time.RFC822Z,
	"RFC850":                    time.RFC850,
	"RFC1123":                   time.RFC1123,
	"RFC1123Z":                  time.RFC1123Z,
	"Stamp":                     time.Stamp,
	"StampMilli":                time.StampMilli,
	"StampMicro":                time.StampMicro,
	"StampNano":                 time.StampNano,
	"DateHourMinuteSecond":      DateHourMinuteSecond,
	"DateHourMinute":            DateHourMinute,
	"ExcelDatetimeMDYSeconds":   ExcelDatetimeMDYSeconds,
	"ExcelDatetimeMDYNoSeconds": ExcelDatetimeMDYNoSeconds,
}
