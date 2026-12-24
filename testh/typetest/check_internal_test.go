package typetest

import (
	"encoding/json"
	"reflect"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func Test_inspectColumnJSON(t *testing.T) {
	b, err := inspectColumnJSON(&metadata.Column{Name: "c", BaseType: "int", ColumnType: "int"})
	require.NoError(t, err)
	require.Contains(t, string(b), `"base_type": "int"`)

	// The writer prints a nil column as null, which must not decode as a
	// column with every field empty.
	_, err = inspectColumnJSON(nil)
	require.ErrorContains(t, err, "column is null")
}

// Test_diffRebuild_output checks that the rebuild reads the underlying
// type's fields from the inspect JSON, not from the metadata: the real
// writer prints both the same, so colJSON is replaced to make them differ.
func Test_diffRebuild_output(t *testing.T) {
	length := func(n int64) *sqlz.TypeParams { return &sqlz.TypeParams{Length: &n} }
	rebuild := func(f TypeFields) string {
		if f.TypeParams != nil && f.TypeParams.Length != nil {
			return f.BaseType + "(" + strconv.FormatInt(*f.TypeParams.Length, 10) + ")"
		}
		return f.BaseType
	}
	underlying := &sqlz.TypeInfo{BaseType: "varchar", ColumnType: "varchar(11)", TypeParams: length(11)}
	want := Column{
		Case: &Case{Name: "ssn", Decl: "dbo.ssn"}, Name: "col_ssn", BaseType: "ssn", TypeSchema: "dbo",
		ColumnType: "ssn", UnderlyingType: underlying, Kind: kind.Text,
	}
	got := &metadata.Column{
		Name: "col_ssn", BaseType: "ssn", TypeSchema: "dbo", ColumnType: "ssn", Kind: kind.Text,
		UnderlyingType: underlying.Clone(),
	}

	require.Empty(t, diffRebuild("TableMetadata", "v9.1.0", rebuild, got, want, inspectColumnJSON))

	// The output dropped the underlying_type the metadata has.
	msgs := diffRebuild("TableMetadata", "v9.1.0", rebuild, got, want,
		editColumnJSON(func(m map[string]any) { delete(m, "underlying_type") }))
	require.Len(t, msgs, 1)
	require.Contains(t, msgs[0], "underlying_type: want ")
	require.Contains(t, msgs[0], "but the inspect JSON has none")

	// The output's underlying type_params differ from the metadata's: the
	// rebuild uses the output's.
	msgs = diffRebuild("TableMetadata", "v9.1.0", rebuild, got, want,
		editColumnJSON(func(m map[string]any) {
			m["underlying_type"].(map[string]any)["type_params"] = map[string]any{"length": 12}
		}))
	require.Len(t, msgs, 1)
	require.Contains(t, msgs[0], `underlying_type column_type rebuilt from {"type_params":{"length":12},`+
		`"base_type":"varchar"}: want "varchar(11)", got "varchar(12)"`)
}

// Test_diffRebuild_outputFields checks that each field the rule gets comes
// from the inspect JSON: each edit makes the JSON differ from the metadata
// in one field, and the rebuilt column_type must show the JSON's value.
func Test_diffRebuild_outputFields(t *testing.T) {
	// rule writes every field it gets: schema.base(length), wrapped in
	// Nullable(...) for a nullable column.
	rule := func(f TypeFields) string {
		s := f.BaseType
		if f.TypeParams != nil && f.TypeParams.Length != nil {
			s += "(" + strconv.FormatInt(*f.TypeParams.Length, 10) + ")"
		}
		if f.TypeSchema != "" {
			s = f.TypeSchema + "." + s
		}
		if f.Nullable {
			s = "Nullable(" + s + ")"
		}
		return s
	}
	n := int64(11)
	underlying := &sqlz.TypeInfo{BaseType: "varchar", ColumnType: "varchar(11)", TypeParams: &sqlz.TypeParams{Length: &n}}
	want := Column{
		Case: &Case{Name: "ssn", Decl: "dbo.ssn"}, Name: "col_ssn", BaseType: "ssn", TypeSchema: "dbo",
		ColumnType: "dbo.ssn", UnderlyingType: underlying, Kind: kind.Text,
	}
	got := &metadata.Column{
		Name: "col_ssn", BaseType: "ssn", TypeSchema: "dbo", ColumnType: "dbo.ssn", Kind: kind.Text,
		UnderlyingType: underlying.Clone(),
	}
	require.Empty(t, diffRebuild("TableMetadata", "v9.1.0", rule, got, want, inspectColumnJSON))

	// The column's own type_params come from the JSON too, even where the
	// metadata has some: here the metadata says 16 and the JSON says 12.
	t.Run("type_params", func(t *testing.T) {
		n := int64(16)
		want := Column{
			Case: &Case{Name: "v", Decl: "VARCHAR(16)"}, Name: "col_v", BaseType: "varchar",
			ColumnType: "varchar(16)", Kind: kind.Text,
		}
		got := &metadata.Column{
			Name: "col_v", BaseType: "varchar", ColumnType: "varchar(16)", Kind: kind.Text,
			TypeParams: &sqlz.TypeParams{Length: &n},
		}
		require.Empty(t, diffRebuild("TableMetadata", "v9.1.0", rule, got, want, inspectColumnJSON))
		msgs := diffRebuild("TableMetadata", "v9.1.0", rule, got, want,
			editColumnJSON(func(m map[string]any) { m["type_params"] = map[string]any{"length": 12} }))
		require.Len(t, msgs, 1)
		require.Contains(t, msgs[0], `want "varchar(16)", got "varchar(12)"`)
	})

	testCases := []struct {
		name    string
		edit    func(m map[string]any)
		wantMsg string
	}{
		{"base_type", func(m map[string]any) { m["base_type"] = "tin" }, `want "dbo.ssn", got "dbo.tin"`},
		{"type_schema", func(m map[string]any) { m["type_schema"] = "hr" }, `want "dbo.ssn", got "hr.ssn"`},
		{"nullable", func(m map[string]any) { m["nullable"] = true }, `want "dbo.ssn", got "Nullable(dbo.ssn)"`},
		{
			"underlying_base_type",
			func(m map[string]any) { m["underlying_type"].(map[string]any)["base_type"] = "char" },
			`want "varchar(11)", got "char(11)"`,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			msgs := diffRebuild("TableMetadata", "v9.1.0", rule, got, want, editColumnJSON(tc.edit))
			require.Len(t, msgs, 1)
			require.Contains(t, msgs[0], tc.wantMsg)
		})
	}
}

