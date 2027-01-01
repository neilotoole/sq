package main

import (
	"archive/tar"
	"bytes"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

const first = "v0.57.0"

func TestArchive(t *testing.T) {
	s := snapshot{collection{
		revisionFile: []byte("rev1\n"), catalogFile: []byte("{}\n"),
		"cmd/driver/ls.schema.json": []byte("{}\n"),
	}, []byte("license"), []byte("read me")}
	data, err := s.archive()
	require.NoError(t, err)
	tr := tar.NewReader(bytes.NewReader(data))
	var names []string
	for {
		h, readErr := tr.Next()
		if readErr == io.EOF {
			break
		}
		require.NoError(t, readErr)
		require.Equal(t, tar.FormatUSTAR, h.Format)
		require.Zero(t, h.ModTime.Unix())
		require.Zero(t, h.Uid)
		require.Zero(t, h.Gid)
		if h.Typeflag == tar.TypeDir {
			require.Equal(t, int64(0o755), h.Mode)
		} else {
			require.Equal(t, int64(0o644), h.Mode)
		}
		names = append(names, h.Name)
	}
	require.Equal(t, []string{
		"sq-jsonschema/", "sq-jsonschema/LICENSE", "sq-jsonschema/README.md", "sq-jsonschema/REVISION",
		"sq-jsonschema/cmd/", "sq-jsonschema/cmd/driver/", "sq-jsonschema/cmd/driver/ls.schema.json",
		"sq-jsonschema/schemacatalog.json",
	}, names)
	require.Equal(t, "a4b97875b49253980e8e14786867e9a322ed5c82a1d47012daa5fe15dd823758", describe(first, data).SHA256)
}

func TestPrepare(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	h := history{}
	empty := manifest{Revisions: map[string]record{}}
	initial, err := h.plan(root, first, "", empty)
	require.NoError(t, err)
	require.Equal(t, "rev1\n", string(initial.files[revisionFile]))
	repeat, err := h.plan(root, first, "", initial.inventory)
	require.NoError(t, err)
	require.Equal(t, initial, repeat)
	dir := tu.TempDir(t)
	require.NoError(t, initial.apply(dir, false))
	require.NoError(t, repeat.apply(dir, true))
	require.NoError(t, os.WriteFile(filepath.Join(dir, revisionFile), []byte("dev\n"), 0o600))
	require.Error(t, repeat.apply(dir, true))
	snap, err := fromDisk(root, initial.files)
	require.NoError(t, err)
	tag := tagged{snapshot: snap, inventory: initial.inventory, revision: "rev1"}
	h[first] = tag
	require.NoError(t, h.verify())
	_, err = h.plan(root, "v0.57.1", "", initial.inventory)
	require.ErrorContains(t, err, "supersession")
	_, err = h.plan(root, "v0.58.0", first, initial.inventory)
	require.ErrorContains(t, err, "release series")
	replacement, err := h.plan(root, "v0.57.1", first, initial.inventory)
	require.NoError(t, err)
	require.Equal(t, "rev2\n", string(replacement.files[revisionFile]))
	require.NotContains(t, replacement.inventory.Revisions, "rev1")
	retry, err := h.plan(root, "v0.57.1", "", replacement.inventory)
	require.NoError(t, err)
	require.Equal(t, replacement, retry)

	tag.published = true
	h[first] = tag
	_, err = h.plan(root, "v0.57.1", first, initial.inventory)
	require.Error(t, err)
	_, err = h.plan(root, "v0.57.1", "", empty)
	require.ErrorContains(t, err, "published record")
	patch, err := h.plan(root, "v0.57.1", "", initial.inventory)
	require.NoError(t, err)
	require.Equal(t, initial, patch)
	tag.files = maps.Clone(initial.files)
	tag.files[catalogFile] = bytes.Replace(initial.files[catalogFile],
		[]byte("Drivers available"), []byte("Drivers installed"), 1)
	require.NotEqual(t, tag.files, initial.files)
	h[first] = tag
	require.ErrorContains(t, h.verify(), "archive mismatch")
	next, err := h.plan(root, "v0.58.0", "", initial.inventory)
	require.NoError(t, err)
	require.Equal(t, "rev2\n", string(next.files[revisionFile]))
	tag.files = initial.files
	h[first] = tag
	reverted, err := h.plan(root, "v0.58.0", "", next.inventory)
	require.NoError(t, err)
	require.Equal(t, initial, reverted)

	// The failed tag reserves rev2, but recovery reverts to the published collection.
	snap, err = fromDisk(root, next.files)
	require.NoError(t, err)
	failed := tagged{snapshot: snap, inventory: next.inventory, revision: "rev2"}
	h["v0.58.0"] = failed
	require.NoError(t, h.verify())
	_, err = h.plan(root, "v0.58.1", "", next.inventory)
	require.ErrorContains(t, err, "supersession")
	recovery, err := h.plan(root, "v0.58.1", "v0.58.0", next.inventory)
	require.NoError(t, err)
	require.Equal(t, initial, recovery)
	retry, err = h.plan(root, "v0.58.1", "", recovery.inventory)
	require.NoError(t, err)
	require.Equal(t, recovery, retry)
}

func TestPreparePatchRevision(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	generated, err := generate("rev1", io.Discard)
	require.NoError(t, err)
	const changed = "v0.57.1"
	const reused = "v0.57.2"
	for _, tc := range []struct {
		name, file, current, previous string
	}{
		{"schema annotation", "error.schema.json", "sq jsonschema error", "sq JSON error"},
		{"catalog annotation", catalogFile, "Drivers available", "Drivers installed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Model the previous published collection with a different annotation.
			files := maps.Clone(generated)
			files[tc.file] = bytes.Replace(files[tc.file], []byte(tc.current), []byte(tc.previous), 1)
			require.NotEqual(t, generated[tc.file], files[tc.file])
			baseline, err := fromDisk(root, files)
			require.NoError(t, err)
			archive, err := baseline.archive()
			require.NoError(t, err)
			original := record{Introduced: first, Archive: describe(first, archive)}
			m := manifest{Revisions: map[string]record{"rev1": original}}
			h := history{first: {snapshot: baseline, revision: "rev1", inventory: m, published: true}}
			require.NoError(t, h.verify())

			patch, err := h.plan(root, changed, "", m)
			require.NoError(t, err)
			require.Equal(t, "rev2\n", string(patch.files[revisionFile]))
			require.Contains(t, string(patch.files[tc.file]), tc.current)
			require.Equal(t, original, patch.inventory.Revisions["rev1"])
			require.Equal(t, record{Introduced: changed, Archive: describe(changed, patch.archive)},
				patch.inventory.Revisions["rev2"])
			reports, err := h.reports(changed, patch.files)
			require.NoError(t, err)
			require.Contains(t, reports.text, "No structural changes")

			snap, err := fromDisk(root, patch.files)
			require.NoError(t, err)
			tag := tagged{snapshot: snap, revision: "rev2", inventory: patch.inventory}
			h[changed] = tag
			require.NoError(t, h.verify())
			retry, err := h.plan(root, changed, "", patch.inventory)
			require.NoError(t, err)
			require.Equal(t, patch, retry)
			_, err = h.plan(root, reused, "", patch.inventory)
			require.ErrorContains(t, err, "explicit supersession required")
			recovery, err := h.plan(root, reused, changed, patch.inventory)
			require.NoError(t, err)
			require.Equal(t, "rev3\n", string(recovery.files[revisionFile]))
			require.NotContains(t, recovery.inventory.Revisions, "rev2")

			tag.published = true
			h[changed] = tag
			require.NoError(t, h.verify())
			repeat, err := h.plan(root, reused, "", patch.inventory)
			require.NoError(t, err)
			require.Equal(t, patch, repeat)
			h[reused] = tag
			require.NoError(t, h.verify())

			// A published revision's bytes must still agree with its originating tag.
			tag.files = maps.Clone(tag.files)
			tag.files[tc.file] = bytes.Replace(tag.files[tc.file], []byte(tc.current), []byte(tc.previous), 1)
			h[reused] = tag
			require.ErrorContains(t, h.verify(), "disagrees with the origin of rev2")
		})
	}
}

