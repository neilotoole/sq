package termz

import (
	"io"
	"os"
	"strings"
)

type monochromeWriter struct{ io.Writer }

// WithoutColor wraps w so [IsColorTerminal] returns false even with FORCE_COLOR
// set. It passes writes through unchanged, including binary data.
func WithoutColor(w io.Writer) io.Writer {
	return monochromeWriter{w}
}

// IsColorTerminal reports whether w supports color. Unless wrapped by
// [WithoutColor], it respects [NO_COLOR], [FORCE_COLOR] and TERM=dumb.
//
// [NO_COLOR]: https://no-color.org/
// [FORCE_COLOR]: https://force-color.org/
func IsColorTerminal(w io.Writer) bool {
	if _, ok := w.(monochromeWriter); ok {
		return false
	}
	if enabled, ok := colorEnvOverride(); ok {
		return enabled
	}
	f, ok := w.(*os.File)
	return ok && isColorTerminal(f)
}

// colorEnvOverride reports an explicit color preference derived from the
// NO_COLOR, FORCE_COLOR, and TERM environment variables. The returned ok is
// false when no environment variable forces a decision, in which case the
// caller should fall back to terminal detection.
//
// Precedence follows the de-facto convention: NO_COLOR (any non-empty value)
// disables color and takes precedence over everything; FORCE_COLOR enables
// color, except when its value is "0" or "false", which disables it; TERM=dumb
// disables color.
//
// One deliberate divergence from supports-color: an empty-but-present
// FORCE_COLOR= is treated as unset (fall through to terminal detection) rather
// than "force on". Go cannot cheaply tell an empty value from an unset one, and
// an inherited empty FORCE_COLOR= is far more likely accidental than an
// intentional request to force color, so the safer reading is "no preference".
//
// [NO_COLOR]: https://no-color.org/
// [FORCE_COLOR]: https://force-color.org/
func colorEnvOverride() (enabled, ok bool) {
	if os.Getenv("NO_COLOR") != "" {
		return false, true
	}

	if v := os.Getenv("FORCE_COLOR"); v != "" {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "0", "false":
			// FORCE_COLOR=0 (or "false") disables color, as in the npm package
			// supports-color (https://github.com/chalk/supports-color).
			// force-color.org says that any non-empty value forces color, but
			// someone who sets FORCE_COLOR=0 means color to be off.
			return false, true
		default:
			return true, true
		}
	}

	if os.Getenv("TERM") == "dumb" {
		return false, true
	}

	return false, false
}
