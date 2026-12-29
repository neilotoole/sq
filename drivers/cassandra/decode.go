package cassandra

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math"
	"math/big"
	"net"
	"reflect"
	"strconv"
	"strings"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
	"github.com/samber/lo"
	inf "gopkg.in/inf.v0"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// The names of the CQL types that aren't composed of other types.
const (
	typeASCII     = "ascii"
	typeBigint    = "bigint"
	typeBlob      = "blob"
	typeBoolean   = "boolean"
	typeCounter   = "counter"
	typeDate      = "date"
	typeDecimal   = "decimal"
	typeDouble    = "double"
	typeDuration  = "duration"
	typeFloat     = "float"
	typeInet      = "inet"
	typeInt       = "int"
	typeSmallint  = "smallint"
	typeText      = "text"
	typeTime      = "time"
	typeTimestamp = "timestamp"
	typeTimeuuid  = "timeuuid"
	typeTinyint   = "tinyint"
	typeUUID      = "uuid"
	typeVarint    = "varint"
)

// simpleTypes maps gocql's type identifiers to the names of CQL types.
var simpleTypes = map[gocql.Type]string{ //nolint:exhaustive // The rest are composed of other types.
	gocql.TypeAscii:     typeASCII,
	gocql.TypeBigInt:    typeBigint,
	gocql.TypeBlob:      typeBlob,
	gocql.TypeBoolean:   typeBoolean,
	gocql.TypeCounter:   typeCounter,
	gocql.TypeDate:      typeDate,
	gocql.TypeDecimal:   typeDecimal,
	gocql.TypeDouble:    typeDouble,
	gocql.TypeDuration:  typeDuration,
	gocql.TypeFloat:     typeFloat,
	gocql.TypeInet:      typeInet,
	gocql.TypeInt:       typeInt,
	gocql.TypeSmallInt:  typeSmallint,
	gocql.TypeText:      typeText,
	gocql.TypeTime:      typeTime,
	gocql.TypeTimestamp: typeTimestamp,
	gocql.TypeTimeUUID:  typeTimeuuid,
	gocql.TypeTinyInt:   typeTinyint,
	gocql.TypeUUID:      typeUUID,
	gocql.TypeVarchar:   typeText,
	gocql.TypeVarint:    typeVarint,
}

// nativeTypes maps the names of simpleTypes to gocql's identifiers.
var nativeTypes = lo.Invert(simpleTypes)

// typeCustom is the name of a type that gocql doesn't know.
const typeCustom = "custom"

// isTypeName returns true if name is what typeName returns for a type that isn't
// user-defined.
func isTypeName(name string) bool {
	_, isNative := nativeTypes[name]
	return isNative || name == typeCustom
}

// typeName returns the CQL name of t, such as "map<text, int>". The protocol
// doesn't say whether a type is frozen.
func typeName(t gocql.TypeInfo) string {
	names := func(elems []gocql.TypeInfo) string {
		s := make([]string, len(elems))
		for i, elem := range elems {
			s[i] = typeName(elem)
		}
		return strings.Join(s, ", ")
	}
	switch t := t.(type) {
	case gocql.CollectionType:
		switch t.Type() { //nolint:exhaustive // A collection is one of three types.
		case gocql.TypeMap:
			return "map<" + names([]gocql.TypeInfo{t.Key, t.Elem}) + ">"
		case gocql.TypeSet:
			return "set<" + names([]gocql.TypeInfo{t.Elem}) + ">"
		default:
			return "list<" + names([]gocql.TypeInfo{t.Elem}) + ">"
		}
	case gocql.TupleTypeInfo:
		return "tuple<" + names(t.Elems) + ">"
	case gocql.VectorType:
		return "vector<" + typeName(t.SubType) + ", " + strconv.Itoa(t.Dimensions) + ">"
	case gocql.UDTTypeInfo:
		if isTypeName(t.Name) {
			// The quotes tell it apart from the other type, as they do in CQL.
			return stringz.DoubleQuote(t.Name)
		}
		return t.Name
	default:
		if name, ok := simpleTypes[t.Type()]; ok {
			return name
		}
		return typeCustom
	}
}

