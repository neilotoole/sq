package yamlw

import (
	"io"

	"github.com/goccy/go-yaml/printer"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/hostinfo"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
)

var _ output.VersionWriter = (*versionWriter)(nil)

// versionWriter implements output.VersionWriter for JSON.
type versionWriter struct {
	p   *printer.Printer
	out io.Writer
	pr  *output.Printing
}

// NewVersionWriter returns a new output.VersionWriter instance
// that outputs version info in JSON.
func NewVersionWriter(out io.Writer, pr *output.Printing) output.VersionWriter {
	pr = pr.Scoped(theme.ScopeYAML)
	return &versionWriter{p: newPrinter(pr), out: out, pr: pr}
}

// Version implements output.VersionWriter.
func (w *versionWriter) Version(bi buildinfo.Info, ui output.UpdateInfo, hi hostinfo.Info) error {
	type cliBuildInfo struct {
		Version       string               `json:"version" yaml:"version"`
		Commit        string               `json:"commit,omitempty" yaml:"commit,omitempty"`
		Timestamp     string               `json:"timestamp,omitempty" yaml:"timestamp,omitempty"`
		LatestVersion *string              `json:"latest_version" yaml:"latest_version"`
		JSONSchema    buildinfo.JSONSchema `json:"jsonschema" yaml:"jsonschema"`
		Host          hostinfo.Info        `json:"host" yaml:"host"`
	}

	cbi := cliBuildInfo{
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

	return writeYAML(w.out, w.p, cbi)
}
