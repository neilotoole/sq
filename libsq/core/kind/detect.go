package kind

import (
	stdj "encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/libsq/core/uuidz"
)

// DecimalRange describes the exact base-10 digits available on each side
// of the point in a scratch Decimal column. The zero value uses the float64
// round-trip check for databases such as SQLite that may store a REAL.
type DecimalRange struct {
	IntegerDigits    int
	FractionalDigits int

	// SignificantDigits is nonzero for a variable-scale type such as
	// Oracle NUMBER. FractionalDigits then bounds the position of the
	// first nonzero digit after the point for values smaller than one.
	SignificantDigits int

	// BindAsExponent binds Decimal and Float as an integer coefficient
	// and a base-10 exponent, independent of the session's decimal separator.
	BindAsExponent bool
}

// fits checks a plain number without an exponent. Leading integer zeros
// and trailing fractional zeros need no storage.
func (r DecimalRange) fits(s string) bool {
	whole, fraction, _ := strings.Cut(s, ".")
	whole = strings.TrimLeft(whole, "+-0")
	fraction = strings.TrimRight(fraction, "0")
	if len(whole) > r.IntegerDigits {
		return false
	}
	if r.SignificantDigits == 0 {
		return len(fraction) <= r.FractionalDigits
	}
	if whole == "" {
		significant := strings.TrimLeft(fraction, "0")
		return len(significant) <= r.SignificantDigits && len(fraction)-len(significant) < r.FractionalDigits
	}
	if fraction == "" {
		whole = strings.TrimRight(whole, "0")
	}
	return len(whole)+len(fraction) <= r.SignificantDigits
}