// Test_diffRebuild_exactKeys checks that the rebuild reads each field only
// under its exact key, as a client reading the output by key does:
// json.Unmarshal alone would also accept a key in another case.
func Test_diffRebuild_exactKeys(t *testing.T) {
	// rule writes every field it gets: schema.base(length), wrapped in
	// Nullable(...) for a nullable column.
	rule := func(f TypeFields) string {
		s := f.BaseType
		if f.TypeParams != nil && f.TypeParams.Length != nil {
			s += "(" + strconv.FormatInt(*f.TypeParams.Length, 10) + ")"
		}
		if f.TypeSchema != "" {
			s = f.TypeSchema + "." + s
		}
		if f.Nullable {
			s = "Nullable(" + s + ")"
		}
		return s
	}
	n := int64(11)
	underlying := &sqlz.TypeInfo{BaseType: "varchar", ColumnType: "varchar(11)", TypeParams: &sqlz.TypeParams{Length: &n}}
	want := Column{
		Case: &Case{Name: "ssn", Decl: "dbo.ssn"}, Name: "col_ssn", BaseType: "ssn", TypeSchema: "dbo",
		ColumnType: "Nullable(dbo.ssn(11))", UnderlyingType: underlying, Kind: kind.Text, Nullable: true,
	}
	got := &metadata.Column{
		Name: "col_ssn", BaseType: "ssn", TypeSchema: "dbo", ColumnType: "Nullable(dbo.ssn(11))", Kind: kind.Text,
		Nullable: true, TypeParams: &sqlz.TypeParams{Length: &n}, UnderlyingType: underlying.Clone(),
	}
	require.Empty(t, diffRebuild("TableMetadata", "v9.1.0", rule, got, want, inspectColumnJSON))

	// Each edit renames one key the rule reads to another case, which then
	// reads as absent.
	rename := func(m map[string]any, from, to string) {
		m[to] = m[from]
		delete(m, from)
	}
	testCases := []struct {
		name    string
		edit    func(m map[string]any)
		wantMsg string
	}{
		{
			"base_type", func(m map[string]any) { rename(m, "base_type", "BASE_TYPE") },
			`want "Nullable(dbo.ssn(11))", got "Nullable(dbo.(11))"`,
		},
		{
			"type_schema", func(m map[string]any) { rename(m, "type_schema", "Type_Schema") },
			`want "Nullable(dbo.ssn(11))", got "Nullable(ssn(11))"`,
		},
		{
			"nullable", func(m map[string]any) { rename(m, "nullable", "NULLABLE") },
			`want "Nullable(dbo.ssn(11))", got "dbo.ssn(11)"`,
		},
		{
			"type_params", func(m map[string]any) { rename(m, "type_params", "Type_Params") },
			`want "Nullable(dbo.ssn(11))", got "Nullable(dbo.ssn)"`,
		},
		{
			"type_params_length",
			func(m map[string]any) { rename(m["type_params"].(map[string]any), "length", "LENGTH") },
			`want "Nullable(dbo.ssn(11))", got "Nullable(dbo.ssn)"`,
		},
		{
			"underlying_type", func(m map[string]any) { rename(m, "underlying_type", "Underlying_Type") },
			"underlying_type: want ",
		},
		{
			"underlying_base_type",
			func(m map[string]any) { rename(m["underlying_type"].(map[string]any), "base_type", "Base_Type") },
			`underlying_type column_type rebuilt from {"type_params":{"length":11},"base_type":""}: ` +
				`want "varchar(11)", got "(11)"`,
		},
		{
			"underlying_type_params",
			func(m map[string]any) { rename(m["underlying_type"].(map[string]any), "type_params", "TYPE_PARAMS") },
			`underlying_type column_type rebuilt from {"base_type":"varchar"}: ` +
				`want "varchar(11)", got "varchar"`,
		},
		{
			"underlying_type_params_length",
			func(m map[string]any) {
				u := m["underlying_type"].(map[string]any)
				rename(u["type_params"].(map[string]any), "length", "Length")
			},
			`want "varchar(11)", got "varchar"`,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			msgs := diffRebuild("TableMetadata", "v9.1.0", rule, got, want, editColumnJSON(tc.edit))
			require.Len(t, msgs, 1, "messages: %v", msgs)
			require.Contains(t, msgs[0], "column col_ssn (dbo.ssn) on server v9.1.0")
			require.Contains(t, msgs[0], tc.wantMsg)
		})
	}

	// A key repeated later in another case, with a zero value: json.Unmarshal
	// alone lets the later key win, reading length 0 and nullable false; the
	// rebuild must read the exact keys' values, as a client does.
	t.Run("later_key_in_other_case", func(t *testing.T) {
		raw := []byte(`{"base_type":"ssn","type_schema":"dbo","nullable":true,"NULLABLE":false,` +
			`"type_params":{"length":11,"LENGTH":0},` +
			`"underlying_type":{"base_type":"varchar","type_params":{"length":11,"Length":0}}}`)
		var plain TypeFields
		require.NoError(t, json.Unmarshal(raw, &plain))
		require.False(t, plain.Nullable, "json.Unmarshal reads the later key")
		require.Equal(t, int64(0), *plain.TypeParams.Length, "json.Unmarshal reads the later key")

		colJSON := func(*metadata.Column) ([]byte, error) { return raw, nil }
		require.Empty(t, diffRebuild("TableMetadata", "v9.1.0", rule, got, want, colJSON))
	})

	// A number beyond float64's precision is read exactly.
	t.Run("large_number", func(t *testing.T) {
		big := int64(1<<53 + 1)
		want := Column{
			Case: &Case{Name: "v", Decl: "VARCHAR(n)"}, Name: "col_v", BaseType: "varchar",
			ColumnType: "varchar(9007199254740993)", Kind: kind.Text,
		}
		got := &metadata.Column{
			Name: "col_v", BaseType: "varchar", ColumnType: want.ColumnType, Kind: kind.Text,
			TypeParams: &sqlz.TypeParams{Length: &big},
		}
		require.Empty(t, diffRebuild("TableMetadata", "v9.1.0", rule, got, want, inspectColumnJSON))
	})
}

