package sqlw_test

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	goccy "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"
	yamlv3 "gopkg.in/yaml.v3"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/sqlw"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/ioz"
)

func newMonochromePrinting() *output.Printing {
	pr := output.NewPrinting()
	pr.EnableColor(false)
	return pr
}

// newColorPrinting returns a *output.Printing with color enabled.
func newColorPrinting() *output.Printing {
	pr := output.NewPrinting()
	pr.EnableColor(true)
	return pr
}

func TestTextWriter_Color(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	w := sqlw.NewTextWriter(buf, newColorPrinting())

	const sql = `SELECT * FROM "actor" WHERE "first_name" = 'TOM'`

	err := w.Render(output.SQLPayload{SQL: sql})
	require.NoError(t, err)

	got := buf.String()
	// Color output should contain ANSI escapes.
	require.Contains(t, got, "\x1b[", "expected ANSI escape codes in colored output")
	// Stripping ANSI should yield the original SQL + newline.
	require.Equal(t, sql+"\n", stripANSI(got))
}

// stripANSI removes ANSI color escape sequences.
var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func stripANSI(s string) string {
	return ansiRE.ReplaceAllString(s, "")
}

func TestTextWriter_NoColor(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	w := sqlw.NewTextWriter(buf, newMonochromePrinting())

	err := w.Render(output.SQLPayload{
		SLQ:     `.actor`,
		SQL:     `SELECT * FROM "actor"`,
		Dialect: "postgres",
		Sources: output.SQLSources{Target: "@sakila_pg", Inputs: []string{"@sakila_pg"}},
	})
	require.NoError(t, err)
	require.Equal(t, "SELECT * FROM \"actor\"\n", buf.String())
}

// TestTextWriter_Reads checks that the queries that read the input tables are
// comments, so that the output is still valid SQL.
func TestTextWriter_Reads(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	require.NoError(t, sqlw.NewTextWriter(buf, newMonochromePrinting()).Render(output.SQLPayload{
		SQL: "SELECT 1",
		Reads: []output.SQLRead{
			{Source: "@cass", SQL: "SELECT a\nFROM t"},
			{Source: "@cass", SQL: "SELECT b FROM u"},
		},
	}))
	require.Equal(t, "-- @cass: SELECT a\n-- FROM t\n-- @cass: SELECT b FROM u\nSELECT 1\n", buf.String())
}

// TestTextWriter_Dialect checks that the SQL is labeled with its dialect only if
// the scratch database executes it, rather than one of the input sources.
func TestTextWriter_Dialect(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		sources output.SQLSources
		reads   []output.SQLRead
		want    string
	}{
		{
			name:    "single_source",
			sources: output.SQLSources{Target: "@pg", Inputs: []string{"@pg"}},
			want:    "SELECT 1\n",
		},
		{
			name:    "cross_source",
			sources: output.SQLSources{Target: "@join_a", Inputs: []string{"@pg", "@my"}},
			want:    "-- sqlite3:\nSELECT 1\n",
		},
		{
			name:    "reads",
			sources: output.SQLSources{Target: "@join_a", Inputs: []string{"@cass"}},
			reads:   []output.SQLRead{{Source: "@cass", SQL: "SELECT a FROM t"}},
			want:    "-- @cass: SELECT a FROM t\n-- sqlite3:\nSELECT 1\n",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			p := output.SQLPayload{SQL: "SELECT 1", Dialect: "sqlite3", Sources: tc.sources, Reads: tc.reads}
			buf := &bytes.Buffer{}
			require.NoError(t, sqlw.NewTextWriter(buf, newMonochromePrinting()).Render(p))
			require.Equal(t, tc.want, buf.String())

			buf.Reset()
			require.NoError(t, sqlw.NewTextWriter(buf, newColorPrinting()).Render(p))
			require.Equal(t, tc.want, stripANSI(buf.String()))
		})
	}
}

