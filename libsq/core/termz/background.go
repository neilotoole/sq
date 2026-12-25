package termz

import (
	"bytes"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/neilotoole/sq/libsq/core/colorz"
)

// BackgroundTimeout is how long background detection waits for the
// terminal to reply. It's one deadline for the whole exchange. Shorter risks
// a late reply landing in the user's prompt after sq exits; longer makes
// every command slow where it fires.
const BackgroundTimeout = time.Second

// Background describes the result of terminal background detection.
type Background struct {
	// Err is the error from the query, if it failed. A timeout is reported
	// via TimedOut, not Err.
	Err error

	// Method is how the background was determined: "osc11" (the terminal
	// replied to the query), "colorfgbg" (the COLORFGBG envar), or "default"
	// (dark, when nothing else applies).
	Method string

	// Reply is the terminal's raw reply to the OSC 11 query, if any.
	Reply string

	// Skipped, if non-empty, is why the terminal wasn't queried.
	Skipped string

	// Lightness is the background's perceived lightness (CIE L*, 0-100), when
	// known from the reply.
	Lightness float64

	// Latency is how long the query took.
	Latency time.Duration

	// Color is the background color, when known from the reply. Otherwise it's
	// the zero Color.
	Color colorz.Color

	// Light is true for a light background, false for dark.
	Light bool

	// TimedOut is true if the terminal didn't reply before the deadline.
	TimedOut bool
}

// errInterrupted is returned by the query when the user pressed Ctrl-C,
// Ctrl-Z or Ctrl-\ during it. The caller re-raises the signal.
var errInterrupted = errors.New("interrupted")

// FallbackBackground returns the background from the COLORFGBG envar (set
// by rxvt, Konsole and iTerm2), else dark. getenv is typically os.Getenv.
func FallbackBackground(getenv func(string) string) Background {
	if light, ok := parseCOLORFGBG(getenv("COLORFGBG")); ok {
		return Background{Method: "colorfgbg", Light: light}
	}
	return Background{Method: "default"}
}

// parseCOLORFGBG parses a COLORFGBG value such as "15;0" or "0;default;15".
// The last field is the background's palette index: 0-6 or 8 mean dark, as
// in Vim. It returns false if the value is unusable.
func parseCOLORFGBG(v string) (light, ok bool) {
	if v == "" {
		return false, false
	}
	fields := strings.Split(v, ";")
	n, err := strconv.Atoi(fields[len(fields)-1])
	if err != nil || n < 0 || n > 15 {
		return false, false
	}
	dark := (n >= 0 && n <= 6) || n == 8
	return !dark, true
}

// backgroundQuery is OSC 11 (query the background color) followed by DA1
// (primary device attributes). Terminals answer in order, and nearly every
// terminal answers DA1, so a DA1 reply arriving first means the terminal
// doesn't support OSC 11, with no timeout to wait out.
const backgroundQuery = "\x1b]11;?\x07\x1b[c"

// replyState is the parse state of the terminal's replies.
type replyState struct {
	// osc is the complete OSC 11 reply, if received.
	osc string

	// da1 is true once the DA1 reply has been received.
	da1 bool

	// interrupt is the control byte (Ctrl-C, Ctrl-Z or Ctrl-\) if the user
	// pressed one.
	interrupt byte
}

// scanReplies scans buf, the bytes read from the terminal so far, for the
// OSC 11 and DA1 replies and for interrupt keys.
func scanReplies(buf []byte) replyState {
	var st replyState
	for i := 0; i < len(buf); i++ {
		switch buf[i] {
		case 0x03, 0x1a, 0x1c: // Ctrl-C, Ctrl-Z, Ctrl-\.
			st.interrupt = buf[i]
			return st
		case 0x1b:
			rest := buf[i:]
			switch {
			case bytes.HasPrefix(rest, []byte("\x1b]11;")):
				end, termLen := oscEnd(rest)
				if end < 0 {
					return st // Incomplete.
				}
				st.osc = string(rest[:end+termLen])
				i += end + termLen - 1
			case bytes.HasPrefix(rest, []byte("\x1b[?")):
				// DA1 reply: ESC [ ? params c.
				j := bytes.IndexByte(rest, 'c')
				if j < 0 {
					return st // Incomplete.
				}
				st.da1 = true
				return st
			}
		}
	}
	return st
}