func Test_tableColumnJSON(t *testing.T) {
	b, err := tableColumnJSON([]byte(`{"name":"t","columns":[{"name":"c"}]}`))
	require.NoError(t, err)
	require.JSONEq(t, `{"name":"c"}`, string(b))

	// The columns are read only under the exact key, as a client reads
	// them.
	_, err = tableColumnJSON([]byte(`{"name":"t","COLUMNS":[{"name":"c"}]}`))
	require.ErrorContains(t, err, "inspect JSON: no columns key")

	_, err = tableColumnJSON([]byte(`{"columns":[{"name":"c"},{"name":"d"}]}`))
	require.ErrorContains(t, err, "want 1 column, got 2")

	_, err = tableColumnJSON([]byte(`{"columns":{}}`))
	require.ErrorContains(t, err, "decode inspect JSON columns")
}

// flatInner and the flat* types below are for Test_checkFlat.
type flatInner struct {
	Length *int64 `json:"length"`
}

type flatOK struct {
	P     *flatInner `json:"p"`
	PP    **string   `json:"pp"`
	S     string     `json:"s"`
	F     float64    `json:"f,omitempty"`
	Inner flatInner  `json:"inner"`
	U     uint8      `json:"u"`
	B     bool       `json:"b"`
}

type flatEmbedded struct {
	flatInner
}