// Holds returns true if a decimal column of this range stores the plain
// decimal number s without losing digits, and compares it exactly with another
// such number. The zero DecimalRange is that of SQLite, which stores a decimal
// as an int64 or a float64.
func (r DecimalRange) Holds(s string) bool {
	if r != (DecimalRange{}) {
		return r.fits(s)
	}
	if _, err := strconv.ParseInt(s, 10, 64); err == nil {
		return true
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f == math.MinInt64 {
		// The float64 of -9223372036854776000 equals the smallest int64.
		return false
	}
	return FloatPreservesNumber(s, f)
}

// Detector is used to detect the kind of a stream of values.
// The caller adds values via Sample and then invokes Detect.
type Detector struct {
	kinds    map[Kind]struct{}
	mungeFns map[Kind]MungeFunc

	// layouts holds, for each time kind that has sampled a string, the
	// layouts that parse every string sampled so far. The kind's MungeFunc
	// parses with the first of them.
	layouts map[Kind][]string

	decimalRange DecimalRange
	dirty        bool

	// foundString is set to true if any of the values passed
	// to Detector.Sample had type string.
	foundString bool

	// forHeader lets numbers that would lose precision as floats
	// count as numbers when comparing columns for a header. Likewise, a
	// datetime with an unknown time zone abbreviation counts as a datetime.
	forHeader bool
}

// NewDetector returns a new instance.
func NewDetector() *Detector {
	return NewDetectorWithDecimal(DecimalRange{})
}

// NewDetectorWithDecimal accounts for the scratch database's Decimal type.
func NewDetectorWithDecimal(r DecimalRange) *Detector {
	d := &Detector{
		decimalRange: r,
		kinds: map[Kind]struct{}{ //nolint:exhaustive
			Int:      {},
			Float:    {},
			Decimal:  {},
			Bool:     {},
			Time:     {},
			Date:     {},
			Datetime: {},
			UUID:     {},
		},
		mungeFns: make(map[Kind]MungeFunc),
		layouts:  make(map[Kind][]string),
	}
	if r != (DecimalRange{}) {
		if r.BindAsExponent {
			d.mungeFns[Decimal] = mungeExponent
			d.mungeFns[Float] = mungeExponent
		} else {
			d.mungeFns[Decimal] = mungeDecimal
			d.mungeFns[Float] = mungeFloat
		}
		d.mungeFns[Int] = mungeInt
	}
	return d
}

// NewHeaderDetector returns a detector for header comparisons. Numbers
// count as numbers even when storing them as floats would lose precision, and
// datetimes as datetimes even when their time zone abbreviation is unknown.
func NewHeaderDetector() *Detector {
	d := NewDetector()
	d.forHeader = true
	return d
}

// decimalFloatString uses the input's original precision. Binding a float
// directly to a fixed-scale column can introduce rounding when the database
// multiplies it by a power of ten.
func decimalFloatString(v any) string {
	if f, ok := v.(float32); ok {
		return strconv.FormatFloat(float64(f), 'f', -1, 32)
	}
	return stringz.FormatFloat(v.(float64))
}

// Native batch inserts require a value of the destination type. Keep
// blank handling in the insert statement, where nullability is known.
func mungeFloat(v any) (any, error) {
	switch n := v.(type) {
	case string:
		if n != "" {
			return errz.Return(strconv.ParseFloat(n, 64))
		}
	case int64:
		return float64(n), nil
	}
	return v, nil
}

func mungeInt(v any) (any, error) {
	if s, ok := v.(string); ok && s != "" {
		return errz.Return(strconv.ParseInt(s, 10, 64))
	}
	if f, ok := v.(float64); ok {
		// JSON samples whole floats in the int64 range as integers.
		return int64(f), nil
	}
	return v, nil
}

// mungeExponent expresses 1.5 as 15E-1. Parse decimal strings directly
// so that coefficients longer than a float64 can hold stay exact.
func mungeExponent(v any) (any, error) {
	var s string
	switch n := v.(type) {
	case string:
		s = n
	case float64:
		s = strconv.FormatFloat(n, 'g', -1, 64)
	case float32:
		s = strconv.FormatFloat(float64(n), 'g', -1, 32)
	case decimal.Decimal:
		s = n.String()
	case stdj.Number:
		s = n.String()
	default:
		return mungeDecimal(v)
	}
	if !strings.Contains(s, ".") {
		return s, nil
	}

	d, err := decimal.NewFromString(s)
	if err != nil {
		return nil, errz.Err(err)
	}
	return d.Coefficient().String() + "E" + strconv.Itoa(int(d.Exponent())), nil
}

func mungeDecimal(v any) (any, error) {
	switch n := v.(type) {
	case int64:
		return strconv.FormatInt(n, 10), nil
	case float32, float64:
		return decimalFloatString(v), nil
	default:
		return v, nil
	}
}

// Sample adds a sample to the detector.
func (d *Detector) Sample(v any) {
	switch v.(type) {
	case nil:
		// Can't glean any info from nil
		return
	default:
		// Don't know what this, so delete all kinds
		d.retain()
		return
	case float32, float64:
		d.retain(Float, Decimal)
		if d.has(Decimal) && d.decimalRange != (DecimalRange{}) {
			if !d.decimalRange.fits(decimalFloatString(v)) {
				d.delete(Decimal)
			}
		}
		return
	case decimal.Decimal:
		d.retain(Decimal)
		return
	case int, int8, int16, int32, int64:
		d.retain(Int, Float, Decimal)
		d.checkIntPrecision(v)
		return
	case bool:
		d.retain(Bool)
		return
	case time.Time:
		d.retain(Time, Date, Datetime)
		return
	case stdj.Number:
		// JSON number
		d.foundString = true
		d.retain(Decimal)
		return
	case string:
		// We need to do more work to figure out the kind when
		// we're getting string values
		d.foundString = true
	}

	// We're dealing with a string value, which could a variety
	// of things, such as: "1", "1.0", "true", "11:30".
	d.doSampleString(v.(string))
}

func (d *Detector) doSampleString(s string) {
	if s == "" {
		// Can't really do anything useful with this
		return
	}

	var err error

	if !isPlainNumber(s) {
		// Go's number parsers accept forms that a database doesn't store as
		// a number, such as "Inf" or "0x1p2", so a column of a number kind
		// couldn't be read back. They decide only among the plain forms.
		d.delete(Int, Decimal, Float)
	}

	if d.has(UUID) {
		if uuidz.Valid(s) {
			// A valid UUID fails every other kind's parse below, so those
			// kinds delete themselves: no tie-break is needed.
			d.mungeFns[UUID] = mungeUUID
		} else {
			d.delete(UUID)
		}
	}

	if d.has(Int) || d.has(Decimal) || d.has(Float) {
		d.sampleNumber(s)
	}

	if d.has(Bool) {
		if _, err = stringz.ParseBool(s); err != nil {
			d.delete(Bool)
		} else {
			// s can be parsed as bool, can't be time,
			// but still could be a number ("1" == true)
			d.delete(Time, Date, Datetime)
			d.mungeFns[Bool] = mungeBool
		}
	}

	// If s is of a time kind, it can't be anything else, so the first of
	// these that matches wins.
	for _, k := range []Kind{Time, Date, Datetime} {
		if d.has(k) && d.sampleTimeString(k, s) {
			d.retain(k)
		}
	}
}

// sampleNumber checks a plain number against the remaining numeric kinds.
func (d *Detector) sampleNumber(s string) {
	d.delete(Time, Date, Datetime)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		// SQLite can store an int64 exactly in a Decimal column.
		d.checkIntPrecision(n)
		return
	}

	d.delete(Int)
	hasExponent := strings.ContainsAny(s, "eE")
	if hasExponent {
		d.delete(Decimal)
	}

	// Keep the existing range check for header comparisons. Storage
	// precision shouldn't decide whether the first row is data.
	if d.forHeader && d.has(Decimal) {
		if !isDecimal(s) {
			d.delete(Decimal, Float)
		}
		return
	}

	// Keep exact decimal storage independent of Float. A later exponent
	// can rule out Decimal even if every earlier value fit it.
	exact := d.decimalRange != (DecimalRange{})
	if exact && d.has(Decimal) && !d.decimalRange.fits(s) {
		d.delete(Decimal)
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || (!d.forHeader && !floatPreservesNumber(s, f, !hasExponent && !exact)) {
		d.delete(Float)
		if !exact {
			d.delete(Decimal)
		}
	}
}

// sampleTimeString samples s for time kind k, which must be a candidate. It
// returns true if one of k's layouts parses s and every string that k
// sampled before. Otherwise it deletes k: a MungeFunc for k would fail to
// parse s or an earlier value.
func (d *Detector) sampleTimeString(k Kind, s string) bool {
	layouts, ok := d.layouts[k]
	if !ok {
		layouts = timeLayouts[k]
	}

	parse := parseTime
	if d.forHeader {
		parse = time.Parse
	}

	var keep []string
	for _, layout := range layouts {
		if _, err := parse(layout, s); err == nil {
			keep = append(keep, layout)
		}
	}

	if len(keep) == 0 {
		d.delete(k)
		delete(d.layouts, k)
		return false
	}

	d.layouts[k] = keep
	d.mungeFns[k] = newTimeMungeFunc(k, keep[0])
	return true
}

// newTimeMungeFunc returns a MungeFunc that parses a string value of time
// kind k with layout. For Time and Date, it returns the value as a string in
// the canonical format; for Datetime, it returns a time.Time.
func newTimeMungeFunc(k Kind, layout string) MungeFunc {
	return func(val any) (any, error) {
		if val == nil {
			return nil, nil
		}

		s, ok := val.(string)
		if !ok {
			return nil, errz.Errorf("expected %T to be string", val)
		}

		if s == "" {
			return nil, nil
		}

		t, err := parseTime(layout, s)
		if err != nil {
			return nil, errz.Err(err)
		}

		switch k { //nolint:exhaustive
		case Time:
			// REVISIT: Should time always return the canonical format?
			return t.Format(time.TimeOnly), nil
		case Date:
			// Always return the date in the canonical format.
			return t.Format(time.DateOnly), nil
		default:
			return t, nil
		}
	}
}

// zoneOffsets holds the offsets, in hours, of the time zone abbreviations that
// parseTime knows: UTC, and GMT and the US zones, whose offsets RFC 822 defines.
// Don't add others: many are used for more than one zone. For example, IST can
// be the time in India, Ireland or Israel.
var zoneOffsets = map[string]int{
	"UTC": 0,
	"GMT": 0,
	"EST": -5,
	"EDT": -4,
	"CST": -6,
	"CDT": -5,
	"MST": -7,
	"MDT": -6,
	"PST": -8,
	"PDT": -7,
}

// errUnknownZone is returned by parseTime. It has no stack trace, as the
// detector tries many layouts for each value and discards the errors.
var errUnknownZone = errors.New("unknown time zone abbreviation")

// parseTime is like [time.Parse], but doesn't depend on the local time zone,
// and returns an error if s has a time zone abbreviation whose offset isn't
// known. [time.Parse] only knows the abbreviations of the local time zone, and
// gives any other an offset of zero, so "13:14:15 EST" could be read as
// 13:14:15 UTC.
//
// The abbreviation can also be an offset in hours, such as "+03" or "GMT+3".
// [time.Parse] accepts those too, but gets the wrong time from them.
//
// The caller must wrap the error.
func parseTime(layout, s string) (time.Time, error) {
	t, err := time.ParseInLocation(layout, s, time.UTC)
	if err != nil || !strings.Contains(layout, "MST") {
		return t, err
	}

	zone, _ := t.Zone()
	hours, ok := zoneOffsets[zone]
	if !ok {
		offset := strings.TrimPrefix(zone, "GMT")
		hours, err = strconv.Atoi(offset)
		if err != nil || (hours != 0 && len(offset) > len("+03")) {
			// Go also takes "+0020" for an abbreviation, but it's 20 minutes.
			// The layouts that have "-0700" parse it.
			return time.Time{}, errUnknownZone
		}
	}

	// In UTC, t has the date and time as written in s.
	t = t.UTC()
	if hours == 0 {
		return t, nil
	}
	offset := time.Duration(hours) * time.Hour
	return t.Add(-offset).In(time.FixedZone(zone, int(offset.Seconds()))), nil
}

// mungeBool is the MungeFunc for a Bool column detected from strings. A string
// that stringz.ParseBool accepts but strconv.ParseBool doesn't, such as "yes",
// is converted to "true" or "false", which database drivers accept. Other
// values are returned as they are.
func mungeBool(val any) (any, error) {
	s, ok := val.(string)
	if !ok || s == "" {
		return val, nil
	}

	if _, err := strconv.ParseBool(s); err == nil {
		return s, nil
	}

	b, err := stringz.ParseBool(s)
	if err != nil {
		return nil, err
	}

	return strconv.FormatBool(b), nil
}

// Detect returns the detected Kind. If ambiguous, Text is returned,
// unless all sampled values were nil, in which case Null is returned.
// If the returned mungeFn is non-nil, it can be used to convert input
// values to their canonical form. For example, for Datetime the MungeFunc
// would accept string "2020-06-11T02:50:54Z" and return a time.Time,
// while for Date, the MungeFunc would accept "1970-01-01" or "01 Jan 1970"
// and always return a string in the canonicalized form "1970-01-01".
// For UUID, the MungeFunc returns the lowercase form of the UUID.
//
// UUID is detected only when every non-empty sample is a string in the
// 8-4-4-4-12 hex form (either case). A UUID sample fails every other
// kind's parse, so UUID is only ever the sole remaining candidate.
func (d *Detector) Detect() (kind Kind, mungeFn MungeFunc, err error) {
	if !d.dirty {
		if d.foundString {
			return Text, nil, nil
		}

		// If we haven't filtered any kinds, default to Null.
		return Null, nil, nil
	}

	switch len(d.kinds) {
	case 0:
		return Text, nil, nil
	case 1:
		for k := range d.kinds {
			return k, d.mungeFns[k], nil
		}
	}

	// NOTE: this logic below about detecting the remaining type
	//  is a bit sketchy. If you're debugging this code, it's
	//  probably the case that the code below is faulty.
	if d.has(Time, Date, Datetime) {
		// If all three time types are left, use the most
		// general, i.e. Datetime.
		return Datetime, d.mungeFns[Datetime], nil
	}

	if d.has(Time) {
		return Time, d.mungeFns[Time], nil
	}

	if d.has(Date) {
		return Date, d.mungeFns[Date], nil
	}

	if d.has(Datetime) {
		return Datetime, d.mungeFns[Datetime], nil
	}

	if d.foundString {
		if d.has(Decimal, Int) {
			// If we have to choose between Decimal and Int, we
			// pick Int, as it's stricter.
			return Int, d.mungeFns[Int], nil
		}

		if d.has(Decimal) {
			return Decimal, d.mungeFns[Decimal], nil
		}
	}

	if d.has(Int) {
		return Int, d.mungeFns[Int], nil
	}

	if d.has(Float) {
		return Float, d.mungeFns[Float], nil
	}

	if d.has(Bool) {
		return Bool, d.mungeFns[Bool], nil
	}

	return Text, nil, nil
}

// checkIntPrecision rules out Float when widening could round v.
func (d *Detector) checkIntPrecision(v any) {
	// A narrow fixed-scale decimal can hold fewer whole digits than
	// an int64. Keep Int available until a fraction rules it out.
	if r := d.decimalRange; r != (DecimalRange{}) && r.IntegerDigits < 19 && !r.fits(fmt.Sprint(v)) {
		d.delete(Decimal)
	}
	if !d.forHeader && !intFitsFloat(v) {
		d.delete(Float)
	}
}

// mungeUUID is the MungeFunc for UUID. It returns nil for nil or empty
// input, the lowercase form of a valid UUID string, and an error for any
// other value.
func mungeUUID(val any) (any, error) {
	if val == nil {
		return nil, nil //nolint:nilnil
	}

	s, ok := val.(string)
	if !ok {
		return nil, errz.Errorf("expected %T to be string", val)
	}

	if s == "" {
		return nil, nil //nolint:nilnil
	}

	canonical, err := uuidz.Canonical(s)
	if err != nil {
		return nil, err
	}

	return canonical, nil
}

// delete deletes each of kinds from d.kinds.
func (d *Detector) delete(kinds ...Kind) {
	d.dirty = true
	for _, k := range kinds {
		delete(d.kinds, k)
	}
}

// retain deletes everything from kd.kinds except items
// contains in the kinds arg. If kinds is empty, d.kinds is
// emptied.
func (d *Detector) retain(kinds ...Kind) {
	d.dirty = true
	for k := range d.kinds {
		if !containsKind(k, kinds...) {
			delete(d.kinds, k)
		}
	}
}

// has returns true if kd.kinds contains each of k.
func (d *Detector) has(kinds ...Kind) bool {
	var ok bool
	for _, k := range kinds {
		if _, ok = d.kinds[k]; !ok {
			return false
		}
	}

	return true
}

// intFitsFloat limits Float to the range where every integer is exact.
// Beyond it, even an exactly representable integer such as 2^62 can lose
// digits when SQLite later formats the REAL value as text (gh1486).
func intFitsFloat(v any) bool {
	var n int64
	switch v := v.(type) {
	case int64:
		n = v
	case int:
		n = int64(v)
	default:
		// Every int8, int16 and int32 fits.
		return true
	}

	return n >= -(1<<53) && n <= 1<<53
}

// isPlainNumber returns true if s has the form of a plain decimal number: an
// optional sign, digits with an optional decimal point, and an optional
// exponent of "e" or "E", an optional sign and digits, such as "42", "-1.5",
// ".5", "5." or "2.5E-3". The ingest cache, SQLite, stores such a string in a
// number column as a number, as SQL engines in general convert it. Go's number
// parsers also accept other forms, which SQLite stores as text: "Inf", "NaN",
// a hex float such as "0x1p2", a base-2 exponent such as "1p2", and a digit
// separator such as "1_000e2".
func isPlainNumber(s string) bool {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}

	digits := 0
	for ; i < len(s) && isDigit(s[i]); i++ {
		digits++
	}

	if i < len(s) && s[i] == '.' {
		for i++; i < len(s) && isDigit(s[i]); i++ {
			digits++
		}
	}

	if digits == 0 {
		return false
	}

	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}

		expDigits := 0
		for ; i < len(s) && isDigit(s[i]); i++ {
			expDigits++
		}

		if expDigits == 0 {
			return false
		}
	}

	return i == len(s)
}

func isDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

// FloatPreservesNumber reports whether the finite float64 parsed from a
// plain base-10 number s preserves its value, including when a whole float
// is stored as an integer.
func FloatPreservesNumber(s string, f float64) bool {
	return floatPreservesNumber(s, f, true)
}

// A Float column only needs the shortest decimal to round-trip. A whole
// float in a NUMERIC column may instead be read back as an exact integer.
func floatPreservesNumber(s string, f float64, mayStoreInt bool) bool {
	// Normal floats round-trip at least 15 significant decimal digits.
	// Skip decimal parsing for short inputs in that range.
	if len(s) <= 15 && math.Abs(f) >= 0x1p-1022 && math.Abs(f) <= 1<<53 {
		return true
	}

	d, err := decimal.NewFromString(s)
	if err != nil {
		return false
	}
	if f == 0 {
		// A nonzero number may have underflowed.
		return d.IsZero()
	}
	if mayStoreInt && math.Abs(f) > 1<<53 && math.Abs(f) < 1<<63 {
		// SQLite can store a whole float as an integer. Its exact value
		// can differ from the shortest decimal that parses to f.
		if !d.Equal(decimal.NewFromInt(int64(f))) {
			return false
		}
	}
	return d.Equal(decimal.NewFromFloat(f))
}

