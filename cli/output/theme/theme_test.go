package theme

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"

	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/testh/tu"
	"github.com/neilotoole/sq/themes"
)

func ansi(n uint8) colorz.Color { return colorz.Color{Kind: colorz.ColorANSI, N: n} }

func TestParseKey(t *testing.T) {
	t.Parallel()

	valid := map[string]ElementKey{
		"header":               {Element: Header},
		"null":                 {Element: Null},
		"punc.colon":           {Element: Punc, Variant: VariantColon},
		"json.punc.colon":      {Scope: ScopeJSON, Element: Punc, Variant: VariantColon},
		"number.decimal":       {Element: Number, Variant: VariantDecimal},
		"json.number.int":      {Scope: ScopeJSON, Element: Number, Variant: VariantInt},
		"syntax.keyword":       {Scope: ScopeSyntax, Element: Keyword},
		"sql.punc.operator":    {Scope: ScopeSQL, Element: Punc, Variant: VariantOperator},
		"mermaid.type":         {Scope: ScopeMermaid, Element: Type},
		"yaml.anchor":          {Scope: ScopeYAML, Element: Anchor},
		"xml.attr":             {Scope: ScopeXML, Element: Attr},
		"xml.punc.declaration": {Scope: ScopeXML, Element: Punc, Variant: VariantDeclaration},
		"diff.hunk-comment":    {Group: GroupDiff, Element: "hunk-comment"},
		"progress.error":       {Group: GroupProgress, Element: "error"},
		"stack.error-type":     {Group: GroupStack, Element: "error-type"},
		"error-hilite":         {Element: ErrorHilite},
	}
	for s, want := range valid {
		got, err := ParseKey(s)
		require.NoError(t, err, s)
		require.Equal(t, want, got, s)
		require.Equal(t, s, got.String())
	}

	invalid := []string{
		"", ".", "header.", ".header", "nope", "json", "keyword", "comment", "anchor",
		"json.keyword", "yaml.attr", "punc.declaration", "json.punc.declaration",
		"sql.number.int", "syntax.string.uuid", "header.colon", "punc.colon.extra",
		"diff", "diff.nope", "diff.header.x", "json.diff.header", "syntax.sql.punc",
		"Header", "error.hilite", "data.string",
	}
	for _, s := range invalid {
		_, err := ParseKey(s)
		require.Error(t, err, s)
	}
}

func TestAllKeys(t *testing.T) {
	t.Parallel()

	keys := AllKeys()
	seen := map[string]bool{}
	for _, k := range keys {
		s := k.String()
		require.False(t, seen[s], "duplicate key %s", s)
		seen[s] = true

		got, err := ParseKey(s)
		require.NoError(t, err, s)
		require.Equal(t, k, got)
	}
	require.True(t, seen["json.punc.colon"])
	require.True(t, seen["mermaid.keyword"])
	require.True(t, seen["progress.bar"])
}

// TestAllKeys_yamlRoundTrip checks that every registry key survives an
// unquoted YAML round trip, so an element named like a YAML special word
// (on, yes, ~, ...) is caught (decision 60).
func TestAllKeys_yamlRoundTrip(t *testing.T) {
	t.Parallel()

	var sb strings.Builder
	sb.WriteString("styles:\n")
	for _, k := range AllKeys() {
		sb.WriteString("  " + k.String() + ": { fg: red }\n")
	}
	f := ParseFile("roundtrip", []byte(sb.String()))
	require.Empty(t, f.Problems)
	require.Len(t, f.decls[SectionStyles], len(AllKeys()))
}

func TestFallbacks_noCycles(t *testing.T) {
	t.Parallel()

	for _, k := range AllKeys() {
		seen := map[ElementKey]bool{}
		cur := normalize(k)
		for {
			require.False(t, seen[cur], "fallback cycle at %s, from %s", cur, k)
			seen[cur] = true
			fb, ok := fallbackOf(cur)
			if !ok {
				break
			}
			_, err := ParseKey(fb.String())
			require.NoError(t, err, "fallback of %s is invalid: %s", cur, fb)
			cur = fb
		}
	}
}

