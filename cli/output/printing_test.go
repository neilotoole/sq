package output_test

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/progress"
)

type namedStyle struct {
	style *colorz.Style
	name  string
}

// styleFields returns the *colorz.Style fields of the struct pointed to by
// v.
func styleFields(t *testing.T, v any) []namedStyle {
	t.Helper()

	rv := reflect.ValueOf(v).Elem()
	styleType := reflect.TypeFor[*colorz.Style]()

	var styles []namedStyle
	for i := range rv.NumField() {
		sf := rv.Type().Field(i)
		if !sf.IsExported() || sf.Type != styleType {
			continue
		}
		s, _ := reflect.TypeAssert[*colorz.Style](rv.Field(i))
		styles = append(styles, namedStyle{style: s, name: sf.Name})
	}
	return styles
}

// TestPrinting_EnableColor verifies that EnableColor turns every style of
// Printing and Printing.Diff on or off, including on a clone and a scoped
// copy, and leaves Printing.Progress alone.
func TestPrinting_EnableColor(t *testing.T) {
	t.Parallel()

	const text = "text"

	for _, enable := range []bool{true, false} {
		pr := output.NewPrinting()
		pr.Progress.EnableColor(true)
		pr.EnableColor(enable)
		require.True(t, pr.Progress.IsEnabled(), "EnableColor must not change progress styles")

		for _, p := range []*output.Printing{pr, pr.Clone(), pr.Scoped(theme.ScopeJSON)} {
			styles := styleFields(t, p)
			styles = append(styles, styleFields(t, p.Diff)...)
			require.Greater(t, len(styles), 50)

			for _, f := range styles {
				require.NotNil(t, f.style, f.name)
				got := f.style.Sprint(text)
				switch {
				case !enable:
					require.Equal(t, text, got, "enable=%v: %s is styled", enable, f.name)
				case f.style.Spec().IsZero():
					require.Equal(t, text, got, "%s has a zero spec but is styled", f.name)
				default:
					require.Contains(t, got, "\x1b[", "enable=%v: %s is not styled", enable, f.name)
				}
			}
		}
	}
}

func TestPrinting_Clone_IndependentStyles(t *testing.T) {
	t.Parallel()

	var nilPr *output.Printing
	require.Nil(t, nilPr.Clone())

	sparse := &output.Printing{}
	sparseClone := sparse.Clone()
	require.NotNil(t, sparseClone)
	require.Nil(t, sparseClone.Diff)
	require.Nil(t, sparseClone.Key)

	pr := output.NewPrinting()
	pr.EnableColor(true)
	origKeyOut := pr.Key.Sprint("k")
	origHeaderOut := pr.Diff.Header.Sprint("h")

	cl := pr.Clone()
	require.NotSame(t, pr, cl)
	require.NotSame(t, pr.Diff, cl.Diff)
	require.NotSame(t, pr.Progress, cl.Progress)
	require.Same(t, pr.Theme(), cl.Theme())

	orig := append(styleFields(t, pr), styleFields(t, pr.Diff)...)
	cloned := append(styleFields(t, cl), styleFields(t, cl.Diff)...)
	require.Len(t, cloned, len(orig))
	for i := range orig {
		require.NotSame(t, orig[i].style, cloned[i].style, orig[i].name)
		require.True(t, orig[i].style.Equal(cloned[i].style), orig[i].name)
	}

	// Disabling color on a clone must not affect pr.
	cl.EnableColor(false)
	require.True(t, cl.IsMonochrome())
	require.False(t, pr.IsMonochrome())
	require.Equal(t, origKeyOut, pr.Key.Sprint("k"))
	require.Equal(t, origHeaderOut, pr.Diff.Header.Sprint("h"))
	require.Equal(t, "k", cl.Key.Sprint("k"))
	require.Equal(t, "h", cl.Diff.Header.Sprint("h"))
}

func paletteFor(t *testing.T, yml string, bg theme.Background) *theme.Palette {
	t.Helper()
	f := theme.ParseFile("test", []byte(yml))
	require.False(t, f.Broken(), f.Problems)
	th, err := theme.FromFile(f)
	require.NoError(t, err)
	return theme.NewPalette(th, bg, colorz.DepthTrue)
}