// FlatExported is exported, so that embedding it is caught as an embed,
// not as an unexported field.
type FlatExported struct {
	S string `json:"s"`
}

type flatExportedEmbed struct {
	*FlatExported `json:"e"`
}

type flatUnexported struct {
	s string
}

type flatUntagged struct {
	S string
}

type flatDash struct {
	S string `json:"-"`
}

type flatQuote struct {
	S string `json:"a'b"` //nolint:staticcheck // the malformed name is the case tested
}

type flatUpper struct {
	S string `json:"S"`
}

// flatSelf decodes itself.
type flatSelf struct {
	S string `json:"s"`
}

func (f *flatSelf) UnmarshalJSON([]byte) error { return nil }

// flatText decodes itself from a JSON string.
type flatText int

func (f *flatText) UnmarshalText([]byte) error { return nil }

type flatFieldSelf struct {
	T *flatText `json:"t"`
}

type flatNestedSelf struct {
	N flatSelf `json:"n"`
}

type flatStringOpt struct {
	B bool `json:"b,string"`
}

type flatLaterOpt struct {
	B bool `json:"b,omitempty,string"`
}

type flatOptsOK struct {
	A *int64 `json:"a,omitempty,omitzero"`
}

// flatValueSelf decodes itself with a value receiver.
type flatValueSelf int

func (flatValueSelf) UnmarshalText([]byte) error { return nil }

type flatFieldValueSelf struct {
	V flatValueSelf `json:"v"`
}

type flatTwice struct {
	A string `json:"x"`
	B string `json:"x,omitempty"` //nolint:revive // the repeated name is the case tested
}

type flatSlice struct {
	S []string `json:"s"`
}

type flatMap struct {
	M map[string]int `json:"m"`
}

type flatAny struct {
	A any `json:"a"`
}

type flatNestedBad struct {
	P *flatSlice `json:"p"`
}

