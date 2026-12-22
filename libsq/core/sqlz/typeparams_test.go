package sqlz_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlz"
)

func i64(v int64) *int64 { return &v }

// setField sets f, the field named name, to a non-zero value derived from n.
// Callers pass a different n per field, so no two fields share a value. A
// field of a kind it doesn't handle fails the test, so a new kind gets handled.
func setField(t *testing.T, f reflect.Value, name string, n int64) {
	t.Helper()
	switch {
	case f.Kind() == reflect.Pointer && f.Type().Elem().Kind() == reflect.Int64:
		v := reflect.New(f.Type().Elem())
		v.Elem().SetInt(n)
		f.Set(v)
	case f.Type() == reflect.TypeFor[sqlz.TimeZone]():
		f.Set(reflect.ValueOf(sqlz.TimeZone{Name: "America/Denver"}))
	case f.Kind() == reflect.Bool:
		f.SetBool(true)
	case f.Kind() == reflect.String:
		f.SetString(fmt.Sprintf("x%d", n))
	default:
		t.Fatalf("setField: field %s has unhandled type %s", name, f.Type())
	}
}

// fillTypeParams returns a TypeParams with every field set by setField.
func fillTypeParams(t *testing.T) *sqlz.TypeParams {
	t.Helper()
	p := &sqlz.TypeParams{}
	v := reflect.ValueOf(p).Elem()
	for i := range v.NumField() {
		setField(t, v.Field(i), v.Type().Field(i).Name, int64(i+1))
	}
	return p
}

func TestTypeParams_Clone(t *testing.T) {
	require.Nil(t, (*sqlz.TypeParams)(nil).Clone())
	orig := &sqlz.TypeParams{Precision: i64(5), Scale: i64(0), LengthMax: true, LengthUnit: "char"}
	got := orig.Clone()
	require.Equal(t, orig, got)
	require.NotSame(t, orig, got)
	require.NotSame(t, orig.Scale, got.Scale)
	*got.Scale = 9
	require.Equal(t, int64(0), *orig.Scale)
}

func TestTypeParams_IsZero(t *testing.T) {
	require.True(t, (*sqlz.TypeParams)(nil).IsZero())
	require.True(t, (&sqlz.TypeParams{}).IsZero())
	require.False(t, (&sqlz.TypeParams{Scale: i64(0)}).IsZero()) // 0 is a real value

	// Each field on its own makes the value non-zero, so IsZero can't skip a field.
	typ := reflect.TypeFor[sqlz.TypeParams]()
	for i := range typ.NumField() {
		p := &sqlz.TypeParams{}
		setField(t, reflect.ValueOf(p).Elem().Field(i), typ.Field(i).Name, int64(i+1))
		require.False(t, p.IsZero(), typ.Field(i).Name)
	}
}

func TestTypeInfo_Clone(t *testing.T) {
	require.Nil(t, (*sqlz.TypeInfo)(nil).Clone())
	orig := &sqlz.TypeInfo{
		BaseType: "varchar", ColumnType: "varchar(11)",
		TypeParams: &sqlz.TypeParams{Length: i64(11)},
	}
	got := orig.Clone()
	require.Equal(t, orig, got)
	require.NotSame(t, orig, got)
	require.NotSame(t, orig.TypeParams, got.TypeParams)
}

// TestTypeParams_Clone_AllFieldsCovered is a reflective guard: every field
// gets a distinct value, so Clone must copy each field from the right source,
// and no pointer may be shared with the original.
func TestTypeParams_Clone_AllFieldsCovered(t *testing.T) {
	orig := fillTypeParams(t)
	got := orig.Clone()
	require.Equal(t, orig, got, "TypeParams.Clone missing or misplacing a field")

	ov, gv := reflect.ValueOf(orig).Elem(), reflect.ValueOf(got).Elem()
	for i := range ov.NumField() {
		if ov.Field(i).Kind() != reflect.Pointer {
			continue
		}
		require.NotSame(t, ov.Field(i).Interface(), gv.Field(i).Interface(), ov.Type().Field(i).Name)
	}
}

// TestTypeParams_Clone_EachFieldAlone clones a TypeParams with one field set
// and the rest zero, for each field. It catches a Clone that copies a field
// from the wrong source, such as Zerofill into Unsigned, which
// TestTypeParams_Clone_AllFieldsCovered misses because every bool there is
// true.
func TestTypeParams_Clone_EachFieldAlone(t *testing.T) {
	typ := reflect.TypeFor[sqlz.TypeParams]()
	for i := range typ.NumField() {
		p := &sqlz.TypeParams{}
		setField(t, reflect.ValueOf(p).Elem().Field(i), typ.Field(i).Name, int64(i+1))
		require.Equal(t, p, p.Clone(), typ.Field(i).Name)
	}
}

func TestTypeParams_JSONKeys(t *testing.T) {
	b, err := json.Marshal(fillTypeParams(t))
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	require.ElementsMatch(t, []string{
		"length", "length_max", "precision", "precision_max", "scale", "display_width",
		"datetime_precision", "binary_precision", "unsigned", "zerofill", "low_cardinality",
		"length_unit", "time_zone",
	}, keys)

	require.Equal(t, map[string]any{"name": "America/Denver"}, m["time_zone"])

	b, err = json.Marshal(&sqlz.TypeParams{Scale: i64(0)})
	require.NoError(t, err)
	require.Equal(t, `{"scale":0}`, string(b))

	b, err = json.Marshal(sqlz.TypeInfo{
		BaseType: "integer", ColumnType: "integer",
		TypeParams: &sqlz.TypeParams{},
	})
	require.NoError(t, err)
	require.Equal(t, `{"base_type":"integer","column_type":"integer"}`, string(b))
}
