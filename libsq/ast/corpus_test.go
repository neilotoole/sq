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

	// corpusSelf is this file, relative to the repo root. extractCorpus skips
	// it, since its test inputs aren't queries.
	corpusSelf = "libsq/ast/corpus_test.go"
)

// corpusEntry is an SLQ query and the result of parsing it: corpusOK, or the
// error message.
type corpusEntry struct {
	Query  string `json:"query"`
	Result string `json:"result"`
}

// TestParse_Corpus parses each query in testdata/slq_corpus.json and checks
// that the result, success or the error message, is the one recorded there.
// The corpus is the SLQ queries that extractCorpus finds in the repo's Go
// test files, the markdown under site/content and plugins, README.md and
// grammar/testdata, so a grammar change that alters how one of them parses
// shows up as a diff of the golden file.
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

// TestExtractCorpus_GoTestQueries verifies which string literals in Go test
// source goTestQueries takes as queries.
func TestExtractCorpus_GoTestQueries(t *testing.T) {
	const src = `package x

var tests = []struct{ in string }{
	{in: "@named.a"},
	{Input: ".capitalized"},
	{in: "not a query"},
	{in: "@concat" + ".named"},
	{in: ".named.error |"},
	{pre: "@field.prefix | "},
	{echo: "  @output.a | .b"},
	{WantEcho: "@output.a | .b"},
}

func f() {
	q := "@define.a"
	query = ".assign"
	other := "@unnamed.a"
	_ = ".positional | .a"
	_ = ".joined | " +
		` + "`.tail`" + `
	_ = src.Handle + ".suffix | .a"
	parse(".prefix | " + src.Handle)
	_ = "@sprintf.a | join(%s.b, .c)"
	_ = fmt.Sprintf("@sprintf.a | where(.b == \"%s\")", b)
	_ = "@like.a | where(like(.b, \"%son\"))"
	_ = "@escape.a | where(.b == \"x\\\"%s\")"
	const prefix = ".const | "
	parse(".error |")
	wantEcho := "@output.a | .b"
}
`
	got := goTestQueries([]byte(src))
	require.Equal(t, []string{
		"@named.a",
		".capitalized",
		"@concat.named",
		".named.error |",
		"@define.a",
		".assign",
		".positional | .a",
		".joined | .tail",
		".suffix | .a",
		`@like.a | where(like(.b, "%son"))`,
		`@escape.a | where(.b == "x\"%s")`,
		".error |",
	}, got)
}

