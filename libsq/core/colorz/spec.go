package colorz

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// ColorKind is the kind of a [Color].
type ColorKind uint8

const (
	// ColorNone means no color: nothing is written for it.
	ColorNone ColorKind = iota

	// ColorDefault is the terminal's own foreground or background color
	// (SGR 39 or 49).
	ColorDefault

	// ColorANSI is one of the 16 palette colors, 0-15. The terminal's
	// palette decides what each looks like.
	ColorANSI

	// ColorIndex is a 256-color index, 16-255: the 6x6x6 color cube
	// (16-231) and the gray ramp (232-255).
	ColorIndex

	// ColorRGB is an exact 24-bit color.
	ColorRGB
)

// Color is a terminal color. The zero value is [ColorNone].
type Color struct {
	// Kind is the kind of color.
	Kind ColorKind

	// N is the palette number for ColorANSI (0-15) and ColorIndex (16-255).
	N uint8

	// R, G and B are the channels for ColorRGB.
	R, G, B uint8
}

// ansiNames are the color names for ANSI colors 0-15, in palette order.
var ansiNames = [16]string{
	"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white",
	"bright-black", "bright-red", "bright-green", "bright-yellow",
	"bright-blue", "bright-magenta", "bright-cyan", "bright-white",
}

// ColorNames returns the 17 color names: the 16 ANSI color names, in
// palette order, followed by "default".
func ColorNames() []string {
	names := slices.Clone(ansiNames[:])
	return append(names, "default")
}

// NamedColor returns the color for name, which is one of [ColorNames]. The
// match is exact (lowercase). The bool is false if name isn't a color name.
func NamedColor(name string) (Color, bool) {
	if name == "default" {
		return Color{Kind: ColorDefault}, true
	}
	for i, n := range ansiNames {
		if n == name {
			return Color{Kind: ColorANSI, N: uint8(i)}, true
		}
	}
	return Color{}, false
}

// IndexColor returns the 256-color index color n. It panics if n is less
// than 16: indexes 0-15 duplicate the named colors.
func IndexColor(n uint8) Color {
	if n < 16 {
		panic(fmt.Sprintf("colorz: index color must be 16-255: %d", n))
	}
	return Color{Kind: ColorIndex, N: n}
}

// RGBColor returns the 24-bit color r, g, b.
func RGBColor(r, g, b uint8) Color {
	return Color{Kind: ColorRGB, R: r, G: g, B: b}
}

// ParseHex parses a "#rrggbb" color, case-insensitively. Other forms, such
// as "#rgb" or "#rrggbbaa", are rejected.
func ParseHex(s string) (Color, bool) {
	if len(s) != 7 || s[0] != '#' {
		return Color{}, false
	}
	v, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		return Color{}, false
	}
	return RGBColor(uint8(v>>16), uint8(v>>8), uint8(v)), true //nolint:gosec // masked by conversion
}

// IsZero returns true if c is ColorNone.
func (c Color) IsZero() bool {
	return c.Kind == ColorNone
}

// String returns c in theme file syntax: a color name, an index, or
// lowercase "#rrggbb". ColorNone is the empty string.
func (c Color) String() string {
	switch c.Kind {
	case ColorDefault:
		return "default"
	case ColorANSI:
		return ansiNames[c.N&15]
	case ColorIndex:
		return strconv.Itoa(int(c.N))
	case ColorRGB:
		return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
	case ColorNone:
		return ""
	default:
		return ""
	}
}

// sgr appends the SGR parameters for c, as foreground if fg is true, else
// as background.
func (c Color) sgr(params []string, fg bool) []string {
	base, bright, ext, deflt := 30, 90, "38", "39"
	if !fg {
		base, bright, ext, deflt = 40, 100, "48", "49"
	}

	switch c.Kind {
	case ColorDefault:
		return append(params, deflt)
	case ColorANSI:
		if c.N < 8 {
			return append(params, strconv.Itoa(base+int(c.N)))
		}
		return append(params, strconv.Itoa(bright+int(c.N)-8))
	case ColorIndex:
		return append(params, ext, "5", strconv.Itoa(int(c.N)))
	case ColorRGB:
		return append(params, ext, "2",
			strconv.Itoa(int(c.R)), strconv.Itoa(int(c.G)), strconv.Itoa(int(c.B)))
	case ColorNone:
		return params
	default:
		return params
	}
}

// Attr is a set of text attributes.
type Attr uint8

// The text attributes. Blink, conceal, double underline, the underline
// styles and overline are deliberately absent.
const (
	AttrBold Attr = 1 << iota
	AttrFaint
	AttrItalic
	AttrUnderline
	AttrReverse
	AttrStrikethrough
)

type attrInfo struct {
	name  string
	on    string
	reset string
	attr  Attr
}

// attrInfos lists the attributes in canonical order.
var attrInfos = []attrInfo{
	{attr: AttrBold, name: "bold", on: "1", reset: "22"},
	{attr: AttrFaint, name: "faint", on: "2", reset: "22"},
	{attr: AttrItalic, name: "italic", on: "3", reset: "23"},
	{attr: AttrUnderline, name: "underline", on: "4", reset: "24"},
	{attr: AttrReverse, name: "reverse", on: "7", reset: "27"},
	{attr: AttrStrikethrough, name: "strikethrough", on: "9", reset: "29"},
}