// kindFromType returns the kind of the CQL type typ, a type name from typeName
// or from the server's schema tables. The kind of a collection, a tuple, a
// vector or a user-defined type is kind.Text: its value is JSON.
func kindFromType(typ string) kind.Kind {
	switch typ {
	case typeTinyint, typeSmallint, typeInt, typeBigint, typeCounter:
		return kind.Int
	case typeVarint, typeDecimal:
		return kind.Decimal
	case typeFloat, typeDouble:
		return kind.Float
	case typeBoolean:
		return kind.Bool
	case typeTimestamp:
		return kind.Datetime
	case typeDate:
		return kind.Date
	case typeTime:
		return kind.Time
	case typeUUID, typeTimeuuid:
		return kind.UUID
	case typeBlob, typeCustom:
		return kind.Bytes
	default:
		if strings.HasPrefix(typ, "'") {
			// The class name of a custom type.
			return kind.Bytes
		}
		return kind.Text
	}
}

// scanType returns the type to scan a value of kind knd into.
func scanType(knd kind.Kind) reflect.Type {
	switch knd { //nolint:exhaustive // The rest are text.
	case kind.Int:
		return sqlz.RTypeNullInt64
	case kind.Decimal:
		return sqlz.RTypeNullDecimal
	case kind.Float:
		return sqlz.RTypeNullFloat64
	case kind.Bool:
		return sqlz.RTypeNullBool
	case kind.Datetime, kind.Date:
		return sqlz.RTypeNullTime
	case kind.Bytes:
		return sqlz.RTypeBytes
	default:
		return sqlz.RTypeNullString
	}
}

// cell holds the encoded value of a column. gocql decodes NULL to a zero value,
// so the driver decodes the value itself, with decode.
type cell struct {
	typ  gocql.TypeInfo
	data []byte // Nil for NULL.
}

var _ gocql.Unmarshaler = (*cell)(nil)

// UnmarshalCQL implements gocql.Unmarshaler. It retains data, which is valid
// until gocql reads the next row.
func (c *cell) UnmarshalCQL(typ gocql.TypeInfo, data []byte) error {
	c.typ, c.data = typ, data
	return nil
}

// decodeColumn returns the value of a column of type typ, whose encoded value
// is in cells: one for each element of a tuple, or else one.
//
// gocql doesn't distinguish a tuple of NULLs from a NULL tuple. Both are
// returned as nil.
func decodeColumn(typ gocql.TypeInfo, cells []cell) (any, error) {
	if _, ok := typ.(gocql.TupleTypeInfo); !ok {
		return decode(cells[0].typ, cells[0].data)
	}
	var buf bytes.Buffer
	isNull := true
	for i, c := range cells {
		isNull = isNull && c.data == nil
		buf.WriteByte(listDelim(i, '['))
		if err := writeJSON(&buf, c.typ, c.data); err != nil {
			return nil, err
		}
	}
	if isNull {
		return nil, nil //nolint:nilnil
	}
	buf.WriteByte(']')
	return buf.String(), nil
}

// decode returns the value of data, the encoding of a value of type typ, or nil
// if data is nil. The value has the type that scanType's type can scan.
func decode(typ gocql.TypeInfo, data []byte) (any, error) {
	name := typeName(typ)
	switch {
	case data == nil:
		return nil, nil //nolint:nilnil
	case name == typeText, name == typeASCII:
		return string(data), nil
	case kindFromType(name) == kind.Bytes:
		return bytes.Clone(data), nil
	case len(data) == 0:
		// Cassandra allows an empty value for most types, a relic of Thrift.
		// It isn't a value of the type.
		return nil, nil //nolint:nilnil
	}

	var err error
	switch name {
	case typeTinyint, typeSmallint, typeInt, typeBigint, typeCounter:
		var v int64
		err = typ.Unmarshal(data, &v)
		return v, errz.Err(err)
	case typeVarint:
		var v big.Int
		err = typ.Unmarshal(data, &v)
		return v.String(), errz.Err(err)
	case typeDecimal:
		var v inf.Dec
		err = typ.Unmarshal(data, &v)
		if v.Scale() < 0 {
			// To Cassandra, 1e3 isn't 1000 in a partition key.
			return v.UnscaledBig().String() + "e" + strconv.Itoa(-int(v.Scale())), errz.Err(err)
		}
		return v.String(), errz.Err(err)
	case typeFloat:
		var v float32
		err = typ.Unmarshal(data, &v)
		return widen(v), errz.Err(err)
	case typeDouble:
		var v float64
		err = typ.Unmarshal(data, &v)
		return v, errz.Err(err)
	case typeBoolean:
		return data[0] != 0, nil
	case typeTimestamp, typeDate:
		var v time.Time
		err = typ.Unmarshal(data, &v)
		return v.UTC(), errz.Err(err)
	case typeTime:
		var v time.Duration
		err = typ.Unmarshal(data, &v)
		return formatTime(v), errz.Err(err)
	case typeUUID, typeTimeuuid:
		var v gocql.UUID
		err = typ.Unmarshal(data, &v)
		return v.String(), errz.Err(err)
	case typeInet:
		return net.IP(data).String(), nil
	case typeDuration:
		var v gocql.Duration
		err = typ.Unmarshal(data, &v)
		return formatDuration(v), errz.Err(err)
	default:
		var buf bytes.Buffer
		if err = writeJSON(&buf, typ, data); err != nil {
			return nil, err
		}
		return buf.String(), nil
	}
}