func TestCandidates(t *testing.T) {
	t.Parallel()

	keyStrings := func(ks []ElementKey) []string {
		var ss []string
		for _, k := range ks {
			ss = append(ss, k.String())
		}
		return ss
	}

	require.Equal(t, []string{"json.punc.colon", "json.punc", "punc.colon", "punc"},
		keyStrings(candidates(MustParseKey("json.punc.colon"))))
	require.Equal(t, []string{
		"sql.punc.paren", "sql.punc", "syntax.punc.paren", "syntax.punc", "punc.paren", "punc",
	}, keyStrings(candidates(MustParseKey("sql.punc.paren"))))
	require.Equal(t, []string{"sql.keyword", "syntax.keyword"},
		keyStrings(candidates(MustParseKey("sql.keyword"))))
	require.Equal(t, []string{"diff.header"}, keyStrings(candidates(MustParseKey("diff.header"))))
}

func mustTheme(t *testing.T, files ...*File) *Theme {
	t.Helper()
	for _, f := range files {
		require.False(t, f.Broken(), f.Problems)
	}
	return &Theme{chain: append(files, Default().chain[0])}
}

func TestResolve(t *testing.T) {
	t.Parallel()

	resolve := func(th *Theme, key string, bg Background) colorz.Spec {
		spec, _ := th.Resolve(MustParseKey(key), bg)
		return spec
	}

	// More specific key wins, even from top-level styles.
	th := mustTheme(t, ParseFile("a", []byte(`
styles:
  json.punc.colon: { fg: red }
light:
  styles:
    punc: { fg: bright-black }
`)))
	require.Equal(t, colorz.Spec{Fg: ansi(1)}, resolve(th, "json.punc.colon", Light))
	require.Equal(t, colorz.Spec{Fg: ansi(8)}, resolve(th, "json.punc.comma", Light))

	// Same key in styles and the section: the section wins.
	th = mustTheme(t, ParseFile("a", []byte(`
styles:
  bool: { fg: yellow }
light:
  styles:
    bool: { fg: magenta }
`)))
	require.Equal(t, colorz.Spec{Fg: ansi(5)}, resolve(th, "bool", Light))
	require.Equal(t, colorz.Spec{Fg: ansi(3)}, resolve(th, "bool", Dark))

	// Child layer beats parent, regardless of specificity.
	parent := ParseFile("parent", []byte(`styles: { json.string: { fg: cyan } }`))
	child := ParseFile("child", []byte(`styles: { string: { fg: bright-green } }`))
	th = mustTheme(t, child, parent)
	spec, origin := th.Resolve(MustParseKey("json.string"), Dark)
	require.Equal(t, colorz.Spec{Fg: ansi(10)}, spec)
	require.Equal(t, "child", origin.Theme)
	require.Equal(t, "string", origin.Key.String())

	// Scope ranks above variant.
	th = mustTheme(t, ParseFile("a", []byte(`
styles:
  json.punc: { fg: bright-black }
  punc.colon: { fg: red }
`)))
	require.Equal(t, colorz.Spec{Fg: ansi(8)}, resolve(th, "json.punc.colon", Dark))
	require.Equal(t, colorz.Spec{Fg: ansi(1)}, resolve(th, "yaml.punc.colon", Dark))

	// Explicit fallback within a theme comes before the parent.
	th = mustTheme(t, ParseFile("a", []byte(`styles: { muted: { fg: blue } }`)))
	spec, origin = th.Resolve(MustParseKey("table.label"), Dark)
	require.Equal(t, colorz.Spec{Fg: ansi(4)}, spec)
	require.Equal(t, "a", origin.Theme)
	require.Equal(t, "muted", origin.Key.String())

	// Fallbacks keep scope: xml.attr -> xml.key -> key.
	th = mustTheme(t, ParseFile("a", []byte(`styles: { key: { fg: red } }`)))
	require.Equal(t, colorz.Spec{Fg: ansi(1)}, resolve(th, "xml.attr", Dark))
	_, origin = th.Resolve(MustParseKey("mermaid.type"), Dark)
	require.Equal(t, "default", origin.Theme, "mermaid.type falls back via syntax.type in default")
	require.Equal(t, "syntax.type", origin.Key.String())

	// Group elements don't inherit by scope: setting header doesn't restyle
	// diff headers.
	th = mustTheme(t, ParseFile("a", []byte(`styles: { header: { fg: red }, error: { fg: magenta } }`)))
	_, origin = th.Resolve(MustParseKey("diff.header"), Dark)
	require.Equal(t, "default", origin.Theme)
	require.Equal(t, colorz.Spec{Fg: ansi(5)}, resolve(th, "progress.error", Dark))
	_, origin = th.Resolve(MustParseKey("stack.error"), Dark)
	require.Equal(t, "default", origin.Theme)

	// Code follows data through the scope rule.
	th = mustTheme(t, ParseFile("a", []byte(`styles: { string: { fg: magenta } }`)))
	require.Equal(t, colorz.Spec{Fg: ansi(5)}, resolve(th, "sql.string", Dark))

	// {} is explicitly unstyled, overriding the parent.
	th = mustTheme(t, ParseFile("a", []byte(`styles: { header: {} }`)))
	spec, origin = th.Resolve(MustParseKey("header"), Dark)
	require.True(t, spec.IsZero())
	require.True(t, origin.Found)
	require.Equal(t, "a", origin.Theme)

	// Replace, don't merge.
	parent = ParseFile("parent", []byte(`styles: { header: { fg: red, attrs: [bold] } }`))
	child = ParseFile("child", []byte(`styles: { header: { bg: blue } }`))
	th = mustTheme(t, child, parent)
	require.Equal(t, colorz.Spec{Bg: ansi(4)}, resolve(th, "header", Dark))

	// Kind variants.
	th = mustTheme(t, ParseFile("a", []byte(`styles: { number.decimal: { fg: magenta } }`)))
	require.Equal(t, colorz.Spec{Fg: ansi(5)}, resolve(th, "json.number.decimal", Dark))
	require.Equal(t, colorz.Spec{Fg: ansi(6)}, resolve(th, "json.number.int", Dark))
}

