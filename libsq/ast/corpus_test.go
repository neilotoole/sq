package ast_test

import (
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/lg"
)

var updateCorpus = flag.Bool("update", false,
	"regenerate testdata/slq_corpus.json from the SLQ queries in the repo")

const (
	// corpusFile is the golden file of TestParse_Corpus.
	corpusFile = "testdata/slq_corpus.json"

	// repoRoot is the repo root, relative to this package's directory, where
	// go test runs it.
	repoRoot = "../.."

	// corpusOK is a corpus entry's result when its query parses.
	corpusOK = "ok"
)

// corpusEntry is an SLQ query and the result of parsing it: corpusOK, or the
// error message.
type corpusEntry struct {
	Query  string `json:"query"`
	Result string `json:"result"`
}

// TestParse_Corpus parses each query in testdata/slq_corpus.json and checks
// that the result, success or the error message, is the one recorded there.
// The corpus is every SLQ query found in the repo's test files, site docs,
// skills/sq and grammar/testdata, so a grammar change that alters how any of
// them parses shows up as a diff of the golden file.
//
// After a change to the grammar or to libsq/ast, or to pick up new queries
// from the repo, regenerate the file and review the diff:
//
//	go test ./libsq/ast/ -run TestParse_Corpus -update
func TestParse_Corpus(t *testing.T) {
	if *updateCorpus {
		queries, err := extractCorpus(repoRoot)
		require.NoError(t, err)
		require.NotEmpty(t, queries)

		entries := make([]corpusEntry, len(queries))
		for i, q := range queries {
			entries[i] = corpusEntry{Query: q, Result: parseResult(q)}
		}
		b, err := json.MarshalIndent(entries, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(corpusFile, append(b, '\n'), 0o600))
		t.Logf("Wrote %d queries to %s", len(entries), corpusFile)
		return
	}

	b, err := os.ReadFile(corpusFile)
	require.NoError(t, err)
	var entries []corpusEntry
	require.NoError(t, json.Unmarshal(b, &entries))
	require.NotEmpty(t, entries)

	for _, e := range entries {
		require.Equal(t, e.Result, parseResult(e.Query),
			"query %q: result differs from %s; if the change is intended, run with -update",
			e.Query, corpusFile)
	}
}

// TestParse_GrammarTestdata verifies that each snippet in grammar/testdata,
// one query per non-empty line, parses. See grammar/README.md.
func TestParse_GrammarTestdata(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(repoRoot, "grammar", "testdata", "*.slq"))
	require.NoError(t, err)
	require.NotEmpty(t, files)

	for _, file := range files {
		for i, q := range slqFileQueries(t, file) {
			_, err := ast.Parse(lg.Discard(), q)
			require.NoError(t, err, "%s: query %d: %q", filepath.Base(file), i+1, q)
		}
	}
}

// parseResult parses query, and returns corpusOK, or the parse error's
// message.
func parseResult(query string) string {
	_, err := ast.Parse(lg.Discard(), query)
	if err == nil {
		return corpusOK
	}

	var pe *ast.ParseError
	if errors.As(err, &pe) && pe.First() != nil {
		iss := pe.First()
		return "line " + strconv.Itoa(iss.Line) + ", col " + strconv.Itoa(iss.Col+1) + ": " + iss.Msg
	}
	return err.Error()
}

// slqFileQueries returns the non-empty lines of an SLQ file, trimmed.
func slqFileQueries(t *testing.T, file string) []string {
	t.Helper()
	b, err := os.ReadFile(file)
	require.NoError(t, err)

	var queries []string
	for line := range strings.Lines(string(b)) {
		if line = strings.TrimSpace(line); line != "" {
			queries = append(queries, line)
		}
	}
	return queries
}

var (
	// corpusTestRe matches a Go string literal assigned to a field or
	// variable whose name suggests an SLQ query, such as `in: "@sakila.actor"`.
	corpusTestRe = regexp.MustCompile(`\b(?:in|input|query|slq|q)\s*[:=]\s*(` +
		"`[^`]*`" + `|"(?:[^"\\]|\\.)*")`)

	// corpusDocRe matches a single-quoted query in an sq command in markdown,
	// such as sq --json '@sakila.actor | .first_name'.
	corpusDocRe = regexp.MustCompile(`\bsq\s+(?:-[-\w.=]+\s+)*'([^']+)'`)
)

// extractCorpus returns the sorted, distinct SLQ queries found under root:
// in Go test files, in the markdown under site/content and skills, in
// README.md, and in grammar/testdata. A candidate is kept only if it starts
// with '@' or '.', the start of most SLQ queries. The extraction is
// heuristic: the corpus also holds strings that aren't SLQ, such as invalid
// handles, which is fine, since their parse result is recorded too.
func extractCorpus(root string) ([]string, error) {
	set := map[string]struct{}{}
	add := func(q string) {
		if trimmed := strings.TrimSpace(q); strings.HasPrefix(trimmed, "@") || strings.HasPrefix(trimmed, ".") {
			set[q] = struct{}{}
		}
	}

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "dist") {
				return filepath.SkipDir
			}
			return nil
		}

		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)

		switch {
		case strings.HasSuffix(name, "_test.go"):
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, m := range corpusTestRe.FindAllStringSubmatch(string(b), -1) {
				if q, ok := unquoteGo(m[1]); ok {
					add(q)
				}
			}
		case strings.HasSuffix(name, ".md") &&
			(strings.HasPrefix(rel, "site/content/") || strings.HasPrefix(rel, "skills/") || rel == "README.md"):
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, m := range corpusDocRe.FindAllStringSubmatch(string(b), -1) {
				add(m[1])
			}
		case strings.HasPrefix(rel, "grammar/testdata/") && strings.HasSuffix(name, ".slq"):
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for line := range strings.Lines(string(b)) {
				if line = strings.TrimSpace(line); line != "" {
					add(line)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	queries := make([]string, 0, len(set))
	for q := range set {
		queries = append(queries, q)
	}
	slices.Sort(queries)
	return queries, nil
}

// unquoteGo returns the value of a Go string literal, raw or interpreted.
func unquoteGo(lit string) (string, bool) {
	if strings.HasPrefix(lit, "`") {
		return strings.Trim(lit, "`"), true
	}
	s, err := strconv.Unquote(lit)
	return s, err == nil
}
