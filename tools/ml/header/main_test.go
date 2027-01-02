package main

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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
	require.Regexp(t, `\| Whole files +\| +0 \| +0 \| +1 \| +0 \| +3 \|`, out.String())

	out.Reset()
	require.NoError(t, run([]string{"eval", "-model", model, "-with", "before=" + saved, set}, out))
	require.Contains(t, out.String(), "| Errors: before | Errors: built-in | Errors: change |")
	require.Regexp(t, `\| Whole files +\| +0 \| +0 \| +same \| +0 \| +0 \| +same \| +1 \| +0 \| +0 \| +same \| +3 \|`,
		out.String())

	// With the same name, the counts of the two would be added up.
	for _, args := range [][]string{{"-with", "built-in=" + saved}, {"-model", model}} {
		err := run(append(append([]string{"eval", "-model", model}, args...), set), out)
		require.ErrorContains(t, err, `two models are called "built-in"`)
	}
	require.ErrorContains(t, run([]string{"eval", "-model", model, set, set}, out), `two files are called "set"`)
}

func TestCopiesOf_Cut(t *testing.T) {
	for _, cut := range []int{-1, 0, 5} {
		_, err := copiesOf(&sample{Text: "a\n1\n", Cut: cut}, "")
		require.ErrorContains(t, err, "cut is")
	}
	copies, err := copiesOf(&sample{Text: "a\n1\n", Cut: 2}, "")
	require.NoError(t, err)
	require.Equal(t, [][]string{{"1"}}, copies[1].rows)
}

func TestReport(t *testing.T) {
	counts := map[string]map[string]*count{
		"Whole files": {
			"old": {Headers: 2007, Missed: 39, Data: 2935, Read: 1041},
			"new": {Headers: 2007, Missed: 30, Data: 2935, Read: 2500},
		},
		"Cut to 2 rows": {
			"old": {Headers: 1989, Missed: 1, Data: 2915, Read: 2},
			"new": {Headers: 1989, Missed: 1, Data: 2915, Read: 2},
		},
	}
	columns := columnsOf(counts, []string{"old", "new"})

	out := &bytes.Buffer{}
	writeTable(out, "set", totalsOf(counts, []string{"old", "new"}), columns, false)
	require.Equal(t, `
   set  2,007 tables with a header, and 2,935 without

                   Errors                 Headers missed     Data read as header
   Test              old    new  change   old  new  change     old    new  change
   ──────────────────────────────────────────────────────────────────────────────
   Whole files     1,080  2,530  +1,450    39   30      -9   1,041  2,500  +1,459
   Cut to 2 rows       3      3    same     1    1    same       2      2    same
`, out.String())

	out.Reset()
	writeTable(out, "set", "", columns, true)
	require.Contains(t, out.String(), red+"+1,450"+reset)
	require.Contains(t, out.String(), green+"    -9"+reset)
	require.Contains(t, out.String(), dim+green+"  same"+reset)

	out.Reset()
	writeVerdict(out, results{"set": counts}, []string{"set"}, []string{"old", "new"})
	require.Equal(t, "   ▲  new against old, of 2 tests: more errors on 1, the same number on 1\n", out.String())
	out.Reset()
	writeVerdict(out, results{"set": counts}, []string{"set"}, []string{"old", "old"})
	require.Equal(t, "   ✔  old and old have the same number of errors on all 2 tests\n", out.String())

	// With another number of tables, the errors can't be compared.
	counts["Whole files"]["new"].Data--
	out.Reset()
	writeTable(out, "set", "", columnsOf(counts, []string{"old", "new"}), false)
	require.Regexp(t, `Whole files +1,080 +2,530 +n/a +39 +30 +n/a`, out.String())
	out.Reset()
	writeVerdict(out, results{"set": counts}, []string{"set"}, []string{"old", "new"})
	require.Equal(t, "   ▲  new against old, of 2 tests: the same number on 1, no comparison on 1\n", out.String())

	out.Reset()
	report(out, results{"set": counts}, []string{"set"}, []string{"old", "new"})
	require.Contains(t, out.String(), "### set\n\n| Test          | Errors: old |")
}

