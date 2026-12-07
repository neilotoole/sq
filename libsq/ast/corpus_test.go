package ast_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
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
// The corpus is the SLQ queries that extractCorpus finds in the repo's test
// files, site docs, skills/sq and grammar/testdata, so a grammar change that
// alters how one of them parses shows up as a diff of the golden file.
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
		// SetEscapeHTML(false) keeps '<', '>' and '&' readable in the file.
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		require.NoError(t, enc.Encode(entries))
		require.NoError(t, os.WriteFile(corpusFile, buf.Bytes(), 0o600))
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

// corpusNames are the names of the fields and variables whose string value
// is taken as a query, as in in: "@sakila.actor" or q := "@sakila.actor".
var corpusNames = map[string]bool{"in": true, "input": true, "query": true, "slq": true, "q": true}

var (
	// corpusDocRe matches the first single-quoted argument of an sq command in
	// markdown that has only flags before it, such as the query in
	// sq --json '@sakila.actor | .first_name' or sq -o out.csv '@sakila.actor'.
	corpusDocRe = regexp.MustCompile(`\bsq\s+(?:-[-\w.=]+(?:\s+(?:'[^']*'|[^\s'-]\S*))?\s+)*'([^']+)'`)

	// corpusFuncRe matches a query that starts with a function call, such as
	// catalog() or rownum().
	corpusFuncRe = regexp.MustCompile(`^\w+\(`)

	// corpusFmtRe matches a fmt verb, as in a query template passed to
	// fmt.Sprintf, which isn't itself a query.
	corpusFmtRe = regexp.MustCompile(`%[sqdv]`)
)

// extractCorpus returns the sorted, distinct SLQ queries found in the files
// git tracks or would track under root:
//
//   - Each line of grammar/testdata/*.slq.
//   - In Go test files, a string literal assigned to a field or variable named
//     in corpusNames, or any string literal containing '|', that starts with
//     '@' or '.' and isn't a fmt template.
//   - In the markdown under site/content and skills, and in README.md, the
//     query of an sq command that starts with '@', '.' or a function call.
//
// The extraction is heuristic: it misses queries built at runtime, or passed
// to a function in a literal with no '|', and it picks up strings that aren't
// SLQ, such as invalid handles, which is fine, since their parse result is
// recorded too.
func extractCorpus(root string) ([]string, error) {
	out, err := exec.Command("git", "-C", root, "ls-files", "-z",
		"--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return nil, errz.Wrap(err, "list repo files")
	}

	set := map[string]struct{}{}
	for rel := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		name := path.Base(rel)
		var (
			isTest = strings.HasSuffix(name, "_test.go")
			isDoc  = strings.HasSuffix(name, ".md") && (strings.HasPrefix(rel, "site/content/") ||
				strings.HasPrefix(rel, "skills/") || rel == "README.md")
			isGrammar = strings.HasPrefix(rel, "grammar/testdata/") && strings.HasSuffix(name, ".slq")
		)
		if !isTest && !isDoc && !isGrammar {
			continue
		}

		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				// A tracked file deleted in the working tree.
				continue
			}
			return nil, errz.Err(err)
		}

		switch {
		case isTest:
			for _, q := range goTestQueries(b) {
				set[q] = struct{}{}
			}
		case isDoc:
			for _, m := range corpusDocRe.FindAllSubmatch(b, -1) {
				if q := string(m[1]); startsQuery(q) || corpusFuncRe.MatchString(strings.TrimSpace(q)) {
					set[q] = struct{}{}
				}
			}
		case isGrammar:
			for line := range strings.Lines(string(b)) {
				if line = strings.TrimSpace(line); line != "" {
					set[line] = struct{}{}
				}
			}
		}
	}

	queries := make([]string, 0, len(set))
	for q := range set {
		queries = append(queries, q)
	}
	slices.Sort(queries)
	return queries, nil
}

// goTestQueries returns the string literals in the Go source src that look
// like SLQ queries: see extractCorpus.
func goTestQueries(src []byte) []string {
	fset := token.NewFileSet()
	var s scanner.Scanner
	s.Init(fset.AddFile("", fset.Base(), len(src)), src, nil, 0)

	var (
		queries []string
		// prevTok is the token before the current one, and prevIdent the
		// identifier before that, if any.
		prevTok   token.Token
		prevIdent string
		prevLit   string
	)
	for {
		_, tok, lit := s.Scan()
		if tok == token.EOF {
			return queries
		}

		if tok == token.STRING {
			if q, err := strconv.Unquote(lit); err == nil && startsQuery(q) && !corpusFmtRe.MatchString(q) {
				named := (prevTok == token.COLON || prevTok == token.ASSIGN || prevTok == token.DEFINE) &&
					corpusNames[prevIdent]
				if named || strings.Contains(q, "|") {
					queries = append(queries, q)
				}
			}
		}

		prevIdent = ""
		if prevTok == token.IDENT {
			prevIdent = prevLit
		}
		prevTok, prevLit = tok, lit
	}
}

// startsQuery reports whether q, trimmed, starts with '@' or '.', as most
// SLQ queries do.
func startsQuery(q string) bool {
	q = strings.TrimSpace(q)
	return strings.HasPrefix(q, "@") || strings.HasPrefix(q, ".")
}
