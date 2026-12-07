package ast_test

import (
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/testh/tu"
)

// TestParseCatalogSchema_ErrorMessages verifies that error messages from
// ParseCatalogSchema are informative and include context about what went wrong.
func TestParseCatalogSchema_ErrorMessages(t *testing.T) {
	testCases := []struct {
		in          string
		wantContain string // Error message should contain this substring
	}{
		{in: "", wantContain: "empty"},
		{in: ".", wantContain: `"."`},                                        // Should mention the input
		{in: ".dbo", wantContain: `".dbo"`},                                  // Should mention the input
		{in: "catalog.schema.table", wantContain: "no valid selector found"}, // Too many components
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			_, _, err := ast.ParseCatalogSchema(tc.in)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantContain,
				"error message should contain %q, got: %s", tc.wantContain, err.Error())
		})
	}
}

// parseCatalogSchemaTests seeds both TestParseCatalogSchema and
// FuzzParseCatalogSchema.
var parseCatalogSchemaTests = []struct {
	in                      string
	wantCatalog, wantSchema string
	wantErr                 bool
}{
	{in: "", wantErr: true},
	{in: ".", wantErr: true},
	{in: "dbo", wantCatalog: "", wantSchema: "dbo"},
	{in: "sakila.", wantCatalog: "sakila", wantSchema: ""},
	{in: ".dbo", wantErr: true},
	{in: "sakila.dbo", wantCatalog: "sakila", wantSchema: "dbo"},
	{in: `"my catalog"."my schema"`, wantCatalog: "my catalog", wantSchema: "my schema"},
	{in: `"my catalog""."my schema"`, wantErr: true},
	{in: `"my catalog"."my schema"."my table"`, wantErr: true},
	{in: `catalog.schema.table`, wantErr: true},
	// Found by FuzzParseCatalogSchema: once the trailing '.' appends the
	// default-schema placeholder, the parser finds no other selector.
	{in: "0 0,.", wantErr: true},
	// Test numeric schema names (issue #470)
	{in: "123", wantCatalog: "", wantSchema: "123"},
	{in: "456.789", wantCatalog: "456", wantSchema: "789"},
	{in: "sakila.123", wantCatalog: "sakila", wantSchema: "123"},
	{in: "123.dbo", wantCatalog: "123", wantSchema: "dbo"},
	{in: "123abc", wantCatalog: "", wantSchema: "123abc"},
	{in: "123abc.def", wantCatalog: "123abc", wantSchema: "def"},
	{in: "456.123abc", wantCatalog: "456", wantSchema: "123abc"},
	{in: "123abc.456def", wantCatalog: "123abc", wantSchema: "456def"},
	// Edge cases for numeric identifiers (issue #470)
	{in: "0", wantCatalog: "", wantSchema: "0"},             // zero as schema
	{in: "0.0", wantCatalog: "0", wantSchema: "0"},          // zero as both
	{in: "0.123", wantCatalog: "0", wantSchema: "123"},      // zero as catalog
	{in: "123e10", wantCatalog: "", wantSchema: "123e10"},   // resembles scientific notation, but matches IDNUM
	{in: "1e", wantCatalog: "", wantSchema: "1e"},           // single digit + letter
	{in: "123_", wantCatalog: "", wantSchema: "123_"},       // trailing underscore
	{in: "_123", wantCatalog: "", wantSchema: "_123"},       // leading underscore (ID, not IDNUM)
	{in: "007bond", wantCatalog: "", wantSchema: "007bond"}, // leading zeros with letters
	// Test pure numeric with leading zeros (issue #470)
	{in: "007", wantCatalog: "", wantSchema: "007"},              // leading zeros only
	{in: "00123", wantCatalog: "", wantSchema: "00123"},          // multiple leading zeros
	{in: "007.008", wantCatalog: "007", wantSchema: "008"},       // leading zeros in both
	{in: "00.00", wantCatalog: "00", wantSchema: "00"},           // double zeros
	{in: "sakila.007", wantCatalog: "sakila", wantSchema: "007"}, // leading zeros as schema
	{in: "007.dbo", wantCatalog: "007", wantSchema: "dbo"},       // leading zeros as catalog
}

// TestParseCatalogSchema tests the ParseCatalogSchema function which parses
// strings of the form "catalog.schema" or just "schema". It validates parsing
// of standard identifiers, quoted identifiers, and numeric/numeric-prefixed
// identifiers (issue #470).
// See: https://github.com/neilotoole/sq/issues/470
func TestParseCatalogSchema(t *testing.T) {
	for i, tc := range parseCatalogSchemaTests {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			gotCatalog, gotSchema, gotErr := ast.ParseCatalogSchema(tc.in)
			if tc.wantErr {
				require.Error(t, gotErr)
				return
			}

			require.NoError(t, gotErr)
			require.Equal(t, tc.wantCatalog, gotCatalog)
			require.Equal(t, tc.wantSchema, gotSchema)
		})
	}
}

// FuzzParseCatalogSchema checks that ParseCatalogSchema never panics,
// never returns an empty schema without a catalog, and that a parsed
// value round-trips: quoting the catalog and schema it returns, as SLQ
// string literals, gives input that parses back to the same values.
func FuzzParseCatalogSchema(f *testing.F) {
	for _, tc := range parseCatalogSchemaTests {
		f.Add(tc.in)
	}
	f.Add(`"a\"b"."c\\d"`)
	f.Add(`"sakila".`)

	f.Fuzz(func(t *testing.T, s string) {
		catalog, schema, err := ast.ParseCatalogSchema(s)
		if err != nil {
			return
		}
		require.False(t, catalog == "" && schema == "", "input %q", s)

		// The SLQ lexer reads runes, so invalid UTF-8 can't survive the
		// trip through a quoted name.
		if !utf8.ValidString(catalog) || !utf8.ValidString(schema) {
			return
		}

		var quoted string
		switch {
		case catalog == "":
			quoted = stringz.EncodeStringLiteral(schema)
		case schema == "":
			quoted = stringz.EncodeStringLiteral(catalog) + "."
		default:
			quoted = stringz.EncodeStringLiteral(catalog) + "." + stringz.EncodeStringLiteral(schema)
		}

		catalog2, schema2, err := ast.ParseCatalogSchema(quoted)
		require.NoError(t, err, "input %q, quoted %q", s, quoted)
		require.Equal(t, catalog, catalog2, "input %q, quoted %q", s, quoted)
		require.Equal(t, schema, schema2, "input %q, quoted %q", s, quoted)
	})
}