// widen returns the float64 with the fewest digits that's the same float32 as f:
// 1.1, and not 1.10000002384185791015625.
func widen(f float32) float64 {
	f64, _ := strconv.ParseFloat(strconv.FormatFloat(float64(f), 'g', -1, 32), 64)
	return f64
}

// formatTime returns the time of day that's d after midnight.
func formatTime(d time.Duration) string {
	return time.Time{}.Add(d).Format("15:04:05.999999999")
}

// formatDuration returns d as a CQL literal, such as "1y2mo3d4h5m6s7ms8us9ns".
func formatDuration(d gocql.Duration) string {
	var sb strings.Builder
	months, days, nanos := int64(d.Months), int64(d.Days), d.Nanoseconds
	if months < 0 || days < 0 || nanos < 0 {
		// The parts of a duration have the same sign.
		sb.WriteByte('-')
	}
	write := func(n, per uint64, unit string) uint64 {
		if n >= per {
			sb.WriteString(strconv.FormatUint(n/per, 10) + unit)
		}
		return n % per
	}
	abs := func(n int64) uint64 {
		if n < 0 {
			return -uint64(n) //nolint:gosec // Correct for math.MinInt64 too.
		}
		return uint64(n)
	}
	write(write(abs(months), 12, "y"), 1, "mo")
	write(abs(days), 1, "d")
	n := abs(nanos)
	n = write(n, uint64(time.Hour), "h")
	n = write(n, uint64(time.Minute), "m")
	n = write(n, uint64(time.Second), "s")
	n = write(n, uint64(time.Millisecond), "ms")
	n = write(n, uint64(time.Microsecond), "us")
	write(n, 1, "ns")
	if sb.Len() == 0 {
		return "0s"
	}
	return sb.String()
}

// listDelim returns the byte that precedes element i of a JSON list or object
// that starts with first.
func listDelim(i int, first byte) byte {
	if i == 0 {
		return first
	}
	return ','
}

