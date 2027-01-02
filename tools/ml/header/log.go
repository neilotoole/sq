package main

import (
	"fmt"
	"io"

	"github.com/neilotoole/sq/libsq/core/termz"
)

// The colors of scripts/log.bash, so that these tools look like the make targets that run them.
const (
	red    = "\x1b[91m"
	green  = "\x1b[92m"
	yellow = "\x1b[93m"
	blue   = "\x1b[94m"
	white  = "\x1b[97m"
	dim    = "\x1b[2m"
	reset  = "\x1b[0m"
)

// indent is the space before each line under the title that a make target prints.
const indent = "   "

// paint returns s in the color, or as it is if on is false.
func paint(on bool, color, s string) string {
	if !on {
		return s
	}
	return color + s + reset
}

// logSuccess, logWarning and logError print a line as log_indent does with
// log_success, log_warning and log_error of log.bash. Detail is dim, and may be
// blank.
func logSuccess(w io.Writer, msg, detail string) { logLine(w, green, "✔", msg, detail) }

func logWarning(w io.Writer, msg, detail string) { logLine(w, yellow, "▲", msg, detail) }

func logError(w io.Writer, msg string) { logLine(w, red, "🅇", msg, "") }

func logLine(w io.Writer, color, symbol, msg, detail string) {
	on := termz.IsColorTerminal(w)
	if detail != "" {
		detail = "  " + paint(on, dim, detail)
	}
	fmt.Fprintf(w, "%s%s  %s%s\n", indent, paint(on, color, symbol), paint(on, dim+color, msg), detail)
}