// isDecimal returns true if s parses as a decimal within the range of a
// float64. SQLite stores a number beyond that range as infinity, which can't
// be read back as a decimal.
func isDecimal(s string) bool {
	f, _, err := big.ParseFloat(s, 10, 64, 0)
	if err != nil {
		return false
	}

	v, _ := f.Float64()
	return !math.IsInf(v, 0)
}

// timeLayouts holds, for each time kind, the layouts that the detector tries,
// in order of preference.
var timeLayouts = map[Kind][]string{ //nolint:exhaustive
	Time: {
		time.TimeOnly,
		"15:04:05 PM",
		"15:04:05PM",
		"15:04:05 pm",
		"15:04:05pm",
		"15:04",
		time.Kitchen,
		"3:04 PM",
		"3:04pm",
		"3:04 pm",
	},
	Date: {
		time.DateOnly,
		"02 Jan 2006",
		"2006/01/02",
		"01-02-06",
		"01-02-2006",
		"02-Jan-2006",
		"2-Jan-2006",
		"2-Jan-06",
		"Jan _2, 2006",
		"Jan 2, 2006",
		timez.ExcelLongDate,
		"Mon, January 2, 2006",
		"Mon, Jan 2, 2006",
		"January 2, 2006",
		"_2/Jan/06",
		"2/Jan/06",
	},
	Datetime: datetimeFormats,
}

var datetimeFormats = []string{
	timez.RFC3339NanoZ,
	time.RFC3339Nano,
	time.ANSIC,
	time.UnixDate,
	time.RubyDate,
	time.RFC822,
	time.RFC822Z,
	time.RFC850,
	time.RFC1123Z,
	time.RFC1123,
	timez.DateHourMinuteSecond,
	timez.DateHourMinute,
	timez.ExcelLongDate,
	timez.ExcelDatetimeMDYSeconds,
	timez.ExcelDatetimeMDYNoSeconds,
}