// TestTextWriter_Color_StringQuoteSlot verifies the quote-vs-content
// slot routing for chroma's LiteralString family: the content of a string
// literal is styled with pr.String, the content of a double-quoted
// identifier with pr.Name (unstyled in the default theme), and the quote
// characters themselves (single, double, or backtick) with pr.PuncQuote,
// so the user can distinguish a string literal like 'TOM' from a
// double-quoted identifier like "actor".
func TestTextWriter_Color_StringQuoteSlot(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	pr := newColorPrinting().Scoped(theme.ScopeSQL)
	w := sqlw.NewTextWriter(buf, pr)

	const sql = `SELECT "first_name" FROM "actor" WHERE "first_name" = 'TOM'`
	require.NoError(t, w.Render(output.SQLPayload{SQL: sql}))

	got := buf.String()
	require.Equal(t, sql+"\n", stripANSI(got), "round-trip text must match")

	quote := func(q string) string { return pr.PuncQuote.Sprint(q) }

	// Identifier content uses pr.Name; string literal content pr.String.
	require.Contains(t, got, quote(`"`)+pr.Name.Sprint("actor")+quote(`"`),
		"identifier content should be wrapped in pr.Name")
	require.Contains(t, got, quote(`"`)+pr.Name.Sprint("first_name")+quote(`"`),
		"identifier content should be wrapped in pr.Name")
	require.Contains(t, got, quote(`'`)+pr.String.Sprint("TOM")+quote(`'`),
		"string literal content should be wrapped in pr.String")

	// Quote characters use pr.PuncQuote, which is styled in the default theme.
	require.True(t, pr.PuncQuote.HasEffect())
}

// TestTextWriter_Color_TrueFalseNull verifies that TRUE/FALSE/NULL
// receive their dedicated color slots (Bool/Null) rather than the
// generic Keyword color, matching how the rest of sq colors those
// values.
func TestTextWriter_Color_TrueFalseNull(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	pr := newColorPrinting()
	w := sqlw.NewTextWriter(buf, pr)

	const sql = `SELECT TRUE, FALSE, NULL FROM "t"`
	require.NoError(t, w.Render(output.SQLPayload{SQL: sql}))

	got := buf.String()
	// Each value should appear wrapped in its slot's escape sequence.
	for _, val := range []string{"TRUE", "FALSE"} {
		require.Contains(t, got, pr.Bool.Sprint(val),
			"expected %q rendered with pr.Bool", val)
	}
	require.Contains(t, got, pr.Null.Sprint("NULL"),
		"expected NULL rendered with pr.Null")
	// SELECT keyword should NOT use the Bool color.
	require.NotContains(t, got, pr.Bool.Sprint("SELECT"))
}

func samplePayload() output.SQLPayload {
	return output.SQLPayload{
		SLQ:     `.actor | .first_name == "TOM"`,
		SQL:     `SELECT * FROM "actor" WHERE "first_name" = 'TOM'`,
		Dialect: "postgres",
		Sources: output.SQLSources{
			Target: "@sakila_pg",
			Inputs: []string{"@sakila_pg"},
		},
		Args: map[string]any{"name": "TOM"},
	}
}

func TestJSONWriter_Pretty(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	w := sqlw.NewJSONWriter(buf, newMonochromePrinting())
	require.NoError(t, w.Render(samplePayload()))

	// Pretty output spans multiple lines.
	require.Greater(t, strings.Count(buf.String(), "\n"), 3)

	var got output.SQLPayload
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	require.Equal(t, samplePayload(), got)
}

func TestJSONLWriter_SingleLine(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	w := sqlw.NewJSONLWriter(buf, newMonochromePrinting())
	require.NoError(t, w.Render(samplePayload()))

	out := buf.String()
	// JSONL has exactly one trailing newline and no internal newlines.
	require.Equal(t, 1, strings.Count(out, "\n"))
	require.True(t, strings.HasSuffix(out, "\n"))

	var got output.SQLPayload
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(out)), &got))
	require.Equal(t, samplePayload(), got)
}

func TestJSONWriter_OmitsEmptyArgs(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	w := sqlw.NewJSONWriter(buf, newMonochromePrinting())

	p := samplePayload()
	p.Args = nil
	require.NoError(t, w.Render(p))

	require.NotContains(t, buf.String(), "args")
}