// AttrNames returns the attribute names, in canonical order.
func AttrNames() []string {
	names := make([]string, len(attrInfos))
	for i, ai := range attrInfos {
		names[i] = ai.name
	}
	return names
}

// NamedAttr returns the attribute for name, which is one of [AttrNames].
func NamedAttr(name string) (Attr, bool) {
	for _, ai := range attrInfos {
		if ai.name == name {
			return ai.attr, true
		}
	}
	return 0, false
}

// Names returns the names of the attributes in a, in canonical order.
func (a Attr) Names() []string {
	var names []string
	for _, ai := range attrInfos {
		if a&ai.attr != 0 {
			names = append(names, ai.name)
		}
	}
	return names
}

// Spec describes a style: foreground and background colors, and text
// attributes. The zero value is no styling, which writes zero bytes.
type Spec struct {
	Fg    Color
	Bg    Color
	Attrs Attr
}

// IsZero returns true if s applies no styling.
func (s Spec) IsZero() bool {
	return s.Fg.IsZero() && s.Bg.IsZero() && s.Attrs == 0
}

// String returns s in a compact, theme-like syntax, e.g.
// "fg:bright-blue bg:red attrs:bold,underline", or "{}" if s is zero.
func (s Spec) String() string {
	if s.IsZero() {
		return "{}"
	}
	var parts []string
	if !s.Fg.IsZero() {
		parts = append(parts, "fg:"+s.Fg.String())
	}
	if !s.Bg.IsZero() {
		parts = append(parts, "bg:"+s.Bg.String())
	}
	if s.Attrs != 0 {
		parts = append(parts, "attrs:"+strings.Join(s.Attrs.Names(), ","))
	}
	return strings.Join(parts, " ")
}

// Sequences returns the escape sequences that turn s on (prefix) and off
// (suffix). Each part of s is turned off with its own reset (39 foreground,
// 49 background, 22 bold and faint, 23 italic, and so on), not with a full
// reset, so an enclosing style keeps its other parts. Both are empty if s is
// zero.
func (s Spec) Sequences() (prefix, suffix []byte) {
	if s.IsZero() {
		return nil, nil
	}

	var on, off []string
	for _, ai := range attrInfos {
		if s.Attrs&ai.attr == 0 {
			continue
		}
		on = append(on, ai.on)
		if !slices.Contains(off, ai.reset) {
			off = append(off, ai.reset)
		}
	}
	if !s.Fg.IsZero() {
		on = s.Fg.sgr(on, true)
		off = append(off, "39")
	}
	if !s.Bg.IsZero() {
		on = s.Bg.sgr(on, false)
		off = append(off, "49")
	}

	prefix = []byte("\x1b[" + strings.Join(on, ";") + "m")
	suffix = []byte("\x1b[" + strings.Join(off, ";") + "m")
	return prefix, suffix
}

// Depth is a terminal's color depth.
type Depth uint8

const (
	// Depth16 is the 16 ANSI palette colors only.
	Depth16 Depth = iota

	// Depth256 adds the 256-color indexes.
	Depth256

	// DepthTrue is 24-bit truecolor.
	DepthTrue
)

// String returns "16", "256" or "truecolor".
func (d Depth) String() string {
	switch d {
	case Depth256:
		return "256"
	case DepthTrue:
		return "truecolor"
	case Depth16:
		return "16"
	default:
		return "16"
	}
}

// Requires returns the minimum depth needed to show s at all: Depth256 if s
// uses an index or RGB color (RGB can be downsampled), else Depth16.
func (s Spec) Requires() Depth {
	if s.Fg.Kind >= ColorIndex || s.Bg.Kind >= ColorIndex {
		return Depth256
	}
	return Depth16
}

// Fidelity returns the depth needed to show s exactly: DepthTrue if s uses
// an RGB color, Depth256 if it uses an index color, else Depth16.
func (s Spec) Fidelity() Depth {
	if s.Fg.Kind == ColorRGB || s.Bg.Kind == ColorRGB {
		return DepthTrue
	}
	return s.Requires()
}

// ForDepth returns s adapted to depth d. At Depth256, RGB colors are
// downsampled to the nearest 256-color index (see [Downsample256]). At
// Depth16, index and RGB colors are dropped: matching against an unknown
// 16-color palette is arbitrary, so callers fall back to a names-only theme
// instead, and this is only a guard against writing sequences the terminal
// can't parse.
func (s Spec) ForDepth(d Depth) Spec {
	adapt := func(c Color) Color {
		switch {
		case d == DepthTrue:
			return c
		case c.Kind == ColorRGB && d == Depth256:
			return IndexColor(Downsample256(c.R, c.G, c.B))
		case c.Kind >= ColorIndex && d == Depth16:
			return Color{}
		default:
			return c
		}
	}
	s.Fg = adapt(s.Fg)
	s.Bg = adapt(s.Bg)
	return s
}