// TestExtractCorpus_DocQueries verifies which sq commands in markdown
// docQueries finds queries in.
func TestExtractCorpus_DocQueries(t *testing.T) {
	const src = "```shell\n" +
		"$ sq '@sakila.actor'\n" +
		"$ sq --json -o out.json '.actor | .a'\n" +
		"$ sq --json '@sakila.actor |' '.first_name'\n" +
		"$ sq '@sakila.actor # note' '| .a'\n" +
		"$ sq --arg first 'Elvis \"The King\"' '.actor | where(.first_name == $first)'\n" +
		"$ sq --arg first TOM '.actor | .b'\n" +
		"$ sq --src '@sakila' '.actor | .c'\n" +
		"$ sq -o 'my file.csv' '@sakila.film'\n" +
		"$ sq '.newline'\n" +
		"'.next line'\n" +
		"$ sq 'catalog()'\n" +
		"$ sq inspect '@sakila.actor'\n" +
		"$ sq 'not a query'\n" +
		"```\n"

	got := docQueries([]byte(src))
	require.Equal(t, []string{
		"@sakila.actor",
		".actor | .a",
		"@sakila.actor | .first_name",
		"@sakila.actor # note\n| .a",
		".actor | where(.first_name == $first)",
		".actor | .b",
		".actor | .c",
		"@sakila.film",
		".newline",
		"catalog()",
	}, got)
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

// corpusNames are the names, lowercased, of the fields and variables whose
// string value is taken as a query, as in in: "@sakila.actor",
// Input: "@sakila.actor" or q := "@sakila.actor".
var corpusNames = map[string]bool{"in": true, "input": true, "query": true, "slq": true, "q": true}

// corpusOutputNames are the names, lowercased, of the fields and variables
// whose string value is expected output, as in echo: "  @x | .a", and so is
// never taken as a query, even when it contains '|'.
var corpusOutputNames = map[string]bool{"echo": true, "wantecho": true}

var (
	// corpusDocRe matches the single-quoted args of an sq command in markdown
	// that has only flags before them, such as sq --json '@sakila.actor' or
	// sq -o out.csv '@sakila.actor' '| .first_name'. Only --arg, which takes a
	// name and a value, and the flags in the second alternative may have a
	// quoted value, so that a quoted query arg after a boolean flag isn't
	// taken for one.
	corpusDocRe = regexp.MustCompile(`\bsq\s+(?:(?:` +
		`--arg\s+\S+\s+(?:'[^']*'|[^\s']\S*)|` +
		`(?:--src|--src\.schema|-o|--output)\s+(?:'[^']*'|[^\s']\S*)|` +
		`-[-\w.=]+(?:\s+[^\s'-]\S*)?` +
		`)\s+)*('[^']*'(?:[ \t]+'[^']*')*)`)

	// corpusDocArgRe matches one single-quoted arg in a corpusDocRe match.
	corpusDocArgRe = regexp.MustCompile(`'([^']*)'`)

	// corpusFuncRe matches a query that starts with a function call, such as
	// catalog() or rownum().
	corpusFuncRe = regexp.MustCompile(`^\w+\(`)

	// corpusFmtRe matches a fmt verb, as in a query template passed to
	// fmt.Sprintf, which isn't itself a query. It's matched against the query
	// with its string literals removed by corpusSLQStringRe, so that a LIKE
	// pattern such as "%son" isn't taken for a verb.
	corpusFmtRe = regexp.MustCompile(`%[sqdv]`)

	// corpusFmtFuncRe matches the name of a function whose first arg is a
	// fmt format, such as Sprintf or Errorf.
	corpusFmtFuncRe = regexp.MustCompile(`(?i)(?:printf|errorf)$`)

	// corpusSLQStringRe matches an SLQ string literal.
	corpusSLQStringRe = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
)

// extractCorpus returns the sorted, distinct SLQ queries found in the files
// git tracks or would track under root:
//
//   - Each line of grammar/testdata/*.slq.
//   - In Go test files, a string literal assigned to a field or variable named
//     in corpusNames, or any other string literal containing '|' not bound to
//     a name in corpusOutputNames, that starts with '@' or '.' and isn't a
//     fmt format. Literals joined with '+' count as one. A literal followed
//     by '+' and something other than a literal, or one ending in '|' bound
//     to a name not in corpusNames, is skipped as the start of a query built
//     at runtime.
//   - In the markdown under site/content and plugins, and in README.md, the
//     query of an sq command, its args joined as sq does, that starts with
//     '@', '.' or a function call.
//
// The extraction is heuristic: it misses queries built at runtime, or passed
// to a function in a literal with no '|', and it picks up strings that aren't
// SLQ, such as invalid handles, which is fine, since their parse result is
// recorded too.
func extractCorpus(root string) ([]string, error) {
	out, err := exec.Command("git", "-C", root, "ls-files", "-z",
		"--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(bytes.TrimSpace(ee.Stderr)) > 0 {
			return nil, errz.Wrapf(err, "list repo files: %s", bytes.TrimSpace(ee.Stderr))
		}
		return nil, errz.Wrap(err, "list repo files")
	}

	set := map[string]struct{}{}
	for rel := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		name := path.Base(rel)
		var (
			isTest = strings.HasSuffix(name, "_test.go")
			isDoc  = strings.HasSuffix(name, ".md") && (strings.HasPrefix(rel, "site/content/") ||
				strings.HasPrefix(rel, "plugins/") || rel == "README.md")
			isGrammar = strings.HasPrefix(rel, "grammar/testdata/") && strings.HasSuffix(name, ".slq")
		)
		if (!isTest && !isDoc && !isGrammar) || rel == corpusSelf {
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
			for _, q := range docQueries(b) {
				set[q] = struct{}{}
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
	type tokLit struct {
		tok token.Token
		lit string
	}

	fset := token.NewFileSet()
	var s scanner.Scanner
	s.Init(fset.AddFile("", fset.Base(), len(src)), src, nil, 0)
	var toks []tokLit
	for {
		_, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		toks = append(toks, tokLit{tok: tok, lit: lit})
	}
	at := func(i int) token.Token {
		if i < 0 || i >= len(toks) {
			return token.ILLEGAL
		}
		return toks[i].tok
	}

	var queries []string
	for i := 0; i < len(toks); i++ {
		if toks[i].tok != token.STRING {
			continue
		}

		// Join a run of literals concatenated with '+'.
		start := i
		var sb strings.Builder
		ok := true
		for {
			v, err := strconv.Unquote(toks[i].lit)
			if err != nil {
				ok = false
			}
			sb.WriteString(v)
			if at(i+1) != token.ADD || at(i+2) != token.STRING {
				break
			}
			i += 2
		}

		// A run followed by '+' is the start of a query built at runtime. A run
		// after a '+', as in src.Handle + ".actor | .a", is the rest of one,
		// which is itself a query.
		if !ok || at(i+1) == token.ADD {
			continue
		}

		// A fmt format, as in fmt.Sprintf(".a | where(.b == \"%s\")", b), or
		// a template with a verb outside SLQ strings, isn't a query.
		fmtArg := at(start-1) == token.LPAREN && at(start-2) == token.IDENT &&
			corpusFmtFuncRe.MatchString(toks[start-2].lit)
		q := sb.String()
		if !startsQuery(q) || fmtArg || corpusFmtRe.MatchString(corpusSLQStringRe.ReplaceAllString(q, `""`)) {
			continue
		}

		// bound is whether the literal is assigned to a name, or is the value
		// of a field.
		bound := at(start-1) == token.ASSIGN || at(start-1) == token.DEFINE || at(start-1) == token.COLON
		name := ""
		if bound && at(start-2) == token.IDENT {
			name = strings.ToLower(toks[start-2].lit)
		}
		if corpusOutputNames[name] {
			continue
		}
		named := corpusNames[name]
		// A literal ending in '|' bound to another name, as in
		// const prefix = ".a | ", is the start of a query built at runtime.
		prefix := bound && strings.HasSuffix(strings.TrimSpace(q), "|")
		if named || (strings.Contains(q, "|") && !prefix) {
			queries = append(queries, q)
		}
	}
	return queries
}

// docQueries returns the queries of the sq commands in the markdown src: see
// extractCorpus.
func docQueries(src []byte) []string {
	var queries []string
	for _, m := range corpusDocRe.FindAllStringSubmatch(string(src), -1) {
		var args []string
		for _, am := range corpusDocArgRe.FindAllStringSubmatch(m[1], -1) {
			args = append(args, am[1])
		}
		// Join the args as sq does.
		if q := ast.JoinQueryArgs(args); startsQuery(q) || corpusFuncRe.MatchString(strings.TrimSpace(q)) {
			queries = append(queries, q)
		}
	}
	return queries
}

// startsQuery reports whether q, trimmed, starts with '@' or '.', as most
// SLQ queries do.
func startsQuery(q string) bool {
	q = strings.TrimSpace(q)
	return strings.HasPrefix(q, "@") || strings.HasPrefix(q, ".")
}