func TestYAMLWriter_RoundTrip(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	w := sqlw.NewYAMLWriter(buf, newMonochromePrinting())
	require.NoError(t, w.Render(samplePayload()))

	require.True(t, strings.HasSuffix(buf.String(), "\n"))

	var got output.SQLPayload
	require.NoError(t, goccy.Unmarshal(buf.Bytes(), &got))
	require.Equal(t, samplePayload(), got)
}

// TestWriters_ArgTypes checks that each arg keeps its type, and a number all
// of its digits.
func TestWriters_ArgTypes(t *testing.T) {
	t.Parallel()

	payload := samplePayload()
	payload.Args = map[string]any{
		"b": true,
		"d": json.Number("12345678901234567890.10"),
		"e": json.Number("1e3"),
		"f": json.Number("-2.5E-7"),
		"i": json.Number("38"),
		"j": json.Number("123456789012345678901"),
		"s": "38",
		"t": "1e3",
		"z": nil,
	}

	var buf bytes.Buffer
	require.NoError(t, sqlw.NewJSONLWriter(&buf, newMonochromePrinting()).Render(payload))
	require.Contains(t, strings.ReplaceAll(buf.String(), " ", ""),
		`"args":{"b":true,"d":12345678901234567890.10,"e":1e3,"f":-2.5E-7,`+
			`"i":38,"j":123456789012345678901,"s":"38","t":"1e3","z":null}`)

	for _, pr := range []*output.Printing{newMonochromePrinting(), newColorPrinting()} {
		buf.Reset()
		require.NoError(t, sqlw.NewYAMLWriter(&buf, pr).Render(payload))
		require.Contains(t, stripANSI(buf.String()),
			"args:\n  b: true\n  d: 12345678901234567890.10\n  e: 1e3\n  f: -2.5E-7\n"+
				"  i: 38\n  j: 123456789012345678901\n  s: \"38\"\n  t: \"1e3\"\n  z: null\n")
	}
	require.Equal(t, json.Number("38"), payload.Args["i"], "Render must not change its input")
}

func TestYAMLWriter_InvalidUTF8(t *testing.T) {
	t.Parallel()

	for _, mode := range []struct {
		name  string
		color bool
	}{{"monochrome", false}, {"color", true}} {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()

			pr := output.NewPrinting()
			pr.EnableColor(mode.color)
			var buf bytes.Buffer
			payload := samplePayload()
			// On Unix, command-line arguments can contain malformed UTF-8.
			payload.Args = map[string]any{
				"plain":     "a\xff\xfez",
				"quoted":    "a\xffz # note",
				"extra\xff": "one",
			}
			payload.SLQ = ".actor | .first_name == \"a\xffz # note\""
			payload.SQL = "SELECT * FROM actor WHERE first_name = 'a\xffz # note'"
			require.NoError(t, sqlw.NewYAMLWriter(&buf, pr).Render(payload))
			plain := stripANSI(buf.String())
			require.True(t, utf8.ValidString(plain), "YAML: %q", plain)
			var got output.SQLPayload
			require.NoError(t, goccy.Unmarshal([]byte(plain), &got))
			require.Equal(t, map[string]any{
				"plain":       "a\uFFFD\uFFFDz",
				"quoted":      "a\uFFFDz # note",
				"extra\uFFFD": "one",
			}, got.Args)
			require.Equal(t, ".actor | .first_name == \"a\uFFFDz # note\"", got.SLQ)
			require.Equal(t, "SELECT * FROM actor WHERE first_name = 'a\uFFFDz # note'", got.SQL)
			require.Equal(t, "a\xffz # note", payload.Args["quoted"])
		})
	}
}

func TestYAMLWriter_DuplicateNormalizedArgNames(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	p := samplePayload()
	p.Args = map[string]any{"a\xff #": "one", "a\uFFFD #": "two"}
	err := sqlw.NewYAMLWriter(&buf, newMonochromePrinting()).Render(p)
	require.ErrorContains(t, err, "duplicate SQL argument name after UTF-8 normalization")
	require.Empty(t, buf.String())
}