// TestPrinting_SetTheme_keepsEnabledState verifies that applying a theme
// never turns color on for output that has it off, and keeps the diff and
// progress styles' own state.
func TestPrinting_SetTheme_keepsEnabledState(t *testing.T) {
	t.Parallel()

	p := paletteFor(t, `styles: { header: { fg: red }, diff.header: { fg: red }, progress.bar: { fg: red } }`,
		theme.Dark)

	pr := output.NewPrinting()
	pr.EnableColor(false)
	pr.Progress.EnableColor(true)
	pr.SetTheme(p)
	require.True(t, pr.IsMonochrome())
	require.Equal(t, "x", pr.Header.Sprint("x"))
	require.Equal(t, "x", pr.Diff.Header.Sprint("x"))
	require.True(t, pr.Progress.IsEnabled())
	require.Equal(t, "\x1b[31mx\x1b[39m", pr.Progress.Filler.Sprint("x"))

	pr = output.NewPrinting()
	pr.Progress.EnableColor(false)
	pr.SetTheme(p)
	require.Equal(t, "\x1b[31mx\x1b[39m", pr.Header.Sprint("x"))
	require.Equal(t, "\x1b[31mx\x1b[39m", pr.Diff.Header.Sprint("x"))
	require.False(t, pr.Progress.IsEnabled())
	require.Equal(t, "x", pr.Progress.Filler.Sprint("x"))
	require.Same(t, p, pr.Theme())
}

// TestPrinting_emptyStyleWritesNothing verifies that {} writes zero bytes,
// directly and through the sequences the JSON and YAML writers use.
func TestPrinting_emptyStyleWritesNothing(t *testing.T) {
	t.Parallel()

	pr := output.NewPrinting()
	pr.SetTheme(paletteFor(t, `styles: { header: {}, string: {}, punc: {}, key: {} }`, theme.Dark))
	for _, s := range []*colorz.Style{pr.Header, pr.String, pr.Punc, pr.PuncColon, pr.Key} {
		require.Equal(t, "x", s.Sprint("x"))
		require.Equal(t, colorz.Seqs{}, s.Seqs())
		require.Equal(t, colorz.Seqs{}, s.RawSeqs())
	}
	jpr := pr.Scoped(theme.ScopeJSON)
	require.Equal(t, colorz.Seqs{}, jpr.String.RawSeqs())
}

func TestPrinting_Scoped(t *testing.T) {
	t.Parallel()

	pr := output.NewPrinting()
	pr.SetTheme(paletteFor(t, `styles: { json.string: { fg: red }, sql.keyword: { fg: magenta } }`, theme.Dark))

	require.Equal(t, theme.ScopeNone, pr.Scope())
	jpr := pr.Scoped(theme.ScopeJSON)
	require.Equal(t, theme.ScopeJSON, jpr.Scope())
	require.Same(t, jpr, jpr.Scoped(theme.ScopeJSON))
	require.Equal(t, "\x1b[31mx\x1b[39m", jpr.String.Sprint("x"))
	require.Equal(t, "\x1b[32mx\x1b[39m", pr.String.Sprint("x"), "unscoped is unaffected")
	require.Equal(t, "\x1b[35mx\x1b[39m", pr.Scoped(theme.ScopeSQL).Keyword.Sprint("x"))

	// Scoping keeps the enabled state.
	pr.EnableColor(false)
	require.Equal(t, "x", pr.Scoped(theme.ScopeJSON).String.Sprint("x"))
}

// TestNewPrinting_matchesDefaultTheme verifies that the library defaults,
// diffdoc.NewColors and progress.DefaultColors, match the built-in default
// theme resolved for a dark background, which is what NewPrinting uses.
func TestNewPrinting_matchesDefaultTheme(t *testing.T) {
	t.Parallel()

	pr := output.NewPrinting()
	require.Equal(t, theme.DefaultName, pr.Theme().Name())

	wantDiff, gotDiff := diffdoc.NewColors(), pr.Diff
	for i, want := range styleFields(t, wantDiff) {
		got := styleFields(t, gotDiff)[i]
		require.True(t, want.style.Equal(got.style), "diff %s: library %s, theme %s",
			want.name, want.style.Spec(), got.style.Spec())
	}

	wantProg, gotProg := progress.DefaultColors(), pr.Progress
	for i, want := range styleFields(t, wantProg) {
		got := styleFields(t, gotProg)[i]
		require.True(t, want.style.Equal(got.style), "progress %s: library %s, theme %s",
			want.name, want.style.Spec(), got.style.Spec())
	}
}

// TestPrinting_ForKind verifies that every kind maps to its own style, so a
// new kind without a theme key fails here.
func TestPrinting_ForKind(t *testing.T) {
	t.Parallel()

	pr := output.NewPrinting()
	seen := map[*colorz.Style]kind.Kind{}
	for k := kind.Kind(0); ; k++ {
		if _, err := k.MarshalText(); err != nil {
			require.Greater(t, int(k), 10, "kind enumeration stopped early")
			break
		}
		s := pr.ForKind(k)
		require.NotNil(t, s, k.String())
		if prev, ok := seen[s]; ok {
			t.Fatalf("kinds %s and %s map to the same style", prev, k)
		}
		seen[s] = k
		if k != kind.Unknown {
			require.NotSame(t, pr.Unknown, s, "kind %s maps to unknown", k)
		}
	}
}
