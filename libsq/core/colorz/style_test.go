package colorz

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func ansi(n uint8) Color { return Color{Kind: ColorANSI, N: n} }

func TestSpec_Sequences(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name       string
		spec       Spec
		wantPrefix string
		wantSuffix string
	}{
		{name: "zero", spec: Spec{}},
		{name: "fg", spec: Spec{Fg: ansi(4)}, wantPrefix: "\x1b[34m", wantSuffix: "\x1b[39m"},
		{name: "fg_bright", spec: Spec{Fg: ansi(12)}, wantPrefix: "\x1b[94m", wantSuffix: "\x1b[39m"},
		{name: "bg", spec: Spec{Bg: ansi(1)}, wantPrefix: "\x1b[41m", wantSuffix: "\x1b[49m"},
		{name: "bg_bright", spec: Spec{Bg: ansi(11)}, wantPrefix: "\x1b[103m", wantSuffix: "\x1b[49m"},
		{
			name:       "fg_default",
			spec:       Spec{Fg: Color{Kind: ColorDefault}},
			wantPrefix: "\x1b[39m", wantSuffix: "\x1b[39m",
		},
		{
			name:       "bg_default",
			spec:       Spec{Bg: Color{Kind: ColorDefault}},
			wantPrefix: "\x1b[49m", wantSuffix: "\x1b[49m",
		},
		{name: "index", spec: Spec{Fg: IndexColor(208)}, wantPrefix: "\x1b[38;5;208m", wantSuffix: "\x1b[39m"},
		{
			name:       "rgb",
			spec:       Spec{Fg: RGBColor(136, 192, 208), Bg: RGBColor(1, 2, 3)},
			wantPrefix: "\x1b[38;2;136;192;208;48;2;1;2;3m", wantSuffix: "\x1b[39;49m",
		},
		{
			name:       "bold_faint_share_reset",
			spec:       Spec{Attrs: AttrBold | AttrFaint},
			wantPrefix: "\x1b[1;2m", wantSuffix: "\x1b[22m",
		},
		{
			name:       "all_attrs",
			spec:       Spec{Attrs: AttrBold | AttrFaint | AttrItalic | AttrUnderline | AttrReverse | AttrStrikethrough},
			wantPrefix: "\x1b[1;2;3;4;7;9m", wantSuffix: "\x1b[22;23;24;27;29m",
		},
		{
			name:       "everything",
			spec:       Spec{Fg: ansi(15), Bg: ansi(1), Attrs: AttrBold},
			wantPrefix: "\x1b[1;97;41m", wantSuffix: "\x1b[22;39;49m",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			prefix, suffix := tc.spec.Sequences()
			require.Equal(t, tc.wantPrefix, string(prefix))
			require.Equal(t, tc.wantSuffix, string(suffix))
		})
	}
}

func TestSpec_String(t *testing.T) {
	t.Parallel()

	require.Equal(t, "{}", Spec{}.String())
	require.Equal(t, "fg:bright-blue bg:#0a0b0c attrs:bold,italic",
		Spec{Fg: ansi(12), Bg: RGBColor(10, 11, 12), Attrs: AttrItalic | AttrBold}.String())
	require.Equal(t, "fg:208", Spec{Fg: IndexColor(208)}.String())
	require.Equal(t, "fg:default", Spec{Fg: Color{Kind: ColorDefault}}.String())
}

func TestNamedColor(t *testing.T) {
	t.Parallel()

	names := ColorNames()
	require.Len(t, names, 17)
	for _, name := range names {
		c, ok := NamedColor(name)
		require.True(t, ok, name)
		require.Equal(t, name, c.String())
	}

	for _, bad := range []string{"", "Blue", "hi-blue", "brightblue", "FgBlue", "grey"} {
		_, ok := NamedColor(bad)
		require.False(t, ok, bad)
	}
}

func TestParseHex(t *testing.T) {
	t.Parallel()

	c, ok := ParseHex("#88C0d0")
	require.True(t, ok)
	require.Equal(t, RGBColor(0x88, 0xc0, 0xd0), c)
	require.Equal(t, "#88c0d0", c.String())

	for _, bad := range []string{"", "#", "88c0d0", "#88c", "#88c0d0ff", "#88c0dg", "#-8c0d0"} {
		_, ok = ParseHex(bad)
		require.False(t, ok, bad)
	}
}

func TestNamedAttr(t *testing.T) {
	t.Parallel()

	for _, name := range AttrNames() {
		a, ok := NamedAttr(name)
		require.True(t, ok)
		require.Equal(t, []string{name}, a.Names())
	}
	_, ok := NamedAttr("blink")
	require.False(t, ok)
}