func TestSupersedeStaleArchive(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	h := history{}
	initial, err := h.plan(root, first, "", manifest{})
	require.NoError(t, err)
	snap, err := fromDisk(root, initial.files)
	require.NoError(t, err)

	// A README edit after preparation invalidates the archive on the tag.
	snap.readme = append(snap.readme, '\n')
	failed := tagged{snapshot: snap, inventory: initial.inventory, revision: "rev1"}
	h[first] = failed
	require.NoError(t, h.verify())
	_, err = h.plan(root, first, "", initial.inventory)
	require.ErrorContains(t, err, "archive mismatch")
	const replacement = "v0.57.1"
	_, err = h.plan(root, replacement, "", initial.inventory)
	require.ErrorContains(t, err, "explicit supersession required")
	recovery, err := h.plan(root, replacement, first, initial.inventory)
	require.NoError(t, err)
	require.NotContains(t, recovery.inventory.Revisions, "rev1")
	require.Equal(t, "rev2\n", string(recovery.files[revisionFile]))
	repeat, err := h.plan(root, replacement, "", recovery.inventory)
	require.NoError(t, err)
	require.Equal(t, recovery, repeat)

	snap, err = fromDisk(root, recovery.files)
	require.NoError(t, err)
	h[replacement] = tagged{snapshot: snap, inventory: recovery.inventory, revision: "rev2", published: true}
	require.NoError(t, h.verify())
	_, err = h.plan(root, first, "", initial.inventory)
	require.ErrorContains(t, err, "precedes")
	patch, err := h.plan(root, "v0.57.2", "", recovery.inventory)
	require.NoError(t, err)
	require.Equal(t, recovery, patch)

	// A published archive mismatch always stops discovery.
	failed.published = true
	require.ErrorContains(t, history{first: failed}.verify(), "archive mismatch")
}

