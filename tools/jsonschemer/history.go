package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/libsq/core/errz"
)

const predecessor = "v0.56.1"

type record struct {
	Introduced string      `json:"introduced"`
	Archive    archiveInfo `json:"archive"`
}

type manifest struct {
	Revisions map[string]record `json:"revisions"`
}

type tagged struct {
	inventory manifest
	revision  string
	snapshot
	published bool
}

type history map[string]tagged

func versionOK(v string) bool {
	return v != "" && semver.Canonical(v) == v && semver.Prerelease(v) == ""
}

func decodeManifest(data []byte) (manifest, error) {
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return m, errz.Err(err)
	}
	if m.Revisions == nil {
		return m, errz.New("missing revisions object")
	}
	for rev, rec := range m.Revisions {
		if !revisionPattern.MatchString(rev) || !versionOK(rec.Introduced) {
			return m, errz.Errorf("invalid revision record %s", rev)
		}
	}
	return m, nil
}

func commandOutput(ctx context.Context, root, program string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = root
	data, err := cmd.Output()
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && len(exit.Stderr) > 0 {
			return nil, errz.Wrapf(err, "%s %s: %s", program, args[0], strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, errz.Wrapf(err, "%s %s", program, strings.Join(args, " "))
	}
	return data, nil
}

// Read every site-eligible release from GitHub, including releases beyond page one.
// Read tag reservations independently, including tags that never became releases.
func discover(ctx context.Context, root string) (history, error) {
	tags, err := commandOutput(ctx, root, "git", "ls-remote", "--refs", "--tags",
		"https://github.com/neilotoole/sq.git", "refs/tags/v*")
	if err != nil {
		return nil, err
	}
	releases, err := commandOutput(ctx, root, "gh", "api", "--paginate", "repos/neilotoole/sq/releases?per_page=100",
		"--jq", `.[] | select(.draft == false and .prerelease == false and .published_at != null) | .tag_name`)
	if err != nil {
		return nil, err
	}
	return loadHistory(ctx, root, string(tags), strings.Fields(string(releases)))
}

func loadHistory(ctx context.Context, root, tagList string, versions []string) (history, error) {
	tags := map[string]string{}
	for line := range strings.Lines(tagList) {
		hash, ref, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || !strings.HasPrefix(ref, "refs/tags/") {
			return nil, errz.New("invalid tag inventory")
		}
		v := strings.TrimPrefix(ref, "refs/tags/")
		if versionOK(v) {
			tags[v] = hash
		}
	}
	if tags[predecessor] == "" || !slices.Contains(versions, predecessor) {
		return nil, errz.New("incomplete release history")
	}
	for _, v := range versions {
		if versionOK(v) && semver.Compare(v, predecessor) > 0 && tags[v] == "" {
			return nil, errz.Errorf("release %s lacks a tag", v)
		}
	}
	h := history{}
	for v, hash := range tags {
		if semver.Compare(v, predecessor) <= 0 {
			continue
		}
		t, readErr := readTag(ctx, root, v, hash)
		if readErr != nil {
			return nil, readErr
		}
		t.published = slices.Contains(versions, v)
		h[v] = t
	}
	return h, h.verify()
}

// Pin reads to the hash confirmed by the remote. Missing local objects fail closed.
func readTag(ctx context.Context, root, v, hash string) (tagged, error) {
	var t tagged
	local, err := commandOutput(ctx, root, "git", "rev-parse", "--verify", "refs/tags/"+v)
	if err != nil || strings.TrimSpace(string(local)) != hash {
		return t, errz.Errorf("missing or mismatched local tag %s", v)
	}
	read := func(name string) ([]byte, error) { return commandOutput(ctx, root, "git", "show", hash+":"+name) }
	paths, err := commandOutput(ctx, root, "git", "ls-tree", "-rz", "--name-only", hash, "--", "jsonschema/")
	if err != nil {
		return t, err
	}
	var names []string
	for _, path := range strings.Split(string(paths), "\x00") {
		name := strings.TrimPrefix(path, "jsonschema/")
		if schemaPath(name) {
			names = append(names, name)
		} else if strings.HasPrefix(name, "cmd/") {
			return t, errz.Errorf("unexpected file %s on %s", path, v)
		}
	}
	if len(names) == 0 {
		return t, errz.Errorf("%s has no schemas", v)
	}
	t.files = collection{}
	for _, name := range append(names, revisionFile, catalogFile) {
		data, readErr := read("jsonschema/" + name)
		if readErr != nil {
			return t, readErr
		}
		t.files[name] = data
	}
	t.revision = strings.TrimSuffix(string(t.files[revisionFile]), "\n")
	if !revisionPattern.MatchString(t.revision) || string(t.files[revisionFile]) != t.revision+"\n" {
		return t, errz.Errorf("invalid revision on %s", v)
	}
	if t.license, err = read("LICENSE"); err != nil {
		return t, err
	}
	if t.readme, err = read("jsonschema/README.md"); err != nil {
		return t, err
	}
	data, err := read("jsonschema/" + manifestFile)
	if err != nil {
		return t, err
	}
	t.inventory, err = decodeManifest(data)
	return t, err
}

func (h history) versions() []string {
	versions := slices.Collect(maps.Keys(h))
	semver.Sort(versions)
	return versions
}

func (h history) verify() error {
	published := make(map[string]record)
	reserved := make(map[string]string)
	var baseline string
	for _, v := range h.versions() {
		t := h[v]
		for key, prev := range published {
			if t.inventory.Revisions[key] != prev {
				return errz.Errorf("%s changed published record %s", v, key)
			}
		}
		if first, exists := reserved[t.revision]; exists && first != t.inventory.Revisions[t.revision].Introduced {
			return errz.Errorf("%s reassigns %s from %s", v, t.revision, first)
		}
		if baseline != "" && semver.MajorMinor(v) == semver.MajorMinor(baseline) && t.revision != h[baseline].revision {
			return errz.Errorf("patch %s must reuse %s", v, h[baseline].revision)
		}
		if t.published {
			baseline = v
			published[t.revision] = t.inventory.Revisions[t.revision]
		}
		reserved[t.revision] = t.inventory.Revisions[t.revision].Introduced
		rec, ok := t.inventory.Revisions[t.revision]
		origin, found := h[rec.Introduced]
		if !ok || !found || origin.revision != t.revision || origin.inventory.Revisions[t.revision] != rec ||
			semver.Compare(rec.Introduced, v) > 0 || !origin.files.equal(t.files) || t.published && !origin.published {
			return errz.Errorf("%s disagrees with the origin of %s", v, t.revision)
		}
		// A failed tag still reserves its revision. Check its archive only
		// when retrying that tag, so an invalid archive can be superseded.
		if t.published && rec.Introduced == v {
			if err := t.verifyArchive(v); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t tagged) verifyArchive(version string) error {
	data, err := t.archive()
	if err != nil {
		return err
	}
	if describe(version, data) != t.inventory.Revisions[t.revision].Archive {
		return errz.Errorf("archive mismatch on %s", version)
	}
	return nil
}

// prior returns the last published baseline and the highest reservation below v.
func (h history) prior(v string) (baseline, highest string, next int, err error) {
	next = 1
	for _, tag := range h.versions() {
		if semver.Compare(tag, v) >= 0 {
			break
		}
		highest = tag
		t := h[tag]
		if t.published {
			baseline = tag
		}
		n, parseErr := strconv.Atoi(strings.TrimPrefix(t.revision, "rev"))
		if parseErr != nil || n < 1 || n+1 <= 0 {
			return "", "", 0, errz.Errorf("invalid revision on %s", tag)
		}
		next = max(next, n+1)
	}
	return baseline, highest, next, nil
}
