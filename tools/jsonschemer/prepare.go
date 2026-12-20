package main

import (
	"bytes"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/libsq/core/errz"
)

type candidate struct {
	files     collection
	inventory manifest
	archive   []byte
}

// plan computes the exact expected checkout in memory, shared by prepare and verify.
// Generate with the baseline identity to compare all bytes except the revision label.
func (h history) plan(root, version, supersede string, current manifest) (candidate, error) {
	var result candidate
	if !versionOK(version) || semver.Compare(version, predecessor) <= 0 {
		return result, errz.Errorf("invalid release %q", version)
	}
	baseline, highest, next, err := h.prior(version)
	if err != nil {
		return result, err
	}
	frozen, taggedAlready := h[version]
	// Only the newest tag can be retried. Published releases remain verifiable.
	if !frozen.published {
		for tag := range h {
			if semver.Compare(tag, version) > 0 {
				return result, errz.Errorf("release %s precedes %s", version, tag)
			}
		}
		if taggedAlready && frozen.inventory.Revisions[frozen.revision].Introduced == version {
			if err = frozen.verifyArchive(version); err != nil {
				return result, err
			}
		}
	}
	rev := "rev" + strconv.Itoa(next)
	var inputs snapshot
	if baseline != "" {
		prior := h[baseline]
		files, genErr := generate(prior.revision, io.Discard)
		if genErr != nil {
			return result, genErr
		}
		if files.equal(prior.files) {
			inputs = h[prior.inventory.Revisions[prior.revision].Introduced].snapshot
		} else if semver.MajorMinor(baseline) == semver.MajorMinor(version) {
			return result, errz.Errorf("patch %s must reuse %s", version, prior.revision)
		}
	}
	inventory, err := h.reconcile(current, version, highest, supersede, rev, inputs.files != nil)
	if err != nil {
		return result, err
	}
	result.inventory = inventory
	if inputs.files == nil {
		var files collection
		files, err = generate(rev, io.Discard)
		if err != nil {
			return result, err
		}
		inputs, err = fromDisk(root, files)
		if err != nil {
			return result, err
		}
	}
	result.files = inputs.files
	result.archive, err = inputs.archive()
	if err != nil {
		return result, err
	}
	if string(result.files[revisionFile]) == rev+"\n" {
		inventory.Revisions[rev] = record{Introduced: version, Archive: describe(version, result.archive)}
	}
	if taggedAlready && (!frozen.files.equal(result.files) ||
		!maps.Equal(frozen.inventory.Revisions, inventory.Revisions)) {
		return result, errz.Errorf("%s differs from frozen tag", version)
	}
	return result, nil
}

// reconcile preserves the published inventory. Only a candidate for the requested
// release or an explicitly superseded reservation may be replaced.
func (h history) reconcile(current manifest, version, highest, supersede, rev string, reuse bool) (manifest, error) {
	prior := manifest{Revisions: map[string]record{}}
	for v, t := range h {
		if !t.published || semver.Compare(v, version) >= 0 {
			continue
		}
		rec := t.inventory.Revisions[t.revision]
		if existing, ok := current.Revisions[t.revision]; !ok || existing != rec {
			return prior, errz.Errorf("published record %s missing or modified", t.revision)
		}
		prior.Revisions[t.revision] = rec
	}
	last := h[highest]
	pending := highest != "" && !last.published && last.inventory.Revisions[last.revision].Introduced == highest
	if pending && semver.MajorMinor(version) != semver.MajorMinor(highest) {
		return prior, errz.Errorf("recovery for %s must be in its release series", highest)
	}
	if supersede != "" && (!pending || supersede != highest) {
		return prior, errz.Errorf("cannot supersede %s", supersede)
	}
	for key, rec := range current.Revisions {
		if _, ok := prior.Revisions[key]; ok {
			continue
		}
		if pending && key == last.revision && rec == last.inventory.Revisions[key] {
			continue
		}
		if key != rev || rec.Introduced != version {
			return prior, errz.Errorf("unexpected revision record %s", key)
		}
	}
	// Recovery can revert to the published baseline. In that case the prepared
	// inventory has no new record and the failed reservation has been removed.
	reverted := reuse && maps.Equal(current.Revisions, prior.Revisions)
	if pending && supersede == "" && current.Revisions[rev].Introduced != version && !reverted {
		return prior, errz.Errorf("%s has an unpublished reservation, explicit supersession required", highest)
	}
	return prior, nil
}

func (c candidate) apply(dir string, verify bool) error {
	inventory, err := encode(c.inventory)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, manifestFile)
	if verify {
		files, readErr := readCollection(dir)
		if readErr != nil {
			return readErr
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return errz.Err(readErr)
		}
		if !files.equal(c.files) || !bytes.Equal(data, inventory) {
			return errz.New("stale schema release, rerun preparation")
		}
		return nil
	}
	if err = c.files.write(dir); err != nil {
		return err
	}
	return errz.Err(os.WriteFile(path, inventory, 0o644)) //nolint:gosec // Public release inventory.
}
