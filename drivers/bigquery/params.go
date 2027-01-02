package bigquery

import (
	sqldriver "database/sql/driver"
	"encoding/base64"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"cloud.google.com/go/bigquery"
	"cloud.google.com/go/civil"
	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// The GoogleSQL types of params that need particular handling.
const (
	typeInt64      = "INT64"
	typeFloat64    = "FLOAT64"
	typeBigNumeric = "BIGNUMERIC"
	typeBool       = "BOOL"
	typeString     = "STRING"
	typeBytes      = "BYTES"
	typeDate       = "DATE"
	typeTime       = "TIME"
	typeDatetime   = "DATETIME"
	typeTimestamp  = "TIMESTAMP"
	typeInterval   = "INTERVAL"
)

// paramFor returns v as a query parameter with an explicit type: that of
// column f, or, if f is nil, the type that suits v. A nil v is a NULL of that
// type, or of STRING if f is nil. A decimal without a column is a BIGNUMERIC,
// which holds any NUMERIC. A column whose type is an ARRAY, STRUCT or RANGE is
// an error.
func paramFor(f *bigquery.FieldSchema, v any) (*bigquery.QueryParameterValue, error) {
	arg, typ, err := normalizeArg(v)
	if err != nil {
		return nil, err
	}

	if f != nil {
		if f.Repeated || f.Type == bigquery.RecordFieldType || f.Type == bigquery.RangeFieldType {
			return nil, errz.Errorf("bigquery: column {%s}: a query parameter can't be of type %s", f.Name, typeName(f))
		}
		typ, _, _ = strings.Cut(typeName(f), "(")
	}

	p := &bigquery.QueryParameterValue{Type: bigquery.StandardSQLDataType{TypeKind: typ}}
	if arg == nil {
		// The client rejects a nil value, and sends this as NULL whatever the
		// type.
		p.Value = bigquery.NullString{}
		return p, nil
	}
	p.Value = argText(typ, arg)
	return p, nil
}

// normalizeArg converts v to nil or one of the types int64, float64, bool,
// string, []byte and time.Time, and returns the GoogleSQL type that suits v.
func normalizeArg(v any) (arg any, typ string, err error) {
	switch v := v.(type) {
	case *big.Rat:
		if v != nil {
			arg, err = decimalText(v)
			return arg, typeBigNumeric, err
		}
	case decimal.Decimal:
		return v.String(), typeBigNumeric, nil
	case *decimal.Decimal:
		if v != nil {
			return v.String(), typeBigNumeric, nil
		}
	case decimal.NullDecimal:
		if v.Valid {
			return v.Decimal.String(), typeBigNumeric, nil
		}
	case civil.Date:
		return v.In(time.UTC), typeDate, nil
	case civil.Time:
		return time.Date(1, time.January, 1, v.Hour, v.Minute, v.Second, v.Nanosecond, time.UTC), typeTime, nil
	case civil.DateTime:
		return v.In(time.UTC), typeDatetime, nil
	case *bigquery.IntervalValue:
		if v != nil {
			return intervalText(v), typeInterval, nil
		}
	default:
		return normalizeStdArg(v)
	}
	return nil, typeString, nil
}

// normalizeStdArg is normalizeArg for a type that database/sql can convert.
func normalizeStdArg(v any) (arg any, typ string, err error) {
	if arg, err = sqldriver.DefaultParameterConverter.ConvertValue(v); err != nil {
		return nil, "", errz.Wrap(err, "bigquery: query parameter")
	}
	switch v := arg.(type) {
	case nil:
		return nil, typeString, nil
	case int64:
		return v, typeInt64, nil
	case float64:
		return v, typeFloat64, nil
	case bool:
		return v, typeBool, nil
	case string:
		return v, typeString, nil
	case []byte:
		if v == nil {
			return nil, typeString, nil
		}
		return v, typeBytes, nil
	case time.Time:
		return v, typeTimestamp, nil
	default:
		return nil, "", errz.Errorf("bigquery: query parameter: unsupported type %T", v)
	}
}

// argText returns the text that the API expects for arg, which is from
// normalizeArg, as a parameter of type typ. BigQuery reports an error if the
// text isn't valid for the type.
func argText(typ string, arg any) string {
	switch arg := arg.(type) {
	case int64:
		return strconv.FormatInt(arg, 10)
	case float64:
		if typ == typeFloat64 {
			return strconv.FormatFloat(arg, 'g', -1, 64)
		}
		return stringz.FormatFloat(arg)
	case bool:
		return strconv.FormatBool(arg)
	case time.Time:
		return timeText(typ, arg)
	case []byte:
		if typ == typeBytes {
			return base64.StdEncoding.EncodeToString(arg)
		}
		if typ == typeTime {
			return cutTimeText(string(arg))
		}
		return string(arg)
	case string:
		if typ == typeBytes {
			return base64.StdEncoding.EncodeToString([]byte(arg))
		}
		if typ == typeTime {
			return cutTimeText(arg)
		}
		return arg
	default:
		// normalizeArg returns no other type.
		return ""
	}
}

// timeFractionRe matches the text of a time that has digits finer than
// microseconds.
var timeFractionRe = regexp.MustCompile(`^(\d{1,2}:\d{1,2}:\d{1,2}\.\d{6})\d+$`)

// cutTimeText drops digits finer than microseconds from s, the text of a TIME,
// as [timeText] does.
func cutTimeText(s string) string {
	return timeFractionRe.ReplaceAllString(s, "$1")
}

// timeText returns the text of t as a parameter of type typ. The formats drop
// digits finer than BigQuery's microseconds. A DATETIME or TIMESTAMP is in
// UTC. A DATE or TIME gets t's own date or clock time.
func timeText(typ string, t time.Time) string {
	switch typ {
	case typeDate:
		return t.Format(time.DateOnly)
	case typeTime:
		return t.Format("15:04:05.999999")
	case typeDatetime:
		return t.UTC().Format("2006-01-02 15:04:05.999999")
	case typeTimestamp:
		return t.UTC().Format("2006-01-02 15:04:05.999999") + "+00:00"
	default:
		return t.Format(time.RFC3339Nano)
	}
}
