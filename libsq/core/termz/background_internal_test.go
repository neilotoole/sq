package termz

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/colorz"
)

func TestParseOSC11(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		reply   string
		wantOK  bool
		r, g, b float64
	}{
		{reply: "\x1b]11;rgb:ffff/ffff/ffff\x07", wantOK: true, r: 1, g: 1, b: 1},
		{reply: "\x1b]11;rgb:0000/0000/0000\x1b\\", wantOK: true},
		{reply: "\x1b]11;rgb:ff/80/00\x07", wantOK: true, r: 1, g: 128.0 / 255, b: 0},
		{reply: "\x1b]11;rgb:f/8/0\x07", wantOK: true, r: 1, g: 8.0 / 15, b: 0},
		{reply: "\x1b]11;rgb:fff/000/fff\x07", wantOK: true, r: 1, g: 0, b: 1},
		{reply: "\x1b]11;rgba:ffff/ffff/ffff/0000\x07", wantOK: true, r: 1, g: 1, b: 1},
		{reply: "\x1b]11;rgb:ffff/ffff\x07"},
		{reply: "\x1b]11;rgb:fffff/ffff/ffff\x07"},
		{reply: "\x1b]11;rgb:gggg/ffff/ffff\x07"},
		{reply: "\x1b]11;#ffffff\x07"},
		{reply: "\x1b]11;rgb://\x07"},
	}

	for _, tc := range testCases {
		r, g, b, ok := parseOSC11(tc.reply)
		require.Equal(t, tc.wantOK, ok, "%q", tc.reply)
		if ok {
			require.InDelta(t, tc.r, r, 0.001, "%q", tc.reply)
			require.InDelta(t, tc.g, g, 0.001, "%q", tc.reply)
			require.InDelta(t, tc.b, b, 0.001, "%q", tc.reply)
		}
	}
}

func TestLightness(t *testing.T) {
	t.Parallel()

	require.InDelta(t, 100, lightness(1, 1, 1), 0.01)
	require.InDelta(t, 0, lightness(0, 0, 0), 0.01)
	// Grays #767676 and #777777 bracket the L* 50 threshold.
	require.Less(t, lightness(0x76/255.0, 0x76/255.0, 0x76/255.0), 50.0)
	require.Greater(t, lightness(0x77/255.0, 0x77/255.0, 0x77/255.0), 50.0)
	// Solarized Light base3 is light; Nord's background is dark.
	require.Greater(t, lightness(0xfd/255.0, 0xf6/255.0, 0xe3/255.0), 50.0)
	require.Less(t, lightness(0x2e/255.0, 0x34/255.0, 0x40/255.0), 50.0)
}

func TestParseCOLORFGBG(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		v      string
		light  bool
		wantOK bool
	}{
		{v: "15;0", light: false, wantOK: true},
		{v: "0;15", light: true, wantOK: true},
		{v: "0;default;15", light: true, wantOK: true},
		{v: "7;8", light: false, wantOK: true},
		{v: "0;7", light: true, wantOK: true},
		{v: "15;6", light: false, wantOK: true},
		{v: ""},
		{v: "15;default"},
		{v: "15;16"},
	}
	for _, tc := range testCases {
		light, ok := parseCOLORFGBG(tc.v)
		require.Equal(t, tc.wantOK, ok, tc.v)
		require.Equal(t, tc.light, light, tc.v)
	}

	require.Equal(t, Background{Method: "default"}, FallbackBackground(func(string) string { return "" }))
	bg := FallbackBackground(func(k string) string {
		if k == "COLORFGBG" {
			return "0;15"
		}
		return ""
	})
	require.Equal(t, "colorfgbg", bg.Method)
	require.True(t, bg.Light)
}

// fakeTTY is a terminal that replies with chunks, each after a delay.
type fakeTTY struct {
	written []byte
	chunks  []fakeChunk
	err     error
}

type fakeChunk struct {
	data  string
	delay time.Duration
}