func Test_checkFlat(t *testing.T) {
	// The types DiffRebuild decodes are flat.
	require.NotPanics(t, func() { checkFlat(reflect.TypeFor[*columnFields]()) })
	require.NotPanics(t, func() { checkFlat(reflect.TypeFor[flatOK]()) })
	require.NotPanics(t, func() { checkFlat(reflect.TypeFor[flatOptsOK]()) })

	_ = flatUnexported{s: ""} // Keep the field from being reported as unused.
	for _, tc := range []struct {
		typ  reflect.Type
		want string
	}{
		{reflect.TypeFor[string](), "is not a struct"},
		{reflect.TypeFor[flatEmbedded](), "flatInner: field is unexported or embedded"},
		{reflect.TypeFor[flatExportedEmbed](), "flatExportedEmbed.FlatExported: field is unexported or embedded"},
		{reflect.TypeFor[flatUnexported](), "flatUnexported.s: field is unexported or embedded"},
		{reflect.TypeFor[flatUntagged](), `flatUntagged.S: json name "" is not lowercase`},
		{reflect.TypeFor[flatDash](), `flatDash.S: json name "-" is not lowercase`},
		{reflect.TypeFor[flatQuote](), `flatQuote.S: json name "a'b" is not lowercase`},
		{reflect.TypeFor[flatUpper](), `flatUpper.S: json name "S" is not lowercase`},
		{reflect.TypeFor[flatSelf](), "typetest.flatSelf decodes itself"},
		{reflect.TypeFor[flatFieldSelf](), "flatFieldSelf.T: field of type *typetest.flatText decodes itself"},
		{reflect.TypeFor[flatNestedSelf](), "flatNestedSelf.N: field of type typetest.flatSelf decodes itself"},
		{reflect.TypeFor[flatFieldValueSelf](), "flatFieldValueSelf.V: field of type typetest.flatValueSelf decodes itself"},
		{reflect.TypeFor[flatStringOpt](), `flatStringOpt.B: json tag options "string" are not only`},
		{reflect.TypeFor[flatLaterOpt](), `flatLaterOpt.B: json tag options "omitempty,string" are not only`},
		{reflect.TypeFor[flatTwice](), `flatTwice.B: json name "x" is used twice`},
		{reflect.TypeFor[flatSlice](), "flatSlice.S: field of type []string is not supported"},
		{reflect.TypeFor[flatMap](), "flatMap.M: field of type map[string]int is not supported"},
		{reflect.TypeFor[flatAny](), "flatAny.A: field of type interface {} is not supported"},
		{reflect.TypeFor[flatNestedBad](), "flatSlice.S: field of type []string is not supported"},
	} {
		t.Run(tc.typ.String(), func(t *testing.T) {
			defer func() {
				r := recover()
				require.NotNil(t, r)
				require.Contains(t, r, tc.want)
			}()
			checkFlat(tc.typ)
		})
	}

	// decodeExact checks v before decoding anything, even input that doesn't
	// decode.
	require.Panics(t, func() { _ = decodeExact([]byte(`{`), &flatSlice{}) })
}

func Test_fmtJSON(t *testing.T) {
	require.Equal(t, "none", fmtJSON(&sqlz.TypeParams{}))
	require.Equal(t, "none", fmtJSON((*sqlz.TypeInfo)(nil)))
	// Not HTML-escaped.
	require.Equal(t, `{"base_type":"ARRAY<STRING>"}`, fmtJSON(map[string]string{"base_type": "ARRAY<STRING>"}))
}

