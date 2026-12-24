package cassandra

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
	"github.com/shopspring/decimal"
	inf "gopkg.in/inf.v0"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// timestampFormat formats a timestamp for CQL and JSON. Cassandra keeps
// milliseconds.
const timestampFormat = "2006-01-02T15:04:05.000Z07:00"

// valueError means that a value can't be converted to the type of its column.
type valueError struct {
	val any
	typ string
}

// Error implements error.
func (e *valueError) Error() string {
	return fmt.Sprintf("can't convert {%v} to %s", e.val, e.typ)
}

// convertedValue is a value that convertValue returned.
type convertedValue struct {
	val any
}

// bindValue is a value that's converted to the type of its column when gocql
// marshals it, unless it's a convertedValue.
type bindValue struct {
	val any
}

var _ gocql.Marshaler = bindValue{}

// MarshalCQL implements gocql.Marshaler.
func (b bindValue) MarshalCQL(typ gocql.TypeInfo) ([]byte, error) {
	val := b.val
	if converted, ok := val.(convertedValue); ok {
		val = converted.val
	} else {
		var err error
		if val, err = convertValue(typeName(typ), val); err != nil {
			return nil, err
		}
	}
	if t, ok := val.(time.Time); ok {
		// gocql would send Go's zero time, 0001-01-01, as an empty value.
		val = t.UnixMilli()
	}
	data, err := gocql.Marshal(typ, val)
	return data, errz.Err(err)
}

// convertValue returns val, a value of a record or of a query's filter, as a
// type that gocql can marshal to the CQL type typ. It returns a valueError if
// val isn't a value of typ. A finer time than typ has is truncated.
func convertValue(typ string, val any) (any, error) {
	if val == nil {
		return nil, nil //nolint:nilnil
	}
	var out any
	var ok bool
	switch typ {
	case typeText:
		out, ok = textOf(val)
	case typeASCII:
		var s string
		s, ok = textOf(val)
		out, ok = s, ok && !strings.ContainsFunc(s, func(r rune) bool { return r > unicode.MaxASCII })
	case typeTinyint:
		out, ok = intOf(val, 8)
	case typeSmallint:
		out, ok = intOf(val, 16)
	case typeInt:
		out, ok = intOf(val, 32)
	case typeBigint, typeCounter:
		out, ok = intOf(val, 64)
	case typeVarint:
		var d decimal.Decimal
		if d, ok = decimalOf(val); ok {
			out, ok = d.BigInt(), d.IsInteger()
		}
	case typeDecimal:
		var d decimal.Decimal
		if d, ok = decimalOf(val); ok {
			out = inf.NewDecBig(d.Coefficient(), inf.Scale(-d.Exponent()))
		}
	case typeFloat:
		var f float64
		if f, ok = floatOf(val, 32); ok {
			out = float32(f)
		}
	case typeDouble:
		out, ok = floatOf(val, 64)
	case typeBoolean:
		out, ok = boolOf(val)
	case typeTimestamp:
		out, ok = timeOf(val)
	case typeDate:
		var t time.Time
		if t, ok = timeOf(val); ok {
			out = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
		}
	case typeTime:
		out, ok = timeOfDay(val)
	case typeUUID, typeTimeuuid:
		var s string
		if s, ok = val.(string); ok {
			u, err := gocql.ParseUUID(s)
			out, ok = u, err == nil && (typ == typeUUID || u.Version() == 1)
		}
	case typeInet:
		var s string
		if s, ok = val.(string); ok {
			ip := net.ParseIP(s)
			out, ok = ip, ip != nil
		}
	case typeBlob:
		out, ok = bytesOf(val)
	default:
		return nil, errz.Errorf("cassandra: can't convert a value to %s", typ)
	}
	if !ok {
		return nil, errz.Err(&valueError{val: val, typ: typ})
	}
	return out, nil
}

// numberText returns the text of val if it's a number, or text or a bool that
// can be one. It trims the spaces that SQLite does.
func numberText(val any) (string, bool) {
	switch val := val.(type) {
	case string:
		return strings.Trim(val, " \t\n\v\f\r"), true
	case json.Number:
		return val.String(), true
	case int64:
		return strconv.FormatInt(val, 10), true
	case float64:
		return strconv.FormatFloat(val, 'g', -1, 64), true
	case decimal.Decimal:
		return stringz.FormatDecimal(val), true
	case bool:
		if val {
			return "1", true
		}
		return "0", true
	default:
		return "", false
	}
}

func decimalOf(val any) (decimal.Decimal, bool) {
	if d, ok := val.(decimal.Decimal); ok {
		return d, true
	}
	s, ok := numberText(val)
	if !ok || strings.ContainsRune(s, '\u2212') {
		// NewFromString accepts that minus sign, and SQLite doesn't.
		return decimal.Decimal{}, false
	}
	d, err := decimal.NewFromString(s)
	return d, err == nil
}

func intOf(val any, bits int) (int64, bool) {
	if n, ok := val.(int64); ok {
		return n, bits == 64 || (n >= -1<<(bits-1) && n < 1<<(bits-1))
	}
	d, ok := decimalOf(val)
	if !ok || !d.IsInteger() {
		return 0, false
	}
	n, err := strconv.ParseInt(d.BigInt().String(), 10, bits)
	return n, err == nil
}

