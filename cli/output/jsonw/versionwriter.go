package jsonw

import (
	"io"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/hostinfo"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
)

var _ output.VersionWriter = (*versionWriter)(nil)

// versionWriter implements output.VersionWriter for JSON.
type versionWriter struct {
	out io.Writer
	pr  *output.Printing
}

// NewVersionWriter returns a new output.VersionWriter instance
// that outputs version info in JSON.
func NewVersionWriter(out io.Writer, pr *output.Printing) output.VersionWriter {
	pr = pr.Scoped(theme.ScopeJSON)
	return &versionWriter{out: out, pr: pr}
}

// VersionInfo is the JSON representation of sq version.
type VersionInfo struct {
	// Version identifies the installed build.
	Version string `json:"version"`
	// Commit identifies the source revision, when known.
	Commit string `json:"commit,omitempty"`
	// Timestamp is the formatted build time, when known.
	Timestamp string `json:"timestamp,omitempty"`
	// LatestVersion is the latest release if --check is set. Otherwise, it's null.
	LatestVersion *string `json:"latest_version"`
	// JSONSchema identifies this build's output schemas.
	JSONSchema buildinfo.JSONSchema `json:"jsonschema"`
	// Host describes the operating system and architecture.
	Host hostinfo.Info `json:"host"`
}

// Version implements output.VersionWriter.
func (w *versionWriter) Version(bi buildinfo.Info, ui output.UpdateInfo, hi hostinfo.Info) error {
	cbi := VersionInfo{
		Version:    bi.Version,
		Commit:     bi.Commit,
		JSONSchema: bi.JSONSchema,
		Host:       hi,
	}

	if ui.Latest != "" {
		cbi.LatestVersion = &ui.Latest
	}

	if !bi.Timestamp.IsZero() {
		cbi.Timestamp = w.pr.FormatDatetime(bi.Timestamp)
	}

	return writeJSON(w.out, w.pr, cbi)
}