func TestStyle(t *testing.T) {
	t.Parallel()

	s := NewStyle(Spec{Fg: ansi(2), Attrs: AttrBold})
	require.True(t, s.IsEnabled())
	require.True(t, s.HasEffect())
	require.Equal(t, "\x1b[1;32mhi\x1b[22;39m", s.Sprint("hi"))
	require.Equal(t, "\x1b[1;32mn=1\x1b[22;39m", s.Sprintf("n=%d", 1))
	require.Equal(t, "\x1b[1;32ma b\x1b[22;39m\n", s.Sprintln("a", "b"))
	require.Equal(t, "\x1b[1;32mx\x1b[22;39m", s.SprintFunc()("x"))

	// Empty text is never wrapped.
	require.Empty(t, s.Sprint(""))
	require.Equal(t, "\n", s.Sprintln())

	buf := &bytes.Buffer{}
	_, err := s.Fprint(buf, "a")
	require.NoError(t, err)
	_, err = s.Fprintf(buf, "%s", "b")
	require.NoError(t, err)
	_, err = s.Fprintln(buf, "c")
	require.NoError(t, err)
	s.FprintFunc()(buf, "d")
	require.Equal(t,
		"\x1b[1;32ma\x1b[22;39m\x1b[1;32mb\x1b[22;39m\x1b[1;32mc\x1b[22;39m\n\x1b[1;32md\x1b[22;39m",
		buf.String())

	clone := s.Clone()
	require.True(t, clone.Equal(s))
	clone.DisableColor()
	require.False(t, clone.HasEffect())
	require.Equal(t, "hi", clone.Sprint("hi"))
	require.Empty(t, clone.Seqs().Prefix)
	require.Equal(t, "\x1b[1;32m", string(clone.RawSeqs().Prefix))
	require.True(t, s.HasEffect(), "disabling a clone must not affect the original")

	clone.EnableColor()
	require.True(t, clone.HasEffect())
}

func TestStyle_zeroWritesNothing(t *testing.T) {
	t.Parallel()

	for _, s := range []*Style{nil, Plain(), NewStyle(Spec{})} {
		require.False(t, s.HasEffect())
		require.Equal(t, "hi", s.Sprint("hi"))
		require.Equal(t, "hi\n", s.Sprintln("hi"))
		require.Equal(t, Seqs{}, s.Seqs())
		require.Equal(t, Seqs{}, s.RawSeqs())
		buf := &bytes.Buffer{}
		_, err := NewPrinter(s).Fragment(buf, []byte("hi"))
		require.NoError(t, err)
		require.Equal(t, "hi", buf.String())
	}

	var nilStyle *Style
	require.Nil(t, nilStyle.Clone())
	require.True(t, nilStyle.Equal(Plain()))
	require.False(t, nilStyle.IsEnabled())
	nilStyle.EnableColor()  // no panic
	nilStyle.DisableColor() // no panic
}

func TestSpec_ForDepth(t *testing.T) {
	t.Parallel()

	spec := Spec{Fg: RGBColor(255, 0, 0), Bg: IndexColor(208), Attrs: AttrBold}
	require.Equal(t, spec, spec.ForDepth(DepthTrue))
	require.Equal(t, Spec{Fg: IndexColor(196), Bg: IndexColor(208), Attrs: AttrBold}, spec.ForDepth(Depth256))
	require.Equal(t, Spec{Attrs: AttrBold}, spec.ForDepth(Depth16))

	named := Spec{Fg: ansi(4), Bg: Color{Kind: ColorDefault}}
	for _, d := range []Depth{Depth16, Depth256, DepthTrue} {
		require.Equal(t, named, named.ForDepth(d))
	}

	require.Equal(t, Depth16, named.Requires())
	require.Equal(t, Depth16, named.Fidelity())
	require.Equal(t, Depth256, spec.Requires())
	require.Equal(t, DepthTrue, spec.Fidelity())
	require.Equal(t, Depth256, Spec{Fg: IndexColor(16)}.Fidelity())
}

func TestDownsample256(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		hex  string
		want uint8
	}{
		{"#ff0000", 196},
		{"#00ff00", 46},
		{"#0000ff", 21},
		{"#ffffff", 231},
		{"#000000", 16},
		{"#5f87af", 67},  // exact cube entry
		{"#808080", 244}, // exact gray ramp entry
		{"#2e3440", 236}, // nord0: a slightly blue near-gray goes to the gray ramp
	}

	for _, tc := range testCases {
		t.Run(tc.hex, func(t *testing.T) {
			t.Parallel()
			c, ok := ParseHex(tc.hex)
			require.True(t, ok)
			got := Downsample256(c.R, c.G, c.B)
			require.Equal(t, tc.want, got)
			require.GreaterOrEqual(t, got, uint8(16))
		})
	}
}
