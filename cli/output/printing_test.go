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