// oscEnd returns the index of the terminator of the OSC sequence at the
// start of b (BEL, or ST: ESC \), and the terminator's length. It returns
// -1 if there's no terminator yet.
func oscEnd(b []byte) (idx, termLen int) {
	for i := 1; i < len(b); i++ {
		switch {
		case b[i] == 0x07:
			return i, 1
		case b[i] == 0x1b && i+1 < len(b) && b[i+1] == '\\':
			return i, 2
		}
	}
	return -1, 0
}

// parseOSC11 parses an OSC 11 reply such as "\x1b]11;rgb:ffff/ffff/ffff\x07"
// into the color's channels, each 0-1. Each channel has 1 to 4 hex digits.
// An rgba: reply (from urxvt) is accepted, with the alpha ignored.
func parseOSC11(reply string) (r, g, b float64, ok bool) {
	s := strings.TrimPrefix(reply, "\x1b]11;")
	s = strings.TrimSuffix(strings.TrimSuffix(s, "\x07"), "\x1b\\")

	var fields []string
	switch {
	case strings.HasPrefix(s, "rgb:"):
		fields = strings.Split(strings.TrimPrefix(s, "rgb:"), "/")
		if len(fields) != 3 {
			return 0, 0, 0, false
		}
	case strings.HasPrefix(s, "rgba:"):
		fields = strings.Split(strings.TrimPrefix(s, "rgba:"), "/")
		if len(fields) != 4 {
			return 0, 0, 0, false
		}
		fields = fields[:3]
	default:
		return 0, 0, 0, false
	}

	var ch [3]float64
	for i, f := range fields {
		if len(f) < 1 || len(f) > 4 {
			return 0, 0, 0, false
		}
		v, err := strconv.ParseUint(f, 16, 16)
		if err != nil {
			return 0, 0, 0, false
		}
		ch[i] = float64(v) / float64(uint64(1)<<(4*len(f))-1)
	}
	return ch[0], ch[1], ch[2], true
}

// lightness returns the perceived lightness (CIE L*, 0-100) of the sRGB
// color r, g, b (each 0-1).
func lightness(r, g, b float64) float64 {
	lin := func(c float64) float64 {
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	y := 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
	if y <= 216.0/24389 {
		return y * 24389 / 27
	}
	return 116*math.Cbrt(y) - 16
}

// ttyIO is the terminal, as used by the background query: writes, and reads
// that wait no longer than a deadline. It's implemented by the real terminal
// (on Unix) and by fakes in tests.
type ttyIO interface {
	Write(p []byte) (int, error)

	// ReadUntil waits for input until deadline, and returns what's
	// available. It returns no bytes and no error at the deadline.
	ReadUntil(p []byte, deadline time.Time) (int, error)
}

// queryBackground writes the query to tty and reads the replies until the
// DA1 reply arrives or the deadline passes. A complete OSC 11 reply counts
// even if the DA1 reply never arrives; a partial or malformed reply is a
// failure; no reply at all is a timeout.
func queryBackground(tty ttyIO, deadline time.Time) (bg Background, interrupt byte) {
	start := time.Now()
	bg.Method = "osc11"
	defer func() { bg.Latency = time.Since(start) }()

	if _, err := tty.Write([]byte(backgroundQuery)); err != nil {
		bg.Err = err
		return bg, 0
	}

	var (
		buf  []byte
		st   replyState
		read = make([]byte, 256)
	)
	for {
		n, err := tty.ReadUntil(read, deadline)
		if n > 0 {
			buf = append(buf, read[:n]...)
		}
		st = scanReplies(buf)
		if st.interrupt != 0 {
			return bg, st.interrupt
		}
		if err != nil {
			bg.Err = err
			return bg, 0
		}
		if st.da1 || (n == 0 && !time.Now().Before(deadline)) {
			break
		}
	}

	bg.Reply = st.osc
	switch {
	case st.osc != "":
		r, g, b, ok := parseOSC11(st.osc)
		if !ok {
			bg.Err = errors.New("malformed reply")
			return bg, 0
		}
		to8Bits := func(ch float64) uint8 { return uint8(math.Round(ch * 255)) }
		bg.Color = colorz.RGBColor(to8Bits(r), to8Bits(g), to8Bits(b))
		bg.Lightness = lightness(r, g, b)
		bg.Light = bg.Lightness >= 50
	case st.da1:
		bg.Err = errors.New("terminal doesn't support the background query")
	case len(buf) > 0:
		bg.Reply = string(buf)
		bg.Err = errors.New("partial reply")
	default:
		bg.TimedOut = true
	}
	return bg, 0
}
