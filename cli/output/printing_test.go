package output_test

import (
	"reflect"
	"testing"

	"github.com/fatih/color"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
)

// TestPrinting_EnableColorIgnoresGlobalNoColor verifies that after
// Printing.EnableColor, the output of every *color.Color field of Printing and
// of Printing.Diff, including on a clone, is independent of fatih/color's
// package-level color.NoColor. sq doesn't set that global, because a write to
// it races when commands run in parallel (#1510). That's safe only if every
// color carries its own enabled flag, which this test checks. A new color
// field that EnableColor misses would fall back to the global and fail here.
//
// This test writes color.NoColor, so it must not run in parallel.
func TestPrinting_EnableColorIgnoresGlobalNoColor(t *testing.T) {
	prev := color.NoColor
	t.Cleanup(func() { color.NoColor = prev })

	const text = "text"

	for _, enable := range []bool{true, false} {
		pr := output.NewPrinting()
		pr.EnableColor(enable)

		for _, p := range []*output.Printing{pr, pr.Clone()} {
			clrs := colorFields(t, p)
			clrs = append(clrs, colorFields(t, p.Diff)...)
			require.Len(t, clrs, 35)

			for _, f := range clrs {
				color.NoColor = true
				gotGlobalOff := f.clr.Sprint(text)
				color.NoColor = false
				gotGlobalOn := f.clr.Sprint(text)

				require.Equal(t, gotGlobalOn, gotGlobalOff,
					"enable=%v: %s output depends on color.NoColor", enable, f.name)
				if enable {
					// Also catches a color that EnableColor misses when NO_COLOR is
					// set: fatih/color.New then gives each color its own disabled
					// flag, so the output wouldn't depend on the global.
					require.Contains(t, gotGlobalOn, "\x1b[",
						"enable=%v: %s is not colored", enable, f.name)
				} else {
					require.Equal(t, text, gotGlobalOn,
						"enable=%v: %s is colored", enable, f.name)
				}
			}
		}
	}
}

type namedColor struct {
	clr  *color.Color
	name string
}

// colorFields returns the non-nil *color.Color fields of the struct pointed
// to by v.
func colorFields(t *testing.T, v any) []namedColor {
	t.Helper()

	rv := reflect.ValueOf(v).Elem()
	clrType := reflect.TypeFor[*color.Color]()

	var clrs []namedColor
	for i := range rv.NumField() {
		sf := rv.Type().Field(i)
		if !sf.IsExported() || sf.Type != clrType {
			continue
		}

		clr, _ := reflect.TypeAssert[*color.Color](rv.Field(i))
		require.NotNil(t, clr, "%s.%s", rv.Type().Name(), sf.Name)
		clrs = append(clrs, namedColor{name: rv.Type().Name() + "." + sf.Name, clr: clr})
	}
	return clrs
}

// TestPrinting_Clone_IndependentColors verifies that Printing.Clone handles a
// nil receiver, handles nil color fields, and returns independent *color.Color
// instances for Printing and Printing.Diff.
func TestPrinting_Clone_IndependentColors(t *testing.T) {
	var nilPr *output.Printing
	require.Nil(t, nilPr.Clone())

	sparse := &output.Printing{}
	sparseClone := sparse.Clone()
	require.NotNil(t, sparseClone)
	require.Nil(t, sparseClone.Diff)
	require.Nil(t, sparseClone.Key)

	partial := &output.Printing{Key: color.New(color.FgBlue)}
	partial.Key.EnableColor()
	partialClone := partial.Clone()
	require.NotNil(t, partialClone.Key)
	require.NotSame(t, partial.Key, partialClone.Key)
	require.True(t, partial.Key.Equals(partialClone.Key))
	require.Nil(t, partialClone.Bold)
	require.Nil(t, partialClone.Diff)

	pr := output.NewPrinting()
	pr.EnableColor(true)
	// Ensure spare slice capacity (cap > len) on Key and Diff.Header.
	pr.Key.Add(color.Underline)
	pr.Diff.Header.Add(color.FgCyan)
	pr.Diff.Header.Add(color.Underline)

	origKeyOut := pr.Key.Sprint("k")
	origHeaderOut := pr.Diff.Header.Sprint("h")

	cl := pr.Clone()
	require.NotSame(t, pr, cl)
	require.NotSame(t, pr.Diff, cl.Diff)

	origClrs := append(colorFields(t, pr), colorFields(t, pr.Diff)...)
	clonedClrs := append(colorFields(t, cl), colorFields(t, cl.Diff)...)
	require.Len(t, origClrs, 35)
	require.Len(t, clonedClrs, 35)

	for i := range origClrs {
		require.NotSame(t, origClrs[i].clr, clonedClrs[i].clr, origClrs[i].name)
		require.True(t, origClrs[i].clr.Equals(clonedClrs[i].clr), origClrs[i].name)
	}

	// Mutating clone colors with Add must not mutate pr's colors.
	cl.Key.Add(color.Faint)
	cl.Diff.Header.Add(color.Faint)
	require.Equal(t, origKeyOut, pr.Key.Sprint("k"))
	require.Equal(t, origHeaderOut, pr.Diff.Header.Sprint("h"))
	require.NotEqual(t, origKeyOut, cl.Key.Sprint("k"))
	require.NotEqual(t, origHeaderOut, cl.Diff.Header.Sprint("h"))

	// Disabling color on a clone must not affect pr.
	cl2 := pr.Clone()
	cl2.EnableColor(false)
	require.True(t, cl2.IsMonochrome())
	require.False(t, pr.IsMonochrome())
	require.Equal(t, origKeyOut, pr.Key.Sprint("k"))
	require.Equal(t, origHeaderOut, pr.Diff.Header.Sprint("h"))
	require.Equal(t, "k", cl2.Key.Sprint("k"))
	require.Equal(t, "h", cl2.Diff.Header.Sprint("h"))
}
