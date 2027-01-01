package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

func TestReleaseReports(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	files, err := generate("rev1", io.Discard)
	require.NoError(t, err)
	// Model a release with stricter constraints on two different commands.
	const table = "cmd/inspect/inspect--table.schema.json"
	const drivers = "cmd/driver/driver-ls.schema.json"
	files[table] = bytes.Replace(files[table], []byte("{"), []byte(`{"maxProperties":100,`), 1)
	files[drivers] = bytes.Replace(files[drivers], []byte("{"), []byte(`{"maxItems":100,`), 1)
	old, err := fromDisk(root, files)
	require.NoError(t, err)
	oldArchive, err := old.archive()
	require.NoError(t, err)
	m := manifest{Revisions: map[string]record{"rev1": {Introduced: first, Archive: describe(first, oldArchive)}}}
	published := tagged{snapshot: old, published: true, revision: "rev1", inventory: m}
	h := history{first: published, "v0.57.1": published}
	require.NoError(t, h.verify())
	const version = "v0.57.2"
	plan, err := h.plan(root, version, "", m)
	require.NoError(t, err)

	dir := tu.TempDir(t)
	run := func(action string, markdown bool) (string, error) {
		t.Helper()
		cmd, _, findErr := command().Find([]string{"release", action})
		require.NoError(t, findErr)
		if markdown {
			require.NoError(t, cmd.Flags().Set("markdown", "true"))
		}
		var stdout bytes.Buffer
		cmd.SetOut(&stdout)
		runErr := h.finishRelease(cmd, dir, version, plan)
		return stdout.String(), runErr
	}
	dist := filepath.Join(dir, "dist-jsonschema")
	read := func(name string) string {
		t.Helper()
		data, readErr := os.ReadFile(filepath.Join(dist, name))
		require.NoError(t, readErr)
		return string(data)
	}

	text, err := run("prepare", false)
	require.NoError(t, err)
	require.Contains(t, text, "v0.57.1 [rev1] to v0.57.2 [rev2]")
	require.Contains(t, text, "Structural changes in 2 of")
	require.NotContains(t, text, "](")
	all, inspect := read("comparison.md"), read("comparison-inspect.md")
	require.Contains(t, all, "`sq driver ls`")
	require.NotContains(t, inspect, "`sq driver ls`")
	require.Contains(t, inspect, "comparison for `sq inspect`")
	require.Contains(t, inspect, "Structural changes in 1 of")
	for _, report := range []string{all, inspect} {
		require.Contains(t, report, "[rev1 catalog](https://sq.io/jsonschema/rev1/schemacatalog.json)")
		require.Contains(t, report, "[rev2 catalog](https://sq.io/jsonschema/rev2/schemacatalog.json)")
		require.Contains(t, report, "[Before](https://sq.io/jsonschema/rev1/"+table+")")
		require.Contains(t, report, "[After](https://sq.io/jsonschema/rev2/"+table+")")
	}
	require.Equal(t, plan.archive, []byte(read(archiveName)))
	require.Equal(t, plan.inventory.Revisions["rev2"].Archive, describe(version, plan.archive))

	// A failed tag reserves its number but cannot become the next baseline.
	h[version] = tagged{revision: "rev2"}
	recoveryFiles, err := generate("rev3", io.Discard)
	require.NoError(t, err)
	recovery, err := h.reports("v0.57.3", recoveryFiles)
	require.NoError(t, err)
	require.Contains(t, recovery.text, "v0.57.1 [rev1] to v0.57.3 [rev3]")

	// Read-only modes must work without a local archive or report files.
	require.NoError(t, os.Rename(dist, filepath.Join(dir, "saved")))
	for _, action := range []string{"verify", "prepare"} {
		out, runErr := run(action, false)
		require.NoError(t, runErr)
		require.Equal(t, version+" rev2\n", out)
	}
	summary, err := run("verify", true)
	require.NoError(t, err)
	require.Equal(t, all, summary)
	require.NoDirExists(t, dist)

	// A valid schema outside the comparison subset must fail locally as well as
	// on the tag. A stale checkout takes precedence over the comparison error.
	files[table] = bytes.Replace(files[table], []byte("{"), []byte(`{"not":{"type":"null"},`), 1)
	for _, markdown := range []bool{false, true} {
		out, runErr := run("verify", markdown)
		require.ErrorContains(t, runErr, "unsupported comparison")
		require.Empty(t, out)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "jsonschema", revisionFile), []byte("dev\n"), 0o600))
	for _, markdown := range []bool{false, true} {
		out, runErr := run("verify", markdown)
		require.ErrorContains(t, runErr, "stale schema release")
		require.Empty(t, out)
	}

	// Preparation checks the report before it can replace any files.
	delete(h, version)
	text, err = run("prepare", false)
	require.ErrorContains(t, err, "unsupported comparison")
	require.Empty(t, text)
	rev, err := readRevision(filepath.Join(dir, "jsonschema"))
	require.NoError(t, err)
	require.Equal(t, "dev", rev)
	require.NoDirExists(t, dist)
}

func TestFirstReleaseReports(t *testing.T) {
	root, err := findRoot()
	require.NoError(t, err)
	h := history{}
	plan, err := h.plan(root, first, "", manifest{Revisions: map[string]record{}})
	require.NoError(t, err)
	dir := tu.TempDir(t)
	for _, action := range []string{"prepare", "verify"} {
		cmd, _, findErr := command().Find([]string{"release", action})
		require.NoError(t, findErr)
		if action == "verify" {
			require.NoError(t, cmd.Flags().Set("markdown", "true"))
		}
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, h.finishRelease(cmd, dir, first, plan))
		require.Contains(t, out.String(), "No previous release")
		for _, name := range []string{"comparison.md", "comparison-inspect.md"} {
			doc, readErr := os.ReadFile(filepath.Join(dir, "dist-jsonschema", name))
			require.NoError(t, readErr)
			require.Contains(t, out.String(), string(doc))
		}
	}
}

func TestReleaseReportReuse(t *testing.T) {
	files, err := generate("rev1", io.Discard)
	require.NoError(t, err)
	h := history{}
	initial, err := h.reports(first, files)
	require.NoError(t, err)
	require.Contains(t, initial.markdown, "No previous release")
	h[first] = tagged{snapshot: snapshot{files: files}, revision: "rev1", published: true}
	reused, err := h.reports("v0.57.1", files)
	require.NoError(t, err)
	require.Contains(t, reused.text, "No structural changes")
	require.Contains(t, reused.text, "Reusing rev1.")

	edited, err := generate("rev2", io.Discard)
	require.NoError(t, err)
	edited[catalogFile] = bytes.Replace(edited[catalogFile], []byte("Drivers available"), []byte("Drivers installed"), 1)
	updated, err := h.reports("v0.58.0", edited)
	require.NoError(t, err)
	require.Contains(t, updated.text, "No structural changes")
	require.Contains(t, updated.text, "v0.58.0 [rev2]")
	require.NotContains(t, updated.text, "Reusing")
	dir := tu.TempDir(t)
	require.NoError(t, updated.write(dir))
	require.NoError(t, reused.write(dir))
	for _, name := range []string{"comparison.md", "comparison-inspect.md"} {
		data, readErr := os.ReadFile(filepath.Join(dir, "dist-jsonschema", name))
		require.NoError(t, readErr)
		require.Contains(t, string(data), "v0.57.1")
		require.NotContains(t, string(data), "rev2")
	}
}
