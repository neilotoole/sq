package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Reports stay outside the candidate and never contribute to revision allocation
// or archive contents. Verification checks that they can be generated in memory.
type releaseReports struct {
	text, markdown, inspect string
}

func releaseInput(version string, files collection) (diffInput, error) {
	in := diffInput{label: version, files: files}
	if err := in.validate(); err != nil {
		return in, err
	}
	if in.revision == "dev" {
		return in, errz.Errorf("%s has no release revision", version)
	}
	in.base = production + publicSchema + in.revision + "/"
	return in, nil
}

func (h history) reports(version string, files collection) (releaseReports, error) {
	var reports releaseReports
	baseline, _, _, err := h.prior(version)
	if err != nil {
		return reports, err
	}
	after, err := releaseInput(version, files)
	if err != nil {
		return reports, err
	}
	if baseline == "" {
		msg := fmt.Sprintf("First JSON Schema collection for %s (%s). No previous release to compare.\n",
			version, after.revision)
		return releaseReports{text: msg, markdown: msg, inspect: msg}, nil
	}

	// The highest tag can be unpublished, and a patch can reuse an earlier
	// revision. Always name the most recent published release being compared.
	before, err := releaseInput(baseline, h[baseline].files)
	if err != nil {
		return reports, err
	}
	all, err := compareCollections(before, after, "")
	if err != nil {
		return reports, err
	}
	inspect, err := compareCollections(before, after, "inspect")
	if err != nil {
		return reports, err
	}
	reports.markdown = all.markdown()
	reports.inspect = inspect.markdown()
	if before.revision == after.revision {
		reports.text = fmt.Sprintf("%s Reusing %s.\n", all.summary(), after.revision)
	} else {
		reports.text = all.text()
	}
	return reports, nil
}

// Replace both files even when there are no changes, so rerunning preparation
// never leaves an earlier comparison next to a new archive.
func (r releaseReports) write(root string) error {
	dir := filepath.Join(root, "dist-jsonschema")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return errz.Err(err)
	}
	for _, doc := range []struct{ name, body string }{
		{"comparison.md", r.markdown},
		{"comparison-inspect.md", r.inspect},
	} {
		path := filepath.Join(dir, doc.name)
		if err := os.WriteFile(path, []byte(doc.body), 0o644); err != nil { //nolint:gosec // Public schema data.
			return errz.Err(err)
		}
	}
	return nil
}