func TestPinning(t *testing.T) {
	t.Parallel()

	darkOnly := mustTheme(t, ParseFile("nordish", []byte(`dark: { styles: { header: { fg: red } } }`)))
	require.Equal(t, CoverageDarkOnly, darkOnly.Coverage())
	bg, pinned := darkOnly.Pinned()
	require.True(t, pinned)
	require.Equal(t, Dark, bg)

	// The whole chain, default included, resolves for dark.
	spec, _ := darkOnly.Resolve(MustParseKey("string"), Light)
	require.Equal(t, colorz.Spec{Fg: ansi(2)}, spec, "default's dark value, not its light one")
	require.Equal(t, Dark, NewPalette(darkOnly, Light, colorz.DepthTrue).Background())

	lightOnly := mustTheme(t, ParseFile("x", []byte(`light: { styles: { header: { fg: red } } }`)))
	require.Equal(t, CoverageLightOnly, lightOnly.Coverage())

	stylesOnly := mustTheme(t, ParseFile("x", []byte(`styles: { header: { fg: red } }`)))
	require.Equal(t, CoverageSame, stylesOnly.Coverage())
	_, pinned = stylesOnly.Pinned()
	require.False(t, pinned)

	stylesPlusDark := mustTheme(t, ParseFile("x", []byte(`
styles: { header: { fg: red } }
dark: { styles: { header: { fg: blue } } }`)))
	require.Equal(t, CoverageSeparate, stylesPlusDark.Coverage())

	require.Equal(t, CoverageSame, Default().Coverage())
	_, pinned = Default().Pinned()
	require.False(t, pinned)
}

