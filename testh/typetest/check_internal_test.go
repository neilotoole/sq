package typetest

import (
	"encoding/json"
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
// under its exact key: json.Unmarshal would also accept a key in another
// case, which a client reading the output by key can't.
func Test_diffRebuild_exactKeys(t *testing.T) {
	n := int64(11)
	underlying := &sqlz.TypeInfo{BaseType: "varchar", ColumnType: "varchar(11)", TypeParams: &sqlz.TypeParams{Length: &n}}
	want := Column{
		Case: &Case{Name: "ssn", Decl: "dbo.ssn"}, Name: "col_ssn", BaseType: "ssn", TypeSchema: "dbo",
		ColumnType: "dbo.ssn", UnderlyingType: underlying, Kind: kind.Text,
	}
	got := &metadata.Column{
		Name: "col_ssn", BaseType: "ssn", TypeSchema: "dbo", ColumnType: "dbo.ssn", Kind: kind.Text,
		TypeParams: &sqlz.TypeParams{Length: &n}, UnderlyingType: underlying.Clone(),
	}
	rule := func(f TypeFields) string {
		if f.TypeSchema != "" {
			return f.TypeSchema + "." + f.BaseType
		}
		return f.BaseType + "(" + strconv.FormatInt(*f.TypeParams.Length, 10) + ")"
	}
	require.Empty(t, diffRebuild("TableMetadata", "v9.1.0", rule, got, want, inspectColumnJSON))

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
			`inspect JSON: no base_type key, but decoding read "ssn" for it`,
		},
		{
			"type_schema", func(m map[string]any) { rename(m, "type_schema", "Type_Schema") },
			`inspect JSON: no type_schema key, but decoding read "dbo" for it`,
		},
		{
			"nullable", func(m map[string]any) { rename(m, "nullable", "NULLABLE") },
			`inspect JSON: no nullable key, but decoding read false for it`,
		},
		{
			"type_params", func(m map[string]any) { rename(m, "type_params", "Type_Params") },
			`inspect JSON: no type_params key, but decoding read {"length":11} for it`,
		},
		{
			"type_params_length",
			func(m map[string]any) { rename(m["type_params"].(map[string]any), "length", "LENGTH") },
			`inspect JSON: no type_params.length key, but decoding read 11 for it`,
		},
		{
			"underlying_type", func(m map[string]any) { rename(m, "underlying_type", "Underlying_Type") },
			`inspect JSON: no underlying_type key, but decoding read`,
		},
		{
			"underlying_base_type",
			func(m map[string]any) { rename(m["underlying_type"].(map[string]any), "base_type", "Base_Type") },
			`inspect JSON: no underlying_type.base_type key, but decoding read "varchar" for it`,
		},
		{
			"underlying_type_params_length",
			func(m map[string]any) {
				u := m["underlying_type"].(map[string]any)
				rename(u["type_params"].(map[string]any), "length", "Length")
			},
			`inspect JSON: no underlying_type.type_params.length key, but decoding read 11 for it`,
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

	// The exact key holds a value other than the one decoded: json.Unmarshal
	// read a later duplicate of the key in another case.
	t.Run("value_differs", func(t *testing.T) {
		err := checkSubset("", map[string]any{"type_params": map[string]any{"length": json.Number("12")}},
			map[string]any{"type_params": map[string]any{"length": json.Number("11")}})
		require.EqualError(t, err, "inspect JSON: type_params.length key: has 11, but decoding read 12")
	})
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
