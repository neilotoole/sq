// Package golden compares a test's results with a golden file.
//
// It doesn't import testh, so that packages which testh imports can use it.
package golden

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/secret"
)

// update regenerates a golden file instead of asserting against it:
//
//	go test ./cli/output/jsonw/ -update
var update = flag.Bool("update", false, "update the golden file in testdata")

// maxReported is the number of changed cases that Check reports in full.
const maxReported = 10

// Check compares got, which maps a case name to its result, with the golden
// file at path. With flag -update, it writes got to path instead.
//
// In the results, the working directory is replaced with "<cwd>", so that the
// file doesn't depend on where the test is run.
//
// Each case is stored as a "### name" header followed by the Go-quoted result,
// so that a changed ANSI escape or control character shows up as readable text.
// Review the diff before committing an updated file.
func Check(t *testing.T, path string, got map[string]string) {
	t.Helper()
	require.NotEmpty(t, got, "no cases to compare with %s", path)

	replacer := pathReplacer(t)
	clean := make(map[string]string, len(got))
	names := make([]string, 0, len(got))
	for name, val := range got {
		clean[name] = replacer.Replace(val)
		names = append(names, name)
	}
	slices.Sort(names)

	if *update {
		write(t, path, names, clean)
		t.Logf("updated %s with %d cases", path, len(clean))
		return
	}

	want := read(t, path)

	// Compare per case, so a failure names the case that moved rather than
	// dumping the whole file.
	var changed int
	for _, name := range names {
		wantCase, ok := want[name]
		if ok && wantCase == clean[name] {
			continue
		}
		if changed++; changed > maxReported {
			continue
		}
		if !ok {
			t.Errorf("case %q missing from %s; rerun with -update", name, path)
			continue
		}
		detail := fmt.Sprintf("want: %q\ngot:  %q", wantCase, clean[name])
		if strings.Contains(wantCase, "\n") || strings.Contains(clean[name], "\n") {
			detail = "lines that differ (-want +got):\n" + lineDiff(wantCase, clean[name])
		}
		t.Errorf("output changed for %q in %s; if intentional, rerun with -update\n%s", name, path, detail)
	}
	if changed > maxReported {
		t.Errorf("%d cases differ from %s; %d are shown", changed, path, maxReported)
	}

	for name := range want {
		if _, ok := clean[name]; !ok {
			t.Errorf("case %q in %s is no longer produced; rerun with -update", name, path)
		}
	}
}

// ErrText returns what a golden file records for err. It returns "" if err is
// nil.
//
// What sq says is recorded as it is, including its sentinels. The text of an
// error from a library, or from the standard library, is replaced with
// "<cause>", so that updating the library doesn't break a test, while the
// context that sq adds, which can show a location, is still compared.
func ErrText(err error) string {
	if err == nil {
		return ""
	}

	root := err
	for next := errors.Unwrap(root); next != nil; next = errors.Unwrap(root) {
		root = next
	}

	msg := err.Error()
	if isSQError(root) {
		return "error: " + msg
	}

	// The cause is at the end of the message, or, if it's empty, follows it.
	cause := root.Error()
	if i := strings.LastIndex(msg, cause); i >= 0 {
		msg = msg[:i] + "<cause>" + msg[i+len(cause):]
	}
	return "error: " + msg
}

// sqSentinels are the errors that sq creates with errors.New, whose type
// doesn't show that they're sq's, and which a location can lead to.
var sqSentinels = []error{secret.ErrNotFound, secret.ErrUnknownScheme}

// isSQError reports whether sq created err.
func isSQError(err error) bool {
	if slices.Contains(sqSentinels, err) {
		return true
	}

	typ := reflect.TypeOf(err)
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	return strings.HasPrefix(typ.PkgPath(), "github.com/neilotoole/sq/")
}

// pathReplacer returns a replacer for the working directory, in the forms that
// it can take in a result.
func pathReplacer(t *testing.T) *strings.Replacer {
	t.Helper()

	dir, err := os.Getwd()
	require.NoError(t, err)
	dirs := []string{dir}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != dir {
		dirs = append(dirs, resolved)
	}

	var pairs []string
	for _, d := range dirs {
		pairs = append(pairs, d, "<cwd>",
			(&url.URL{Path: d}).EscapedPath(), "<cwd>",
			url.QueryEscape(d), "<cwd>")
	}
	return strings.NewReplacer(pairs...)
}

// lineDiff returns the lines that differ between want and got, numbered and
// quoted: those of want with "-", and those of got with "+".
func lineDiff(want, got string) string {
	a, b := strings.Split(want, "\n"), strings.Split(got, "\n")

	// common[i][j] is the length of the longest common subsequence of a[i:] and
	// b[j:].
	common := make([][]int, len(a)+1)
	for i := range common {
		common[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}

	var sb strings.Builder
	for i, j := 0, 0; i < len(a) || j < len(b); {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			i, j = i+1, j+1
		case j >= len(b) || (i < len(a) && common[i+1][j] >= common[i][j+1]):
			fmt.Fprintf(&sb, "-%d: %q\n", i+1, a[i])
			i++
		default:
			fmt.Fprintf(&sb, "+%d: %q\n", j+1, b[j])
			j++
		}
	}
	return sb.String()
}

// write writes cases to path, in the order of names.
func write(t *testing.T, path string, names []string, cases map[string]string) {
	t.Helper()

	buf := &bytes.Buffer{}
	fmt.Fprintf(buf, "# Generated by %s -update. Do not edit by hand.\n", t.Name())
	buf.WriteString("# Each case is the exact writer output, Go-quoted so ANSI escapes stay readable.\n\n")
	for _, name := range names {
		fmt.Fprintf(buf, "### %s\n%q\n\n", name, cases[name])
	}

	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o600))
}

// read parses the golden file at path into a map of case name to result.
func read(t *testing.T, path string) map[string]string {
	t.Helper()

	f, err := os.Open(path)
	require.NoError(t, err, "missing %s; generate it with -update", path)
	defer func() { _ = f.Close() }()

	out := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var name string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "### "):
			name = strings.TrimPrefix(line, "### ")
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		default:
			require.NotEmpty(t, name, "value line before any ### header in %s", path)
			val, err := strconv.Unquote(line)
			require.NoError(t, err, "malformed quoted value for %q in %s", name, path)
			out[name] = val
			name = ""
		}
	}
	require.NoError(t, sc.Err())
	require.NotEmpty(t, out, "%s contains no cases", path)

	return out
}