func TestParseFile_problems(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name   string
		data   string
		broken bool
		// wantMsgs are regexes, one per expected problem.
		wantMsgs []string
		// wantDecls are the keys expected to survive in styles.
		wantDecls []string
	}{
		{name: "empty", data: ``},
		{name: "comment_only", data: "# nothing\n"},
		{name: "invalid_yaml", data: "styles: [", broken: true, wantMsgs: []string{"invalid YAML"}},
		{
			name: "duplicate_key", broken: true,
			data:     "styles:\n  header: {}\n  header: {}\n",
			wantMsgs: []string{"invalid YAML.*already defined"},
		},
		{
			name: "null_and_quoted_null_duplicate", broken: true,
			data:     "styles:\n  null: {}\n  \"null\": {}\n",
			wantMsgs: []string{"already defined"},
		},
		{name: "top_level_list", data: "- a\n", broken: true, wantMsgs: []string{"must be a YAML mapping"}},
		{name: "styles_list", data: "styles: [a]\n", broken: true, wantMsgs: []string{"styles must be a mapping"}},
		{name: "dark_scalar", data: "dark: x\n", broken: true, wantMsgs: []string{"dark: must be a mapping"}},
		{name: "description_map", data: "description: {a: b}\n", broken: true, wantMsgs: []string{"must be a string"}},
		{name: "extends_path", data: "extends: ../x\n", broken: true, wantMsgs: []string{"invalid theme name"}},
		{name: "unknown_top_level", data: "author: me\n", wantMsgs: []string{`unknown top-level key "author"`}},
		{
			name:      "unknown_element",
			data:      "styles:\n  nope: {}\n  json.keyword: {}\n  header: {}\n",
			wantMsgs:  []string{`unknown element "nope"`, `not valid in this scope`},
			wantDecls: []string{"header"},
		},
		{
			name:      "value_not_map",
			data:      "styles:\n  header: red\n  key: {}\n",
			wantMsgs:  []string{"header: value must be a mapping"},
			wantDecls: []string{"key"},
		},
		{
			name: "bad_colors",
			data: "styles:\n  header: { fg: Blue }\n  key: { fg: 15 }\n  string: { bg: \"208\" }\n" +
				"  number: { fg: \"#abc\" }\n  bool: { fg: 256 }\n  null: { fg: hi-blue }\n" +
				"  punc: { fg: [red] }\n  muted: { fg: \"#ABCDEF\", bg: 16 }\n",
			wantMsgs: []string{
				`header: fg: invalid color "Blue"`,
				`key: fg: color index must be 16-255: 15`,
				`string: bg: color index must be an unquoted number`,
				`number: fg: invalid color "#abc"`,
				`bool: fg: color index must be 16-255: 256`,
				`null: fg: invalid color "hi-blue"`,
				`punc: fg: invalid color`,
			},
			wantDecls: []string{"muted"},
		},
		{
			name:      "unknown_attr_drops_only_itself",
			data:      "styles:\n  header: { fg: red, attrs: [bold, blink] }\n",
			wantMsgs:  []string{`unknown attribute "blink"`},
			wantDecls: []string{"header"},
		},
		{
			name:     "attrs_scalar",
			data:     "styles:\n  header: { attrs: bold }\n",
			wantMsgs: []string{"attrs: must be a list"},
		},
		{
			name:      "unknown_value_key",
			data:      "styles:\n  header: { fg: red, ul: red }\n",
			wantMsgs:  []string{`header: unknown key "ul"`},
			wantDecls: []string{"header"},
		},
		{
			name:      "bare_null_key",
			data:      "styles:\n  null: { attrs: [italic] }\n",
			wantDecls: []string{"null"},
		},
		{
			name:      "anchors_and_aliases",
			data:      "x: &blue { fg: blue }\nstyles:\n  header: *blue\n  key: *blue\n",
			wantMsgs:  []string{`unknown top-level key "x"`},
			wantDecls: []string{"header", "key"},
		},
		{
			name: "undefined_alias", broken: true,
			data:     "extends: *missing\n",
			wantMsgs: []string{`undefined alias \*missing`},
		},
		{
			name:     "section_unknown_key",
			data:     "dark:\n  colors: {}\n",
			wantMsgs: []string{`dark: unknown key "colors"`},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := ParseFile(tc.name, []byte(tc.data))
			require.Equal(t, tc.broken, f.Broken(), f.Problems)
			require.Len(t, f.Problems, len(tc.wantMsgs), f.Problems)
			for i, want := range tc.wantMsgs {
				require.Regexp(t, regexp.MustCompile(want), f.Problems[i].Msg)
			}
			if tc.broken {
				return
			}
			var gotDecls []string
			for k := range f.decls[SectionStyles] {
				gotDecls = append(gotDecls, k.String())
			}
			slices.Sort(gotDecls)
			slices.Sort(tc.wantDecls)
			require.Equal(t, tc.wantDecls, gotDecls)
		})
	}

	// Hex is lowercased; the value is the same either way.
	f := ParseFile("hex", []byte(`styles: { header: { fg: "#ABCDEF" } }`))
	spec := f.decls[SectionStyles][MustParseKey("header")].spec
	require.Equal(t, "#abcdef", spec.Fg.String())
}