func (f *fakeTTY) Write(p []byte) (int, error) {
	f.written = append(f.written, p...)
	return len(p), nil
}

func (f *fakeTTY) ReadUntil(p []byte, deadline time.Time) (int, error) {
	if f.err != nil {
		// Like a raw read(2) failure, report -1 bytes.
		return -1, f.err
	}
	if len(f.chunks) == 0 {
		time.Sleep(time.Until(deadline))
		return 0, nil
	}
	c := f.chunks[0]
	if time.Now().Add(c.delay).After(deadline) {
		time.Sleep(time.Until(deadline))
		return 0, nil
	}
	time.Sleep(c.delay)
	f.chunks = f.chunks[1:]
	return copy(p, c.data), nil
}

func TestQueryBackground(t *testing.T) {
	t.Parallel()

	const (
		white = "\x1b]11;rgb:ffff/ffff/ffff\x07"
		black = "\x1b]11;rgb:0000/0000/0000\x1b\\"
		slate = "\x1b]11;rgb:2828/2c2c/3434\x07"
		da1   = "\x1b[?62;22c"
	)
	colorWhite, colorBlack := colorz.RGBColor(255, 255, 255), colorz.RGBColor(0, 0, 0)

	testCases := []struct {
		name         string
		chunks       []fakeChunk
		err          error
		wantColor    colorz.Color
		wantLight    bool
		wantTimedOut bool
		wantErr      bool
		wantIntr     byte
		maxLatency   time.Duration
	}{
		{name: "light", chunks: []fakeChunk{{data: white + da1}}, wantLight: true, wantColor: colorWhite},
		{name: "dark_st", chunks: []fakeChunk{{data: black + da1}}, wantColor: colorBlack},
		{name: "dark_color", chunks: []fakeChunk{{data: slate + da1}}, wantColor: colorz.RGBColor(0x28, 0x2c, 0x34)},
		{
			name: "split_chunks", chunks: []fakeChunk{{data: white[:6]}, {data: white[6:]}, {data: da1}},
			wantLight: true, wantColor: colorWhite,
		},
		{
			name: "da1_first_means_unsupported", chunks: []fakeChunk{{data: da1}}, wantErr: true,
			maxLatency: 100 * time.Millisecond,
		},
		{name: "osc_without_da1", chunks: []fakeChunk{{data: white}}, wantLight: true, wantColor: colorWhite},
		{name: "partial_reply", chunks: []fakeChunk{{data: "\x1b]11;rgb:ff"}}, wantErr: true},
		{name: "malformed", chunks: []fakeChunk{{data: "\x1b]11;nope\x07" + da1}}, wantErr: true},
		{name: "timeout", wantTimedOut: true},
		{name: "late_reply", chunks: []fakeChunk{{data: white + da1, delay: time.Second}}, wantTimedOut: true},
		{name: "ctrl_c", chunks: []fakeChunk{{data: "\x03"}}, wantIntr: 0x03},
		{name: "ctrl_z", chunks: []fakeChunk{{data: "\x1a"}}, wantIntr: 0x1a},
		{name: "ctrl_backslash", chunks: []fakeChunk{{data: "\x1c"}}, wantIntr: 0x1c},
		{name: "read_error", err: errors.New("boom"), wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tty := &fakeTTY{chunks: tc.chunks, err: tc.err}
			bg, intr := queryBackground(tty, time.Now().Add(200*time.Millisecond))
			require.Equal(t, backgroundQuery, string(tty.written))
			require.Equal(t, tc.wantIntr, intr)
			if intr != 0 {
				return
			}
			require.Equal(t, tc.wantTimedOut, bg.TimedOut)
			require.Equal(t, tc.wantErr, bg.Err != nil, bg.Err)
			require.Equal(t, tc.wantLight, bg.Light)
			require.Equal(t, tc.wantColor, bg.Color)
			if tc.maxLatency > 0 {
				require.Less(t, bg.Latency, tc.maxLatency)
			}
		})
	}
}
