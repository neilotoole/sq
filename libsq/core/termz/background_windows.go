package termz

import (
	"os"
	"time"
)

// DetectBackground on Windows doesn't query the terminal (decision 65 of
// the theme design): receiving the reply needs ENABLE_VIRTUAL_TERMINAL_INPUT,
// and a blocking console read ignores timeouts, so a bug would hang every
// command. It uses COLORFGBG, else dark.
func DetectBackground(time.Duration) Background {
	bg := FallbackBackground(os.Getenv)
	bg.Skipped = "not supported on Windows"
	return bg
}