func writeFile(t *testing.T, dir, name, data string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600))
}

func TestLoader(t *testing.T) {
	t.Parallel()

	dir := tu.TempDir(t)
	l := &Loader{
		builtin: fstest.MapFS{
			"default.yml": {Data: []byte("styles: {}")},
			"nord.yml":    {Data: []byte("dark: { styles: { header: { fg: \"#88c0d0\" } } }")},
			"ocean.yml":   {Data: []byte("styles: { header: { fg: blue } }")},
		},
		UserDir: dir,
	}

	writeFile(t, dir, "nord.yml", "extends: nord\ndark: { styles: { string: { fg: red } } }\n")
	writeFile(t, dir, "mine.yml", "extends: ocean\nstyles: { key: { fg: red } }\n")
	writeFile(t, dir, "default.yml", "styles: { header: { fg: red } }\n")
	writeFile(t, dir, "Upper.yml", "styles: {}\n")
	writeFile(t, dir, "notes.txt", "hi\n")
	writeFile(t, dir, ".DS_Store", "x")
	writeFile(t, dir, "cycle-a.yml", "extends: cycle-b\n")
	writeFile(t, dir, "cycle-b.yml", "extends: cycle-a\n")
	writeFile(t, dir, "orphan.yml", "extends: nonexistent\n")
	writeFile(t, dir, "broken.yml", "styles: [\n")
	writeFile(t, dir, "child-of-broken.yml", "extends: broken\n")

	entries, err := l.List()
	require.NoError(t, err)
	var got []string
	for _, e := range entries {
		switch {
		case e.Flag != "":
			got = append(got, e.Name+"!")
		case e.Builtin:
			got = append(got, e.Name+"(b)")
		case e.Shadows:
			got = append(got, e.Name+"(u,shadows)")
		default:
			got = append(got, e.Name+"(u)")
		}
	}
	require.Equal(t, []string{
		"broken(u)", "child-of-broken(u)", "cycle-a(u)", "cycle-b(u)", "default(b)", "mine(u)",
		"nord(u,shadows)", "ocean(b)", "orphan(u)",
		"Upper.yml!", "default.yml!", "notes.txt!",
	}, got)

	// A user nord extending nord means the built-in nord.
	th, err := l.Load("nord")
	require.NoError(t, err)
	var chain []string
	for _, f := range th.Chain() {
		chain = append(chain, f.Name+map[bool]string{true: "(b)", false: "(u)"}[f.Builtin])
	}
	require.Equal(t, []string{"nord(u)", "nord(b)", "default(b)"}, chain)
	require.Equal(t, CoverageDarkOnly, th.Coverage())

	th, err = l.Load("mine")
	require.NoError(t, err)
	require.Len(t, th.Chain(), 3)

	// The user default.yml is ignored: default is always the built-in.
	th, err = l.Load("default")
	require.NoError(t, err)
	require.Len(t, th.Chain(), 1)
	require.True(t, th.File().Builtin)

	_, err = l.Load("cycle-a")
	require.ErrorContains(t, err, "extends: cycle")

	_, err = l.Load("orphan")
	require.ErrorContains(t, err, "extends: theme nonexistent not found")

	_, err = l.Load("nonexistent")
	require.ErrorIs(t, err, ErrNotFound)

	_, err = l.Load("broken")
	var brokenErr *BrokenError
	require.ErrorAs(t, err, &brokenErr)

	_, err = l.Load("child-of-broken")
	require.ErrorAs(t, err, &brokenErr)

	_, err = l.Load("Upper")
	require.Error(t, err)
	_, err = l.Load("../x")
	require.ErrorContains(t, err, "invalid theme name")

	// No user dir.
	l.UserDir = filepath.Join(dir, "missing")
	require.Equal(t, []string{"default", "nord", "ocean"}, l.Names())
}