func TestYAMLWriter_ArgumentScalarFidelity(t *testing.T) {
	payload := samplePayload()
	payload.Args = map[string]any{"a\x01f": "hello\nworld\x00!\n", "plain": "a\x1af"}
	var monochrome bytes.Buffer
	require.NoError(t, sqlw.NewYAMLWriter(&monochrome, newMonochromePrinting()).Render(payload))
	var colored bytes.Buffer
	require.NoError(t, sqlw.NewYAMLWriter(&colored, newColorPrinting()).Render(payload))
	require.Equal(t, monochrome.String(), stripANSI(colored.String()))
	for _, data := range [][]byte{monochrome.Bytes(), []byte(stripANSI(colored.String()))} {
		for _, decode := range []func([]byte, any) error{ioz.UnmarshallYAML, yamlv3.Unmarshal} {
			var got output.SQLPayload
			require.NoError(t, decode(data, &got), "YAML: %q", data)
			require.Equal(t, payload, got)
		}
	}
}

func TestYAMLWriter_ArgumentKeyLength(t *testing.T) {
	for _, tc := range []struct {
		name     string
		key      string
		explicit bool
	}{
		{"below_limit", strings.Repeat("a", 1018) + "\tb", false},
		{"at_limit", strings.Repeat("é", 1019) + "\tb", false},
		{"above_limit", strings.Repeat("a", 1020) + "\tb", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := samplePayload()
			payload.Args[tc.key] = "first line\nsecond line\n"
			var monochrome bytes.Buffer
			require.NoError(t, sqlw.NewYAMLWriter(&monochrome, newMonochromePrinting()).Render(payload))
			var colored bytes.Buffer
			require.NoError(t, sqlw.NewYAMLWriter(&colored, newColorPrinting()).Render(payload))
			stripped := stripANSI(colored.String())
			require.Equal(t, monochrome.String(), stripped)
			require.Contains(t, colored.String(), "\x1b[")

			for _, data := range [][]byte{monochrome.Bytes(), []byte(stripped)} {
				for _, decode := range []func([]byte, any) error{ioz.UnmarshallYAML, yamlv3.Unmarshal} {
					var got output.SQLPayload
					require.NoError(t, decode(data, &got))
					require.Equal(t, payload, got)
				}
			}
			require.Equal(t, tc.explicit, strings.Contains(monochrome.String(), "\n  ? "))
		})
	}
}

func TestJSONWriter_Color(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	w := sqlw.NewJSONWriter(buf, newColorPrinting())
	require.NoError(t, w.Render(samplePayload()))

	got := buf.String()
	require.Contains(t, got, "\x1b[", "expected ANSI escape codes in colored JSON output")
	// Stripping ANSI should leave valid JSON that round-trips.
	var p output.SQLPayload
	require.NoError(t, json.Unmarshal([]byte(stripANSI(got)), &p))
	require.Equal(t, samplePayload(), p)
}

func TestJSONLWriter_Color(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	w := sqlw.NewJSONLWriter(buf, newColorPrinting())
	require.NoError(t, w.Render(samplePayload()))

	got := buf.String()
	require.Contains(t, got, "\x1b[", "expected ANSI escape codes in colored JSONL output")
	// JSONL stays single-line (one trailing newline, no internal newlines)
	// even after colorizing.
	stripped := stripANSI(got)
	require.Equal(t, 1, strings.Count(stripped, "\n"))
	require.True(t, strings.HasSuffix(stripped, "\n"))

	var p output.SQLPayload
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(stripped)), &p))
	require.Equal(t, samplePayload(), p)
}

func TestYAMLWriter_Color(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	w := sqlw.NewYAMLWriter(buf, newColorPrinting())
	require.NoError(t, w.Render(samplePayload()))

	got := buf.String()
	require.Contains(t, got, "\x1b[", "expected ANSI escape codes in colored YAML output")
	var p output.SQLPayload
	require.NoError(t, goccy.Unmarshal([]byte(stripANSI(got)), &p))
	require.Equal(t, samplePayload(), p)
}

func TestYAMLWriter_OmitsEmptyArgs(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	w := sqlw.NewYAMLWriter(buf, newMonochromePrinting())

	p := samplePayload()
	p.Args = nil
	require.NoError(t, w.Render(p))

	require.NotContains(t, buf.String(), "args")
}
