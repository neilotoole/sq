package theme

import (
	"sync"

	"github.com/neilotoole/sq/libsq/core/colorz"
)

// Palette is a theme resolved for one background and color depth: the final
// style for every element, with downsampling applied. A Palette is
// immutable and safe for concurrent use.
type Palette struct {
	requested *Theme
	theme     *Theme
	specs     map[ElementKey]colorz.Spec
	fallback  string
	bg        Background
	depth     colorz.Depth
}

// NewPalette resolves t for background bg and color depth depth. If t is
// pinned to a background, that background is used instead of bg. On a
// 16-color terminal, a theme that uses any index or hex color, resolved for
// the background (inherited values included), falls back to the built-in
// default as a whole; see [Palette.Fallback].
func NewPalette(t *Theme, bg Background, depth colorz.Depth) *Palette {
	if pinned, ok := t.Pinned(); ok {
		bg = pinned
	}

	p := &Palette{requested: t, theme: t, bg: bg, depth: depth}
	p.specs = resolveAll(t, bg)

	if depth == colorz.Depth16 {
		for _, spec := range p.specs {
			if spec.Requires() > colorz.Depth16 {
				p.theme = Default()
				p.fallback = "theme " + t.Name() + " needs 256 colors or more; the terminal reports 16"
				p.specs = resolveAll(p.theme, bg)
				break
			}
		}
	}

	for k, spec := range p.specs {
		p.specs[k] = spec.ForDepth(depth)
	}
	return p
}

func resolveAll(t *Theme, bg Background) map[ElementKey]colorz.Spec {
	keys := allKeys()
	specs := make(map[ElementKey]colorz.Spec, len(keys))
	for _, k := range keys {
		specs[k], _ = t.Resolve(k, bg)
	}
	return specs
}

// DefaultPalette returns the built-in default theme resolved for a dark
// background at truecolor depth (default uses only color names, so the
// depth doesn't matter). This is what output.NewPrinting uses.
func DefaultPalette() *Palette {
	return defaultPalette()
}

var defaultPalette = sync.OnceValue(func() *Palette {
	return NewPalette(Default(), Dark, colorz.DepthTrue)
})

// Spec returns the resolved style for k.
func (p *Palette) Spec(k ElementKey) colorz.Spec {
	if spec, ok := p.specs[k]; ok {
		return spec
	}
	spec, _ := p.theme.Resolve(k, p.bg)
	return spec.ForDepth(p.depth)
}

// Style returns a new, enabled style for k.
func (p *Palette) Style(k ElementKey) *colorz.Style {
	return colorz.NewStyle(p.Spec(k))
}

// Theme returns the theme the palette was resolved from. It's the built-in
// default if the requested theme fell back (see [Palette.Fallback]).
func (p *Palette) Theme() *Theme {
	return p.theme
}

// Requested returns the theme that was requested.
func (p *Palette) Requested() *Theme {
	return p.requested
}

// Name returns the name of the theme the palette was resolved from.
func (p *Palette) Name() string {
	return p.theme.Name()
}

// Background returns the background the palette was resolved for, after
// pinning.
func (p *Palette) Background() Background {
	return p.bg
}

// Depth returns the color depth the palette was resolved for.
func (p *Palette) Depth() colorz.Depth {
	return p.depth
}

// Fallback returns the reason the requested theme fell back to the built-in
// default, or empty if it didn't.
func (p *Palette) Fallback() string {
	return p.fallback
}

// Requirements returns the color depth t needs on either background: min,
// the minimum usable depth (256 if it uses index or hex colors, since hex is
// downsampled; else 16), and full, the depth that shows every color exactly
// (truecolor if it uses hex). See RequirementsFor for one background.
func Requirements(t *Theme) (minDepth, full colorz.Depth) {
	for _, bg := range []Background{Dark, Light} {
		m, f := RequirementsFor(t, bg)
		minDepth, full = max(minDepth, m), max(full, f)
	}
	return minDepth, full
}

// RequirementsFor is like Requirements, for background bg only. A theme can
// use named colors for one background and hex colors for the other, and on
// a 16-color terminal falls back to default only for the background that
// needs more colors.
func RequirementsFor(t *Theme, bg Background) (minDepth, full colorz.Depth) {
	for _, k := range allKeys() {
		spec, _ := t.Resolve(k, bg)
		minDepth = max(minDepth, spec.Requires())
		full = max(full, spec.Fidelity())
	}
	return minDepth, full
}