func builtinNames(t *testing.T) []string {
	t.Helper()
	l := NewLoader("")
	names := l.Names()
	require.Contains(t, names, DefaultName)
	require.Contains(t, names, "contrast")
	return names
}

// TestBuiltins_strict checks every built-in theme in strict mode: it loads,
// has no problems at all, starts with the schema directive, and has lowercase hex colors.
func TestBuiltins_strict(t *testing.T) {
	t.Parallel()

	upperHex := regexp.MustCompile(`#[0-9a-fA-F]*[A-F][0-9a-fA-F]*`)
	for _, name := range builtinNames(t) {
		th, err := NewLoader("").Load(name)
		require.NoError(t, err, name)
		require.Empty(t, th.Problems(), name)

		data, err := fs.ReadFile(themes.FS, name+Ext)
		require.NoError(t, err)
		first, _, _ := strings.Cut(string(data), "\n")
		require.Equal(t, "# $schema: ../jsonschema/theme.schema.json", first, name)
		require.False(t, upperHex.Match(data), "%s: hex colors must be lowercase", name)
		require.NotEmpty(t, th.File().Description, "%s: needs a description", name)
	}
}

// TestDefault_complete checks that default styles every element, directly or
// through a fallback, on both backgrounds.
func TestDefault_complete(t *testing.T) {
	t.Parallel()

	for _, bg := range []Background{Dark, Light} {
		for _, k := range AllKeys() {
			_, origin := Default().Resolve(k, bg)
			require.True(t, origin.Found, "default doesn't style %s on %s", k, bg)
		}
	}
}

// TestNamesOnly checks that default and contrast use only color names,
// so they follow the terminal's palette and work at any color depth.
func TestNamesOnly(t *testing.T) {
	t.Parallel()

	for _, name := range []string{DefaultName, "contrast"} {
		th, err := NewLoader("").Load(name)
		require.NoError(t, err)
		minDepth, full := Requirements(th)
		require.Equal(t, colorz.Depth16, minDepth, name)
		require.Equal(t, colorz.Depth16, full, name)
	}
}

// TestHighContrast_noFaint enforces decision 54: no faint text anywhere.
func TestHighContrast_noFaint(t *testing.T) {
	t.Parallel()

	th, err := NewLoader("").Load("contrast")
	require.NoError(t, err)
	for _, bg := range []Background{Dark, Light} {
		for _, k := range AllKeys() {
			spec, origin := th.Resolve(k, bg)
			require.Zero(t, spec.Attrs&colorz.AttrFaint, "%s on %s is faint (from %s in %s)",
				k, bg, origin.Key, origin.Theme)
		}
	}
}

func TestPalette_16colorFallback(t *testing.T) {
	t.Parallel()

	hexTheme := mustTheme(t, ParseFile("hexy", []byte(`styles: { header: { fg: "#ff0000" } }`)))

	p := NewPalette(hexTheme, Dark, colorz.Depth16)
	require.Equal(t, DefaultName, p.Name())
	require.Equal(t, "hexy", p.Requested().Name())
	require.NotEmpty(t, p.Fallback())
	require.Equal(t, colorz.Spec{Fg: ansi(4), Attrs: colorz.AttrBold}, p.Spec(MustParseKey("header")))

	p = NewPalette(hexTheme, Dark, colorz.Depth256)
	require.Empty(t, p.Fallback())
	require.Equal(t, colorz.Spec{Fg: colorz.IndexColor(196)}, p.Spec(MustParseKey("header")))

	p = NewPalette(hexTheme, Dark, colorz.DepthTrue)
	require.Equal(t, colorz.Spec{Fg: colorz.RGBColor(255, 0, 0)}, p.Spec(MustParseKey("header")))

	// The fallback judges values resolved for the current background only.
	lightHex := mustTheme(t, ParseFile("x", []byte(`
styles: { header: { fg: red } }
light: { styles: { header: { fg: "#0000ff" } } }`)))
	require.Empty(t, NewPalette(lightHex, Dark, colorz.Depth16).Fallback())
	require.NotEmpty(t, NewPalette(lightHex, Light, colorz.Depth16).Fallback())
}

