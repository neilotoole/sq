package typetest

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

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

	// editJSON returns a colJSON that prints the column through the real
	// writer, then lets edit change the decoded object.
	editJSON := func(edit func(m map[string]any)) func(*metadata.Column) ([]byte, error) {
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

	require.Empty(t, diffRebuild("TableMetadata", "v9.1.0", rebuild, got, want, inspectColumnJSON))

	// The output dropped the underlying_type the metadata has.
	msgs := diffRebuild("TableMetadata", "v9.1.0", rebuild, got, want,
		editJSON(func(m map[string]any) { delete(m, "underlying_type") }))
	require.Len(t, msgs, 1)
	require.Contains(t, msgs[0], "underlying_type: want ")
	require.Contains(t, msgs[0], "but the inspect JSON has none")

	// The output's underlying type_params differ from the metadata's: the
	// rebuild uses the output's.
	msgs = diffRebuild("TableMetadata", "v9.1.0", rebuild, got, want,
		editJSON(func(m map[string]any) {
			m["underlying_type"].(map[string]any)["type_params"] = map[string]any{"length": 12}
		}))
	require.Len(t, msgs, 1)
	require.Contains(t, msgs[0], `underlying_type column_type rebuilt from {"type_params":{"length":12},`+
		`"base_type":"varchar"}: want "varchar(11)", got "varchar(12)"`)
}