// writeJSON writes the value of data, the encoding of a value of type typ, to
// buf as JSON that CQL's fromJson function reads as the same value.
func writeJSON(buf *bytes.Buffer, typ gocql.TypeInfo, data []byte) error {
	if data == nil {
		buf.WriteString("null")
		return nil
	}

	switch t := typ.(type) {
	case gocql.CollectionType:
		if t.Type() == gocql.TypeMap {
			return writeJSONMap(buf, t, data)
		}
		return writeJSONList(buf, t, data)
	case gocql.VectorType:
		var cells []cell
		if err := t.Unmarshal(data, &cells); err != nil {
			return errz.Err(err)
		}
		return writeJSONCells(buf, cells)
	case gocql.TupleTypeInfo:
		cells, err := readFields(t.Elems, data)
		if err != nil {
			return err
		}
		return writeJSONCells(buf, cells)
	case gocql.UDTTypeInfo:
		types := make([]gocql.TypeInfo, len(t.Elements))
		for i, field := range t.Elements {
			types[i] = field.Type
		}
		cells, err := readFields(types, data)
		if err != nil {
			return err
		}
		for i, c := range cells {
			buf.WriteByte(listDelim(i, '{'))
			writeJSONString(buf, jsonFieldName(t.Elements[i].Name))
			buf.WriteByte(':')
			if err = writeJSON(buf, c.typ, c.data); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	default:
		return writeJSONScalar(buf, typ, data)
	}
}

// jsonFieldName returns the JSON name of the field name of a user-defined type.
// As in CQL, a name that isn't lower case is quoted.
func jsonFieldName(name string) string {
	if name != strings.ToLower(name) {
		return `"` + name + `"`
	}
	return name
}

func writeJSONCells(buf *bytes.Buffer, cells []cell) error {
	if len(cells) == 0 {
		buf.WriteString("[]")
		return nil
	}
	for i, c := range cells {
		buf.WriteByte(listDelim(i, '['))
		if err := writeJSON(buf, c.typ, c.data); err != nil {
			return err
		}
	}
	buf.WriteByte(']')
	return nil
}

func writeJSONList(buf *bytes.Buffer, typ gocql.CollectionType, data []byte) error {
	n, data, err := readLen(data)
	if err != nil {
		return err
	}
	var cells []cell
	for range n {
		c := cell{typ: typ.Elem}
		if c.data, data, err = readValue(data); err != nil {
			return err
		}
		cells = append(cells, c)
	}
	return writeJSONCells(buf, cells)
}

func writeJSONMap(buf *bytes.Buffer, typ gocql.CollectionType, data []byte) error {
	n, data, err := readLen(data)
	if err != nil {
		return err
	}
	if n == 0 {
		buf.WriteString("{}")
		return nil
	}
	for i := range n {
		var key, val []byte
		if key, data, err = readValue(data); err != nil {
			return err
		}
		if val, data, err = readValue(data); err != nil {
			return err
		}
		buf.WriteByte(listDelim(i, '{'))

		// The key of a JSON object is a string: the key's JSON, unless that's
		// a string already.
		var keyBuf bytes.Buffer
		if err = writeJSON(&keyBuf, typ.Key, key); err != nil {
			return err
		}
		switch keyBuf.Bytes()[0] {
		case '"':
			buf.Write(keyBuf.Bytes())
		case '[', '{':
			// quoteNumbers doesn't look inside a string.
			writeJSONString(buf, quoteNumbers(keyBuf.String()))
		default:
			writeJSONString(buf, keyBuf.String())
		}
		buf.WriteByte(':')
		if err = writeJSON(buf, typ.Elem, val); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

func writeJSONScalar(buf *bytes.Buffer, typ gocql.TypeInfo, data []byte) error {
	val, err := decode(typ, data)
	if err != nil {
		return err
	}
	switch val := val.(type) {
	case nil:
		buf.WriteString("null")
	case int64:
		buf.WriteString(strconv.FormatInt(val, 10))
	case float64:
		switch {
		case math.IsNaN(val):
			buf.WriteString(`"NaN"`)
		case math.IsInf(val, 1):
			buf.WriteString(`"Infinity"`)
		case math.IsInf(val, -1):
			buf.WriteString(`"-Infinity"`)
		default:
			buf.WriteString(strconv.FormatFloat(val, 'g', -1, 64))
		}
	case bool:
		buf.WriteString(strconv.FormatBool(val))
	case []byte:
		writeJSONString(buf, "0x"+hex.EncodeToString(val))
	case time.Time:
		if typeName(typ) == typeDate {
			writeJSONString(buf, val.Format(time.DateOnly))
		} else {
			writeJSONString(buf, val.Format(timestampFormat))
		}
	case string:
		if kindFromType(typeName(typ)) == kind.Decimal {
			buf.WriteString(val)
		} else {
			writeJSONString(buf, val)
		}
	default:
		return errz.Errorf("cassandra: unexpected value type {%T}", val)
	}
	return nil
}

func writeJSONString(buf *bytes.Buffer, s string) {
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)           // Encoding a string can't fail.
	buf.Truncate(buf.Len() - 1) // Encode adds a newline.
}

// readFields reads the values of a tuple or a user-defined type. A value that
// was written before a field was added to the type doesn't have the field.
func readFields(types []gocql.TypeInfo, data []byte) ([]cell, error) {
	cells := make([]cell, len(types))
	for i, typ := range types {
		cells[i].typ = typ
		if len(data) == 0 {
			continue
		}
		var err error
		if cells[i].data, data, err = readValue(data); err != nil {
			return nil, err
		}
	}
	return cells, nil
}

// readLen reads the 32-bit length at the start of data, and returns it with the
// rest of data. A negative length means NULL.
func readLen(data []byte) (n int, rest []byte, err error) {
	if len(data) < 4 {
		return 0, nil, errz.New("cassandra: malformed value: too short")
	}
	return int(int32(binary.BigEndian.Uint32(data))), data[4:], nil //nolint:gosec // It's signed.
}

// readValue reads the value at the start of data, which is preceded by its
// length, and returns it with the rest of data.
func readValue(data []byte) (val, rest []byte, err error) {
	n, rest, err := readLen(data)
	switch {
	case err != nil:
		return nil, nil, err
	case n < 0:
		return nil, rest, nil
	case n > len(rest):
		return nil, nil, errz.New("cassandra: malformed value: too short")
	default:
		return rest[:n:n], rest[n:], nil
	}
}