func floatOf(val any, bits int) (float64, bool) {
	if f, ok := val.(float64); ok && (math.IsNaN(f) || math.IsInf(f, 0)) {
		return f, true
	}
	s, ok := numberText(val)
	if !ok || strings.ContainsAny(s, "xX_") {
		// Go reads 0x1p0 and 1_000 as numbers too.
		return 0, false
	}
	f, err := strconv.ParseFloat(s, bits)
	return f, err == nil
}

func boolOf(val any) (b, ok bool) {
	if b, ok = val.(bool); ok {
		return b, true
	}
	s, _ := numberText(val)
	switch strings.ToLower(s) {
	case "true", "1":
		return true, true
	case "false", "0":
		return false, true
	default:
		return false, false
	}
}

// timeLayouts are the layouts of a timestamp or a date. A time without a zone
// is in UTC.
var timeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999Z0700",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04",
	"2006-01-02 15:04",
	time.DateOnly,
}

// timeOf returns val as a time. As in CQL, a number is the milliseconds since
// the Unix epoch.
func timeOf(val any) (time.Time, bool) {
	switch val := val.(type) {
	case time.Time:
		return val.UTC(), true
	case int64, json.Number:
		n, ok := intOf(val, 64)
		return time.UnixMilli(n).UTC(), ok
	case string:
		for _, layout := range timeLayouts {
			if t, err := time.Parse(layout, strings.TrimSpace(val)); err == nil {
				return t.UTC(), true
			}
		}
	}
	return time.Time{}, false
}

// timeOfDay returns the time since midnight of val.
func timeOfDay(val any) (time.Duration, bool) {
	t, ok := val.(time.Time)
	if s, isString := val.(string); isString {
		for _, layout := range []string{"15:04:05.999999999", "15:04"} {
			var err error
			if t, err = time.Parse(layout, strings.TrimSpace(s)); err == nil {
				ok = true
				break
			}
		}
	}
	return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute +
		time.Duration(t.Second())*time.Second + time.Duration(t.Nanosecond()), ok
}

func textOf(val any) (string, bool) {
	switch val := val.(type) {
	case string:
		return val, true
	case []byte:
		return string(val), utf8.Valid(val)
	case bool:
		return strconv.FormatBool(val), true
	case time.Time:
		return val.Format(time.RFC3339Nano), true
	default:
		return numberText(val)
	}
}

func bytesOf(val any) ([]byte, bool) {
	switch val := val.(type) {
	case []byte:
		return val, true
	case string:
		return []byte(val), true
	default:
		return nil, false
	}
}

// literal returns val, a value from convertValue, as a CQL literal of type typ.
func literal(typ string, val any) string {
	switch val := val.(type) {
	case string:
		return stringz.SingleQuote(val)
	case []byte:
		return "0x" + hex.EncodeToString(val)
	case time.Time:
		if typ == typeDate {
			return stringz.SingleQuote(val.Format(time.DateOnly))
		}
		return stringz.SingleQuote(val.Format(timestampFormat))
	case time.Duration:
		return stringz.SingleQuote(formatTime(val))
	case net.IP:
		return stringz.SingleQuote(val.String())
	default:
		return fmt.Sprint(val)
	}
}

// needsFromJSON returns true if a value of type typ is inserted as JSON text,
// with CQL's fromJson function.
func needsFromJSON(typ string) bool {
	switch typ {
	case typeText, typeASCII, typeInet:
		return false
	default:
		return kindFromType(typ) == kind.Text
	}
}

// jsonArg returns val, the value of a column for which needsFromJSON returns
// true, as the arg of fromJson.
func jsonArg(typ string, val any) (any, error) {
	if val == nil {
		return nil, nil //nolint:nilnil
	}
	s, ok := textOf(val)
	if !ok {
		return nil, errz.Err(&valueError{val: val, typ: typ})
	}
	if typ == typeDuration {
		b, err := json.Marshal(s)
		return string(b), errz.Err(err)
	}
	if !json.Valid([]byte(s)) {
		return nil, errz.Wrap(&valueError{val: val, typ: typ}, "not JSON")
	}
	return quoteNumbers(s), nil
}

// quoteNumbers returns the JSON text s with each number quoted. Cassandra
// accepts a quoted number for a value of any numeric type, but reads a bare one
// as a double, which loses the digits of a large integer or decimal.
func quoteNumbers(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); {
		start := i
		switch c := s[i]; {
		case c == '"':
			for i++; s[i] != '"'; i++ {
				if s[i] == '\\' {
					i++
				}
			}
			i++
			sb.WriteString(s[start:i])
		case c == '-' || (c >= '0' && c <= '9'):
			for i < len(s) && strings.IndexByte("+-.eE0123456789", s[i]) >= 0 {
				i++
			}
			sb.WriteString(`"` + s[start:i] + `"`)
		default:
			sb.WriteByte(c)
			i++
		}
	}
	return sb.String()
}