// Test_diffRebuild_errors checks that a failure to get the inspect JSON, or
// a rule that panics, is reported against the column rather than passing.
func Test_diffRebuild_errors(t *testing.T) {
	want := Column{
		Case: &Case{Name: "x", Decl: "VARCHAR(16)"}, Name: "col_x", BaseType: "varchar",
		ColumnType: "varchar(16)", Kind: kind.Text,
	}
	got := &metadata.Column{Name: "col_x", BaseType: "varchar", ColumnType: "varchar(16)", Kind: kind.Text}
	rule := func(f TypeFields) string { return f.BaseType + "(16)" }

	testCases := []struct {
		name    string
		rule    RebuildFunc
		colJSON func(*metadata.Column) ([]byte, error)
		wantMsg string
	}{
		{
			name: "write_error", rule: rule,
			colJSON: func(*metadata.Column) ([]byte, error) { return nil, errz.New("writer failed") },
			wantMsg: "writer failed",
		},
		{
			name: "decode_error", rule: rule,
			colJSON: func(*metadata.Column) ([]byte, error) { return []byte("{"), nil },
			wantMsg: "decode inspect JSON",
		},
		{
			// Valid JSON, but a field of the wrong type: the error is in
			// the decode after the keys are filtered.
			name: "field_decode_error", rule: rule,
			colJSON: func(*metadata.Column) ([]byte, error) {
				return []byte(`{"base_type":"varchar","type_params":{"length":"16"}}`), nil
			},
			wantMsg: "decode inspect JSON fields",
		},
		{
			// An object where a scalar belongs isn't filtered as one.
			name: "object_for_scalar", rule: rule,
			colJSON: func(*metadata.Column) ([]byte, error) {
				return []byte(`{"base_type":"varchar","nullable":{}}`), nil
			},
			wantMsg: "decode inspect JSON fields",
		},
		{
			// Nor is a scalar where an object belongs.
			name: "scalar_for_object", rule: rule,
			colJSON: func(*metadata.Column) ([]byte, error) {
				return []byte(`{"base_type":"varchar","type_params":"16"}`), nil
			},
			wantMsg: "decode inspect JSON fields",
		},
		{
			name: "trailing_data", rule: rule,
			colJSON: func(*metadata.Column) ([]byte, error) {
				return []byte(`{"base_type":"varchar"} {}`), nil
			},
			wantMsg: "decode inspect JSON: data after the column object",
		},
		{
			name: "rule_panics", colJSON: inspectColumnJSON,
			rule:    func(f TypeFields) string { return strconv.FormatInt(*f.TypeParams.Precision, 10) },
			wantMsg: `rebuild from {"base_type":"varchar","nullable":false}: rule panicked:`,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			msgs := diffRebuild("TableMetadata", "v9.1.0", tc.rule, got, want, tc.colJSON)
			require.Len(t, msgs, 1)
			require.Contains(t, msgs[0], "column col_x (VARCHAR(16)) on server v9.1.0")
			require.Contains(t, msgs[0], tc.wantMsg)
		})
	}

	// A panic in the column's rebuild is reported, and the underlying
	// type's rebuild is still checked.
	t.Run("rule_panics_underlying_checked", func(t *testing.T) {
		want := Column{
			Case: &Case{Name: "ssn", Decl: "dbo.ssn"}, Name: "col_ssn", BaseType: "ssn", TypeSchema: "dbo",
			ColumnType: "dbo.ssn", Kind: kind.Text,
			UnderlyingType: &sqlz.TypeInfo{BaseType: "varchar", ColumnType: "varchar(11)"},
		}
		got := &metadata.Column{
			Name: "col_ssn", BaseType: "ssn", TypeSchema: "dbo", ColumnType: "dbo.ssn", Kind: kind.Text,
			UnderlyingType: &sqlz.TypeInfo{BaseType: "varchar", ColumnType: "varchar(11)"},
		}
		rule := func(f TypeFields) string {
			if f.BaseType == "ssn" {
				panic("no schema rule")
			}
			return f.BaseType
		}
		msgs := diffRebuild("TableMetadata", "v9.1.0", rule, got, want, inspectColumnJSON)
		require.Len(t, msgs, 2)
		require.Contains(t, msgs[0], "rule panicked: no schema rule")
		require.Contains(t, msgs[1], `underlying_type column_type rebuilt from {"base_type":"varchar"}: `+
			`want "varchar(11)", got "varchar"`)
	})

	// A panic in the underlying type's rebuild is reported against the
	// column too.
	t.Run("underlying_rule_panics", func(t *testing.T) {
		want := Column{
			Case: &Case{Name: "ssn", Decl: "dbo.ssn"}, Name: "col_ssn", BaseType: "ssn", TypeSchema: "dbo",
			ColumnType: "dbo.ssn", Kind: kind.Text,
			UnderlyingType: &sqlz.TypeInfo{BaseType: "varchar", ColumnType: "varchar"},
		}
		got := &metadata.Column{
			Name: "col_ssn", BaseType: "ssn", TypeSchema: "dbo", ColumnType: "dbo.ssn", Kind: kind.Text,
			UnderlyingType: &sqlz.TypeInfo{BaseType: "varchar", ColumnType: "varchar"},
		}
		rule := func(f TypeFields) string {
			if f.BaseType == "varchar" {
				panic("no length")
			}
			return f.TypeSchema + "." + f.BaseType
		}
		msgs := diffRebuild("TableMetadata", "v9.1.0", rule, got, want, inspectColumnJSON)
		require.Len(t, msgs, 1)
		require.Contains(t, msgs[0], "column col_ssn (dbo.ssn) on server v9.1.0")
		require.Contains(t, msgs[0], `underlying_type rebuild from {"base_type":"varchar"}: rule panicked: no length`)
	})
}

// editColumnJSON returns a colJSON for diffRebuild that prints the column
// through the real writer, then lets edit change the decoded object.
func editColumnJSON(edit func(m map[string]any)) func(*metadata.Column) ([]byte, error) {
	return func(col *metadata.Column) ([]byte, error) {
		b, err := inspectColumnJSON(col)
		if err != nil {
			return nil, err
		}
		var m map[string]any
		if err = json.Unmarshal(b, &m); err != nil {
			return nil, err
		}
		edit(m)
		return json.Marshal(m)
	}
}