func TestFeatures(t *testing.T) {
	dir := tu.TempDir(t)
	known, none := filepath.Join(dir, "known.txt"), filepath.Join(dir, "none.txt")
	require.NoError(t, os.WriteFile(known, []byte("id\nname\njoined\n"), 0o600))
	require.NoError(t, os.WriteFile(none, []byte("other\n"), 0o600))
	out := filepath.Join(dir, "cases.jsonl")

	require.NoError(t, run([]string{"features", "-names", none + "," + known, writeSamples(t), out}, nil))
	lines, err := os.ReadFile(out)
	require.NoError(t, err)
	vectors, err := os.ReadFile(out + ".f32")
	require.NoError(t, err)
	n := bytes.Count(lines, []byte("\n"))
	require.Positive(t, n)
	// Four bytes per number, and a second list of names adds NumNameFeatures.
	require.Len(t, vectors, n*4*(sharedFeatures+2*4))

	// The first case has the header id,name,joined. Its last 8 numbers are those of
	// the first list, which has none of these words, and then those of the second.
	x := make([]float32, sharedFeatures+2*4)
	require.NoError(t, binary.Read(bytes.NewReader(vectors), binary.LittleEndian, x))
	require.Zero(t, x[sharedFeatures])
	require.EqualValues(t, 1, x[sharedFeatures+4])
}

// TestScores_First verifies that only the first samples are scored.
func TestScores_First(t *testing.T) {
	model, set := "../../../internal/headerdetect/model.json", writeSamples(t)
	scoresOf := func(first string) string {
		out := filepath.Join(tu.TempDir(t), "scores.jsonl")
		require.NoError(t, run([]string{"scores", "-first", first, "-model", model, set, out}, nil))
		b, err := os.ReadFile(out)
		require.NoError(t, err)
		return string(b)
	}
	all := scoresOf("600")
	require.Contains(t, all, `"id":"a"`)
	require.Contains(t, all, `"id":"b"`)
	require.ErrorContains(t, run([]string{"scores", "-first", "0", "-model", model, set, "unused"}, nil), "at least 1")
	one := scoresOf("1")
	require.NotContains(t, one, `"id":"b"`)
	require.True(t, one != "" && strings.HasPrefix(all, one))
}

// TestForEachSample_Stop verifies that errStop ends the reading early, and isn't
// returned as an error. There are more samples than fit in the queues.
func TestForEachSample_Stop(t *testing.T) {
	const samples = 20_000
	path := filepath.Join(tu.TempDir(t), "set.jsonl.gz")
	f, err := os.Create(path)
	require.NoError(t, err)
	gz := gzip.NewWriter(f)
	for range samples {
		_, err = io.WriteString(gz, "{}\n")
		require.NoError(t, err)
	}
	require.NoError(t, gz.Close())
	require.NoError(t, f.Close())

	var done atomic.Int64
	var collected int
	err = forEachSample("Testing", path, func(*sample) (int, error) {
		return int(done.Add(1)), nil
	}, func(int) error {
		collected++
		return errStop
	})
	require.NoError(t, err)
	require.Equal(t, 1, collected)
	require.Less(t, done.Load(), int64(samples))
}

// TestFetch verifies that a file that isn't in the local directory is downloaded.
func TestFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "downloaded "+r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	local, out := tu.TempDir(t), filepath.Join(tu.TempDir(t), "out")
	require.NoError(t, os.WriteFile(filepath.Join(local, "a"), []byte("local a"), 0o600))

	for name, want := range map[string]string{"a": "local a", "b": "downloaded /b"} {
		require.NoError(t, fetch(srv.URL+"/", local, name, out))
		got, err := os.ReadFile(out)
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}
	require.ErrorIs(t, fetch("", local, "b", out), os.ErrNotExist)
}

func TestRun_UnknownCommand(t *testing.T) {
	require.ErrorContains(t, run([]string{"nope"}, nil), "no command")
	require.ErrorContains(t, run(nil, nil), "no command")
}
