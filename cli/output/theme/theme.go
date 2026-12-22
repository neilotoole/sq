// Package theme implements sq's color themes: the element registry, theme
// file parsing and validation, theme discovery (built-in and user themes),
// and resolution of each element's style.
//
// Resolution follows the CSS cascade (decision 41 of the design): the themes
// in an extends chain are layers, child first. Within one theme the most
// specific key wins, with scope ranked above variant; the dark or light
// section wins only an exact tie with the top-level styles. Then come the
// element's explicit fallbacks, in the same theme, and then the parent
// theme.
package theme

import (
	"slices"

	"github.com/neilotoole/sq/libsq/core/colorz"
)

// Background is the terminal background a theme is resolved for.
type Background uint8

// The backgrounds.
const (
	Dark Background = iota
	Light
)

// String returns "dark" or "light".
func (b Background) String() string {
	if b == Light {
		return "light"
	}
	return "dark"
}

// section returns the theme file section for b.
func (b Background) section() Section {
	if b == Light {
		return SectionLight
	}
	return SectionDark
}

// Coverage describes how a theme's colors relate to dark and light
// backgrounds.
type Coverage string

// The coverage values.
const (
	// CoverageSame means the theme declares only top-level styles (or
	// nothing): it uses the same colors in dark and light mode.
	CoverageSame Coverage = "same"

	// CoverageSeparate means the theme declares both background sections, or
	// top-level styles plus one section: its colors differ between dark and
	// light backgrounds.
	CoverageSeparate Coverage = "separate"

	// CoverageDarkOnly means the theme declares only a dark section. It's
	// pinned to dark.
	CoverageDarkOnly Coverage = "dark only"

	// CoverageLightOnly means the theme declares only a light section. It's
	// pinned to light.
	CoverageLightOnly Coverage = "light only"
)

// Describe returns a short description of c, such as "separate dark and
// light colors".
func (c Coverage) Describe() string {
	switch c {
	case CoverageSeparate:
		return "separate colors for dark and light mode"
	case CoverageSame:
		return "the same colors in dark and light mode"
	case CoverageDarkOnly:
		return "dark mode only"
	case CoverageLightOnly:
		return "light mode only"
	default:
		return string(c)
	}
}

// Theme is a loaded theme: its own file and its extends chain, ending with
// the built-in default theme. A Theme is immutable.
type Theme struct {
	// chain is the theme's file followed by its ancestors; the last is the
	// built-in default.
	chain []*File
}

// Name returns the theme's name.
func (t *Theme) Name() string {
	return t.chain[0].Name
}

// File returns the theme's own file.
func (t *Theme) File() *File {
	return t.chain[0]
}

// Chain returns the theme's file followed by its ancestors, ending with the
// built-in default.
func (t *Theme) Chain() []*File {
	return slices.Clone(t.chain)
}

// Problems returns the problems found in the theme's files, child first.
func (t *Theme) Problems() []Problem {
	var problems []Problem
	for _, f := range t.chain {
		problems = append(problems, f.Problems...)
	}
	return problems
}

// Coverage returns the theme's coverage, judged from its own file and its
// ancestors other than the built-in default. (Every theme inherits from
// default, so dark and light colors there would make every theme "separate".)
// For default itself, its own file counts.
func (t *Theme) Coverage() Coverage {
	var styles, dark, light bool
	for i, f := range t.chain {
		if i > 0 && f.Builtin && f.Name == DefaultName {
			continue
		}
		styles = styles || f.declares(SectionStyles)
		dark = dark || f.declares(SectionDark)
		light = light || f.declares(SectionLight)
	}

	switch {
	case dark && light, styles && (dark || light):
		return CoverageSeparate
	case dark:
		return CoverageDarkOnly
	case light:
		return CoverageLightOnly
	default:
		return CoverageSame
	}
}

// Pinned returns the background the theme is pinned to, and true; or false
// if the theme isn't pinned. A theme whose own file and non-default
// ancestors declare exactly one background section, and no top-level
// styles, is pinned to that background (decision 57).
func (t *Theme) Pinned() (Background, bool) {
	switch t.Coverage() {
	case CoverageDarkOnly:
		return Dark, true
	case CoverageLightOnly:
		return Light, true
	case CoverageSame, CoverageSeparate:
		return Dark, false
	default:
		return Dark, false
	}
}

// Origin describes where a resolved style came from.
type Origin struct {
	// Theme is the name of the theme that supplied the style.
	Theme string

	// Key is the key that supplied the style.
	Key ElementKey

	// Section is the section the key was found in.
	Section Section

	// Path is the user theme file's path, or empty for a built-in theme.
	Path string

	// Builtin is true if the theme is built in.
	Builtin bool

	// Found is false if no theme in the chain styles the element.
	Found bool
}

// Resolve returns the style for k on background bg, and its origin. The
// theme's pinned background, if any, overrides bg. If nothing in the chain
// styles k, the zero spec is returned.
func (t *Theme) Resolve(k ElementKey, bg Background) (colorz.Spec, Origin) {
	if pinned, ok := t.Pinned(); ok {
		bg = pinned
	}
	k = normalize(k)
	for _, f := range t.chain {
		if spec, origin, ok := resolveInFile(f, k, bg, 0); ok {
			return spec, origin
		}
	}
	return colorz.Spec{}, Origin{}
}

// resolveInFile searches f for k: the candidate keys, most specific first,
// then k's explicit fallback, recursively.
func resolveInFile(f *File, k ElementKey, bg Background, depth int) (colorz.Spec, Origin, bool) {
	for _, cand := range candidates(k) {
		for _, sect := range []Section{bg.section(), SectionStyles} {
			if d, ok := f.lookup(sect, cand); ok {
				return d.spec, Origin{
					Theme:   f.Name,
					Path:    f.Path,
					Builtin: f.Builtin,
					Key:     cand,
					Section: sect,
					Found:   true,
				}, true
			}
		}
	}

	if fb, ok := fallbackOf(k); ok && depth < 8 {
		return resolveInFile(f, fb, bg, depth+1)
	}
	return colorz.Spec{}, Origin{}, false
}