func TestHistory(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	h := history{}
	c, err := h.plan(root, first, "", manifest{})
	require.NoError(t, err)
	dir := tu.TempDir(t)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		data, runErr := cmd.CombinedOutput()
		require.NoError(t, runErr, "%s", data)
		return strings.TrimSpace(string(data))
	}
	git("init", "-q")
	require.NoError(t, c.apply(filepath.Join(dir, "jsonschema"), false))
	for _, name := range []string{"LICENSE", "jsonschema/README.md"} {
		data, readErr := os.ReadFile(filepath.Join(root, name))
		require.NoError(t, readErr)
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), data, 0o600))
	}
	git("add", "--", "LICENSE", "jsonschema")
	tree := git("write-tree")
	git("-c", "tag.gpgSign=false", "tag", first, tree)
	tags := tree + "\trefs/tags/" + first + "\n" + tree + "\trefs/tags/" + predecessor + "\n"
	versions := []string{first, predecessor}
	loaded, err := loadHistory(t.Context(), dir, tags, versions)
	require.NoError(t, err)
	require.True(t, loaded[first].published)
	require.Equal(t, c.files, loaded[first].files)
	require.Contains(t, loaded[first].files, "error.schema.json")
	tr := tar.NewReader(bytes.NewReader(c.archive))
	for {
		header, readErr := tr.Next()
		require.NoError(t, readErr, "missing error schema in archive")
		if header.Name == "sq-jsonschema/error.schema.json" {
			data, readErr := io.ReadAll(tr)
			require.NoError(t, readErr)
			require.Equal(t, loaded[first].files["error.schema.json"], data)
			break
		}
	}
	frozen, err := loaded.plan(root, first, "", c.inventory)
	require.NoError(t, err)
	require.Equal(t, c, frozen)
	// A later patch has its own repository README, but the archive retains the original.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "jsonschema", "README.md"), []byte("edited"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+modulePath+"\n"), 0o600))
	output := filepath.Join(tu.TempDir(t), archiveName)
	cmd := command()
	cmd.SetArgs([]string{"release", "archive", "--root", dir, "--output", output})
	require.NoError(t, cmd.Execute())
	data, err := os.ReadFile(output)
	require.NoError(t, err)
	require.Equal(t, c.archive, data)
	// Editing both local inputs and the matching digest must not change a frozen archive.
	edited, err := fromDisk(dir, c.files)
	require.NoError(t, err)
	changed, err := edited.archive()
	require.NoError(t, err)
	c.inventory.Revisions["rev1"] = record{Introduced: first, Archive: describe(first, changed)}
	require.NoError(t, c.apply(filepath.Join(dir, "jsonschema"), false))
	require.ErrorContains(t, cmd.Execute(), "origin")
	data, err = os.ReadFile(output)
	require.NoError(t, err)
	require.Equal(t, c.archive, data)

	invalid := loaded[first]
	invalid.inventory = manifest{Revisions: map[string]record{"rev1": {Introduced: "v0.57.1"}}}
	loaded["v0.57.1"] = invalid
	require.ErrorContains(t, loaded.verify(), "changed published record")
	original := loaded[first]
	original.published = false
	loaded[first] = original
	require.ErrorContains(t, loaded.verify(), "reassigns")
	for _, tc := range []struct {
		tags     string
		versions []string
	}{
		{"", versions}, {tags, nil}, {tags, append(versions, "v0.58.0")}, {strings.Replace(tags, tree, "bad", 1), versions},
	} {
		_, err = loadHistory(t.Context(), dir, tc.tags, tc.versions)
		require.Error(t, err)
	}
}

func TestOfflineGeneration(t *testing.T) {
	dir := tu.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+modulePath+"\n"), 0o600))
	files, err := generate("rev1", io.Discard)
	require.NoError(t, err)
	path := filepath.Join(dir, "jsonschema")
	require.NoError(t, files.write(path))
	t.Chdir(dir)
	run := func(action string) error {
		cmd := command()
		cmd.SetArgs([]string{action})
		return cmd.Execute()
	}
	require.NoError(t, run("generate"))
	require.NoError(t, run("check"))
	file := filepath.Join(path, catalogFile)
	require.NoError(t, os.WriteFile(file, []byte("{}"), 0o600))
	require.Error(t, run("check"))
	rev, err := readRevision(path)
	require.NoError(t, err)
	require.Equal(t, "rev1", rev)
	require.NoError(t, run("generate"))
	require.NoError(t, run("generate"))
	require.NoError(t, run("check"))
	rev, err = readRevision(path)
	require.NoError(t, err)
	require.Equal(t, "dev", rev)
}
