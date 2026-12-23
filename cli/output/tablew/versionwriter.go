package tablew

import (
	"fmt"
	"io"
	"time"

	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/hostinfo"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
)

var _ output.VersionWriter = (*versionWriter)(nil)

// versionWriter implements output.VersionWriter for text.
type versionWriter struct {
	out io.Writer
	pr  *output.Printing
}

// NewVersionWriter returns a new output.VersionWriter instance
// that outputs version info in text.
func NewVersionWriter(out io.Writer, pr *output.Printing) output.VersionWriter {
	pr = pr.Scoped(theme.ScopeTable)
	return &versionWriter{out: out, pr: pr}
}

// Version implements output.VersionWriter.
func (w *versionWriter) Version(bi buildinfo.Info, ui output.UpdateInfo, hi hostinfo.Info) error {
	var newerAvailable bool

	latestVersion := ui.Latest
	if latestVersion != "" {
		newerAvailable = semver.Compare(latestVersion, bi.Version) > 0
	}

	if !w.pr.Verbose {
		fmt.Fprintf(w.out, "sq %s", bi.Version)

		if newerAvailable {
			fmt.Fprint(w.out, "    ")
			w.pr.Muted.Fprint(w.out, "Update available: "+latestVersion)
		}

		fmt.Fprintln(w.out)
		return nil
	}

	fmt.Fprintf(w.out, "sq %s\n", bi.Version)

	w.labeled("Version:               ", bi.Version)

	if bi.Commit != "" {
		w.labeled("Commit:                ", "#"+bi.Commit)
	}

	if !bi.Timestamp.IsZero() {
		w.labeled("Timestamp:             ", w.pr.FormatDatetime(bi.Timestamp))
	}

	w.pr.Label.Fprint(w.out, "Latest version:        ")
	switch {
	case latestVersion == "" && ui.Off != "":
		w.pr.Muted.Fprintln(w.out, "unknown")
	case latestVersion == "":
		w.pr.Error.Fprintf(w.out, "unknown\n")
	case newerAvailable:
		w.pr.UpdateAvailable.Fprintln(w.out, latestVersion+" available")
	default:
		w.pr.Muted.Fprintln(w.out, latestVersion)
	}

	if newerAvailable && ui.Hint != "" {
		w.labeled("Upgrade:               ", ui.Hint)
	}

	updateCheck := "on"
	if ui.Off != "" {
		updateCheck = "off (" + ui.Off + ")"
	}
	w.labeled("Update check:          ", updateCheck)

	w.labeled("JSON Schema revision:  ", bi.JSONSchema.Revision)
	w.labeled("JSON Schema catalog:   ", bi.JSONSchema.Catalog)

	w.labeled("Host:                  ", fmt.Sprintf("%s %s | %s %s | %s %s",
		hi.Platform, hi.Arch, hi.Kernel, hi.KernelVersion, hi.Variant, hi.VariantVersion))

	// Follow GNU standards (mostly)
	// https://www.gnu.org/prep/standards/html_node/_002d_002dversion.html#g_t_002d_002dversion
	copyrightYear := bi.Timestamp.Year()
	if bi.Timestamp.IsZero() {
		copyrightYear = time.Now().Year()
	}

	w.labeled("MIT License:           ", "https://opensource.org/license/mit")
	w.labeled("Website:               ", "https://sq.io")
	w.labeled("Source code:           ", "https://github.com/neilotoole/sq")
	w.labeled("Notice:                ", fmt.Sprintf("Copyright (c) %d The sq authors", copyrightYear))

	return nil
}

// labeled prints a line of label (styled as a label) followed by value
// (styled as muted).
func (w *versionWriter) labeled(label, value string) {
	w.pr.Label.Fprint(w.out, label)
	w.pr.Muted.Fprintln(w.out, value)
}
