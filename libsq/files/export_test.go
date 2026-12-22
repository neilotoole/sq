package files

import "time"

// SetSweepTimeout sets the time budget of the cache sweep that fs.Close
// runs. Tests that assert the sweep's effects set a long budget, so that a
// slow machine doesn't skip the sweep. See #2126.
func SetSweepTimeout(fs *Files, d time.Duration) {
	fs.sweepTimeout = d
}

// SweepTimeout returns the time budget of the cache sweep that fs.Close
// runs.
func SweepTimeout(fs *Files) time.Duration {
	return fs.sweepTimeout
}
