package ast_test

import (
	"errors"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/testh/tu"
)

// TestParseCatalogSchema_ErrorMessages verifies that error messages from
// ParseCatalogSchema are informative and include context about what went wrong.
// The errors describe the value the user gave, so they must not be a
// *ast.ParseError, which would be rendered against the internal SLQ string
// that ParseCatalogSchema builds from that value.
func TestParseCatalogSchema_ErrorMessages(t *testing.T) {
	testCases := []struct {
		in          string
		wantContain string // Error message should contain this substring
	}{
		{in: "", wantContain: "empty"},
		{in: ".", wantContain: `"."`},       // Should mention the input
		{in: ".dbo", wantContain: `".dbo"`}, // Should mention the input
		{
			in:          "catalog.schema.table", // Too many components
			wantContain: `invalid catalog.schema "catalog.schema.table": unexpected '.table'`,
		},
		{
			in:          "catalog .schema",
			wantContain: `invalid catalog.schema "catalog .schema": unexpected whitespace before '.schema'`,
		},
		{
			in:          "catalog. schema",
			wantContain: `invalid catalog.schema "catalog. schema": unexpected '.'`,
		},
		{
			in:          "catalog .", // The default schema, but with whitespace.
			wantContain: `invalid catalog.schema "catalog .": unexpected whitespace before the trailing '.'`,
		},
		{
			// The value starts with a character that can't start a name. The
			// error names that character, not the "." that ParseCatalogSchema
			// prepends internally.
			in:          "-x",
			wantContain: `invalid catalog.schema "-x": unexpected '-'`,
		},
		{
			// A --src.schema value can't contain a comment, so "#" is an
			// error, with or without whitespace before it.
			in:          "sales#2024",
			wantContain: `invalid catalog.schema "sales#2024": unexpected '#'`,
		},
		{
			in:          "sales #2024",
			wantContain: `invalid catalog.schema "sales #2024": unexpected '#'`,
		},
		{
			in:          "sakila.sales#2024",
			wantContain: `invalid catalog.schema "sakila.sales#2024": unexpected '#'`,
		},
		{
			in:          "sakila#x.public",
			wantContain: `invalid catalog.schema "sakila#x.public": unexpected '#'`,
		},
		{
			// A comment followed by a newline and more of the value.
			in:          "sakila #x\n.public",
			wantContain: `invalid catalog.schema "sakila #x\n.public": unexpected '#'`,
		},
		{
			// A ';' or an alias would otherwise be silently dropped.
			in:          "sales;",
			wantContain: `invalid catalog.schema "sales;": unexpected ';'`,
		},
		{in: "sales;;", wantContain: `invalid catalog.schema "sales;;": unexpected ';'`},
		{in: "sakila.sales;", wantContain: `invalid catalog.schema "sakila.sales;": unexpected ';'`},
		{in: "sales:x", wantContain: `invalid catalog.schema "sales:x": unexpected ':x'`},
		{in: "sales :x", wantContain: `invalid catalog.schema "sales :x": unexpected ':x'`},
		{in: "sakila.sales:x", wantContain: `invalid catalog.schema "sakila.sales:x": unexpected ':x'`},
		{in: `"sales":"x y"`, wantContain: `invalid catalog.schema "\"sales\":\"x y\"": unexpected ':"x y"'`},
		{in: "sales:count", wantContain: `invalid catalog.schema "sales:count": unexpected ':count'`},
		{in: "sales, .x", wantContain: `invalid catalog.schema "sales, .x": unexpected ','`},
		{in: "sales,.x", wantContain: `invalid catalog.schema "sales,.x": unexpected ','`},
		{in: "sakila.public, .x", wantContain: `invalid catalog.schema "sakila.public, .x": unexpected ','`},
		{in: "sales, count", wantContain: `invalid catalog.schema "sales, count": unexpected ','`},
		{in: "sales, where(0)", wantContain: `invalid catalog.schema "sales, where(0)": unexpected ','`},
		{in: "a,.", wantContain: `invalid catalog.schema "a,.": unexpected ','`},
		{in: `""`, wantContain: `invalid catalog.schema "\"\"": empty name`},
		{in: `sakila.""`, wantContain: `invalid catalog.schema "sakila.\"\"": empty name`},
		{in: `"".public`, wantContain: `invalid catalog.schema "\"\".public": empty name`},
		{in: `"".`, wantContain: `invalid catalog.schema "\"\".": empty name`},
		{
			in:          "日",
			wantContain: `invalid catalog.schema "日": unexpected '日'`,
		},
		{
			// A combining mark has no character before it in the value.
			in:          "\u0301日",
			wantContain: "invalid catalog.schema \"\u0301日\": unexpected '\u0301日'",
		},
		{
			// So do a zero-width joiner, a variation selector and a skin-tone
			// modifier, which also join the character before them. The
			// quoted value escapes the joiner, since it isn't printable.
			in:          "\u200d日",
			wantContain: "invalid catalog.schema \"\\u200d日\": unexpected '\u200d日'",
		},
		{
			in:          "\ufe0f日",
			wantContain: "invalid catalog.schema \"\ufe0f日\": unexpected '\ufe0f日'",
		},
		{
			in:          "\U0001F3FB日",
			wantContain: "invalid catalog.schema \"\U0001F3FB日\": unexpected '\U0001F3FB日'",
		},
		{
			in:          "日本",
			wantContain: `invalid catalog.schema "日本": unexpected '日本'`,
		},
		{
			in:          "sales.日本",
			wantContain: `invalid catalog.schema "sales.日本": unexpected '日本'`,
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			_, _, err := ast.ParseCatalogSchema(tc.in)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantContain,
				"error message should contain %q, got: %s", tc.wantContain, err.Error())
			require.NotContains(t, err.Error(), "DEFAULT_SCHEMA_HACK")

			var pe *ast.ParseError
			require.False(t, errors.As(err, &pe), "should not be a *ast.ParseError: %v", err)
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
	{in: `"sales#2024"`, wantCatalog: "", wantSchema: "sales#2024"}, // "#" inside quotes isn't a comment
	{in: `"sales;x"`, wantCatalog: "", wantSchema: "sales;x"},
	{in: `"sales:x"`, wantCatalog: "", wantSchema: "sales:x"},
	{in: `"sales,x"`, wantCatalog: "", wantSchema: "sales,x"},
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
