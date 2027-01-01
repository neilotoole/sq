package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

// writeSamples writes a file of samples, one with a header and one without.
func writeSamples(t *testing.T) string {
	t.Helper()
	with := "id,name,joined\n1,Alice,2024-01-02\n2,Bob,2024-02-03\n3,Cara,2024-03-04\n" +
		"4,Dan,2024-04-05\n5,Eve,2024-05-06\n6,Fay,2024-06-07\n"
	without := with[len("id,name,joined\n"):]
	samples := []sample{
		{ID: "a", Group: "x", Text: with, Cut: len("id,name,joined\n1,Alice,2024-01-02\n2,Bob,2024-02-03\n")},
		{ID: "b", Group: "y", Text: without, Cut: len("1,Alice,2024-01-02\n"), Label: "data"},
	}

	path := filepath.Join(tu.TempDir(t), "set.jsonl.gz")
	f, err := os.Create(path)
	require.NoError(t, err)
	gz := gzip.NewWriter(f)
	for _, s := range samples {
		require.NoError(t, json.NewEncoder(gz).Encode(s))
	}
	require.NoError(t, gz.Close())
	require.NoError(t, f.Close())
	return path
}

func TestEval(t *testing.T) {
	set := writeSamples(t)
	saved := filepath.Join(tu.TempDir(t), "before.json")
	model := "built-in=../../../internal/headerdetect/model.json"

	out := &bytes.Buffer{}
	require.NoError(t, run([]string{"eval", "-model", model, "-save", saved, set}, out))
	require.Contains(t, out.String(), "### set\n")
	// One header and three tables without one: the file with no header, and the copy
	// of each file without its first three rows.
	require.Contains(t, out.String(), "| Whole files | 0 | 0 of 1 | 0 of 3 |")

	out.Reset()
	require.NoError(t, run([]string{"eval", "-model", model, "-with", "built-in=" + saved, set}, out))
	require.Contains(t, out.String(), "built-in: errors")
}

func TestFeatures(t *testing.T) {
	names := filepath.Join(tu.TempDir(t), "names.txt")
	require.NoError(t, os.WriteFile(names, []byte("id\nname\n"), 0o600))
	out := filepath.Join(tu.TempDir(t), "cases.jsonl")

	require.NoError(t, run([]string{"features", "-names", names + "," + names, writeSamples(t), out}, nil))
	lines, err := os.ReadFile(out)
	require.NoError(t, err)
	vectors, err := os.ReadFile(out + ".f32")
	require.NoError(t, err)
	n := bytes.Count(lines, []byte("\n"))
	require.Positive(t, n)
	// Four bytes per number, and a second list of names adds NumNameFeatures.
	require.Len(t, vectors, n*4*(sharedFeatures+2*4))
}

func TestRun_UnknownCommand(t *testing.T) {
	require.ErrorContains(t, run([]string{"nope"}, nil), "no command")
	require.ErrorContains(t, run(nil, nil), "no command")
}