// TestBuiltins_list pins the built-in theme list and each theme's coverage
// (decision 69 of the theme design).
func TestBuiltins_list(t *testing.T) {
	t.Parallel()

	want := map[string]Coverage{
		"catppuccin": CoverageSeparate,
		"darcula":    CoverageSeparate,
		DefaultName:  CoverageSame,
		"github":     CoverageSeparate,
		"gruvbox":    CoverageSeparate,
		"contrast":   CoverageSeparate,
		"nord":       CoverageDarkOnly,
		"rose-pine":  CoverageSeparate,
		"solarized":  CoverageSeparate,
		"tokyonight": CoverageSeparate,
	}

	l := NewLoader("")
	require.Len(t, l.Names(), len(want))
	for name, cov := range want {
		th, err := l.Load(name)
		require.NoError(t, err, name)
		require.Equal(t, cov, th.Coverage(), name)
	}
}

// TestBuiltins_descriptionLength checks that every built-in theme has a
// description of at most 100 characters: two lines in the theme browser at
// 80 columns, where the built-in themes' descriptions are padded to the
// longest. See "Adding a built-in theme" in docs/THEMES.md.
func TestBuiltins_descriptionLength(t *testing.T) {
	t.Parallel()
	const maxLen = 100
	l := NewLoader("")
	for _, name := range l.Names() {
		th, err := l.Load(name)
		require.NoError(t, err, name)
		desc := th.File().Description
		require.NotEmpty(t, desc, "theme %s has no description", name)
		require.LessOrEqual(t, utf8.RuneCountInString(desc), maxLen,
			"theme %s: description is longer than %d characters: %q", name, maxLen, desc)
	}
}

// TestBaseKeys checks the order and contents of BaseKeys: no unknown, and
// syntax.name right after syntax.keyword.
func TestBaseKeys(t *testing.T) {
	keys := BaseKeys()
	require.NotContains(t, keys, ElementKey{Element: Unknown})

	i := slices.Index(keys, ElementKey{Scope: ScopeSyntax, Element: Keyword})
	require.NotEqual(t, -1, i)
	require.Less(t, i+1, len(keys))
	require.Equal(t, ElementKey{Scope: ScopeSyntax, Element: Name}, keys[i+1])
}

// TestFile_title checks the title key: parsed and trimmed, a fallback to the
// name in DisplayName, and an error for a value that isn't a string.
func TestFile_title(t *testing.T) {
	f := ParseFile("tn", []byte("title: \" Tokyo Night \"\nstyles: { header: { fg: red } }\n"))
	require.False(t, f.Broken())
	require.Equal(t, "Tokyo Night", f.Title)
	require.Equal(t, "Tokyo Night", f.DisplayName())

	f = ParseFile("plain", []byte("styles: { header: { fg: red } }\n"))
	require.Empty(t, f.Title)
	require.Equal(t, "plain", f.DisplayName())

	f = ParseFile("bad", []byte("title: { a: b }\n"))
	require.True(t, f.Broken())

	// Every built-in theme has a title.
	l := NewLoader("")
	for _, name := range l.Names() {
		th, err := l.Load(name)
		require.NoError(t, err, name)
		require.NotEmpty(t, th.File().Title, name)
	}
}

