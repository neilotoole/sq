package kind

import (
	stdj "encoding/json"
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

// Detector is used to detect the kind of a stream of values.
// The caller adds values via Sample and then invokes Detect.
type Detector struct {
	kinds    map[Kind]struct{}
	mungeFns map[Kind]MungeFunc

	// layouts holds, for each time kind that has sampled a string, the
	// layouts that parse every string sampled so far. The kind's MungeFunc
	// parses with the first of them.
	layouts map[Kind][]string

	dirty bool

	// foundString is set to true if any of the values passed
	// to Detector.Sample had type string.
	foundString bool

	// forHeader lets integers that would lose precision as floats
	// count as numbers when comparing columns for a header.
	forHeader bool
}

// NewDetector returns a new instance.
func NewDetector() *Detector {
	return &Detector{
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

	if d.has(Int) || d.has(Decimal) {
		if strings.ContainsRune(s, '.') {
			// Int cannot contain '.', e.g. "1.0".
			d.delete(Int)
		}

		if strings.ContainsAny(s, "eE") {
			// Int and Decimal cannot contain E or e.
			// Most likely a float, e.g. "6.67428e-11"
			d.delete(Int, Decimal)
		}
	}

	if d.has(Decimal) {
		// If Decimal is still a candidate, check that we can parse it
		if !isDecimal(s) {
			// If s cannot be parsed as a decimal, it also can't
			// be int or float
			d.delete(Decimal, Int, Float)
		} else {
			// s can be parsed as decimal, can't be time
			d.delete(Time, Date, Datetime)
		}
	}

	if d.has(Int) || d.has(Float) {
		if n, intErr := strconv.ParseInt(s, 10, 64); intErr != nil {
			d.delete(Int)
		} else {
			d.checkIntPrecision(n)
			// s can be parsed as int, can't be time
			d.delete(Time, Date, Datetime)
		}
	}

	if d.has(Float) {
		if _, err = strconv.ParseFloat(s, 64); err != nil {
			d.delete(Float)
		} else {
			// s can be parsed as float, can't be time
			d.delete(Time, Date, Datetime)
		}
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

// sampleTimeString samples s for time kind k, which must be a candidate. It
// returns true if one of k's layouts parses s and every string that k
// sampled before. Otherwise it deletes k: a MungeFunc for k would fail to
// parse s or an earlier value.
func (d *Detector) sampleTimeString(k Kind, s string) bool {
	layouts, ok := d.layouts[k]
	if !ok {
		layouts = timeLayouts[k]
	}

	var keep []string
	for _, layout := range layouts {
		if _, err := time.Parse(layout, s); err == nil {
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

		t, err := time.Parse(layout, s)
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
			return Int, nil, nil
		}

		if d.has(Decimal) {
			return Decimal, nil, nil
		}
	}

	if d.has(Int) {
		return Int, nil, nil
	}

	if d.has(Float) {
		return Float, nil, nil
	}

	if d.has(Bool) {
		return Bool, d.mungeFns[Bool], nil
	}

	return Text, nil, nil
}

// DetectHeaderKinds detects column kinds for header comparison only.
// Sample each column in order, since earlier values can rule out Decimal
// and change how later numbers are parsed. UUIDs count as text and all
// numeric kinds compare alike, even when storage requires Text (gh1486).
func DetectHeaderKinds(rows [][]string) ([]Kind, error) {
	if len(rows) == 0 || len(rows[0]) == 0 {
		return nil, errz.New("no records")
	}

	detectors := make([]*Detector, 0, len(rows[0]))
	for _, row := range rows {
		for len(detectors) < len(row) {
			d := NewDetector()
			d.forHeader = true
			detectors = append(detectors, d)
		}
		for i, v := range row {
			detectors[i].Sample(v)
		}
	}

	kinds := make([]Kind, len(detectors))
	for i, d := range detectors {
		k, _, err := d.Detect()
		if err != nil {
			return nil, err
		}
		switch k { //nolint:exhaustive
		case UUID:
			k = Text
		case Int, Decimal:
			k = Float
		}
		kinds[i] = k
	}
	return kinds, nil
}

// checkIntPrecision rules out Float for storage if it would round v.
func (d *Detector) checkIntPrecision(v any) {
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

// intFitsFloat reports whether an integer can round-trip through float64.
// Even a temporary change to Float can round previously stored integers
// when the database rebuilds a column (gh1486).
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

	f := float64(n)
	// The largest int64 values round up to 2^63, outside int64's range.
	return f < 1<<63 && int64(f) == n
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