// TestParseFile_yamlPosition checks that invalid YAML is reported with its
// line and column, which the browser uses to show the lines around it, and
// that the message doesn't repeat them.
func TestParseFile_yamlPosition(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"unclosed sequence":  "styles: [\n",
		"unclosed mapping":   "styles:\n  header: { fg: red\n",
		"bad indent":         "styles:\n  header: { fg: red }\n   key: { fg: blue }\n",
		"tab":                "styles:\n\theader: { fg: red }\n",
		"unterminated quote": "title: \"Mine\nstyles: {}\n",
		"duplicate key":      "title: a\ntitle: b\n",
		"missing colon":      "styles\n  header: { fg: red }\n",
	} {
		f := ParseFile("x", []byte(data))
		require.True(t, f.Broken(), name)
		p := f.Problems[0]
		require.Positive(t, p.Line, name)
		require.Positive(t, p.Column, name)
		require.True(t, strings.HasPrefix(p.Msg, "invalid YAML: "), name)
		require.NotRegexp(t, `^invalid YAML: \[\d+:\d+\]`, p.Msg, name)
		require.Equal(t, fmt.Sprintf("line %d, column %d: %s", p.Line, p.Column, p.Msg), p.String(), name)
	}
}

// TestParseFile_urlTrimmed checks that a URL written as a YAML block has
// no trailing newline, as a title and description don't.
func TestParseFile_urlTrimmed(t *testing.T) {
	t.Parallel()
	f := ParseFile("x", []byte("url: |\n  https://example.com\n"))
	require.Equal(t, "https://example.com", f.URL)
}

// noPositionError is a YAML error whose token has no position, and whose
// Error, which formats the position, mustn't be called.
type noPositionError struct{}

func (noPositionError) Error() string                 { panic("Error formats the position") }
func (noPositionError) GetToken() *token.Token        { return &token.Token{} }
func (noPositionError) GetMessage() string            { return "something's wrong" }
func (noPositionError) FormatError(bool, bool) string { panic("FormatError formats the position") }

// TestYAMLProblem_noPosition checks that a YAML error with no position is
// recorded by its message, without a position.
func TestYAMLProblem_noPosition(t *testing.T) {
	t.Parallel()
	p := &fileParser{f: &File{Name: "x"}}
	p.yamlProblem(noPositionError{})
	require.Len(t, p.f.Problems, 1)
	require.Equal(t, 0, p.f.Problems[0].Line)
	require.Equal(t, "invalid YAML: something's wrong", p.f.Problems[0].Msg)
}

// TestLoader_yamlExt checks that a user theme's file can end in .yaml as
// well as .yml, and that a .yml file takes precedence over a .yaml file of
// the same name, which is skipped.
func TestLoader_yamlExt(t *testing.T) {
	t.Parallel()
	dir := tu.TempDir(t)
	l := NewLoader(dir)
	writeFile(t, dir, "alt.yaml", "title: Alt\nextends: also\n")
	writeFile(t, dir, "also.yaml", "title: Also\n")
	writeFile(t, dir, "both.yaml", "title: Both YAML\n")
	writeFile(t, dir, "both.yml", "title: Both YML\n")
	writeFile(t, dir, "notes.txt", "hi\n")

	entries, err := l.List()
	require.NoError(t, err)
	flags := map[string]string{}
	var names []string
	for _, e := range entries {
		if e.Flag != "" {
			flags[e.Name] = e.Flag
			continue
		}
		if !e.Builtin {
			names = append(names, e.Name+" "+filepath.Base(e.Path))
		}
	}
	require.Equal(t, []string{"also also.yaml", "alt alt.yaml", "both both.yml"}, names)
	require.Equal(t, map[string]string{
		"both.yaml": "skipped: both.yml has the same name",
		"notes.txt": "skipped: not a .yml or .yaml file",
	}, flags)

	th, err := l.Load("alt")
	require.NoError(t, err)
	require.Equal(t, "Alt", th.File().Title)
	require.Equal(t, "also", th.Chain()[1].Name, "a .yaml theme can extend another")
	th, err = l.Load("both")
	require.NoError(t, err)
	require.Equal(t, "Both YML", th.File().Title)
}

// TestCoverage_Describe checks how show and the theme browser describe a
// theme's dark and light mode colors.
func TestCoverage_Describe(t *testing.T) {
	t.Parallel()
	require.Equal(t, "separate colors for dark and light mode", CoverageSeparate.Describe())
	require.Equal(t, "the same colors in dark and light mode", CoverageSame.Describe())
	require.Equal(t, "dark mode only", CoverageDarkOnly.Describe())
	require.Equal(t, "light mode only", CoverageLightOnly.Describe())
}
