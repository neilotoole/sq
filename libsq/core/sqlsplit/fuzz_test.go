package sqlsplit_test

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

// FuzzSplitter checks that the splitter always ends, and that it returns all
// of its input, in order, other than what can lie between statements.
func FuzzSplitter(f *testing.F) {
	for _, seed := range []string{
		"SELECT 1; SELECT 2",
		"-- a;\n/* b; */\nSELECT 1 -- c;\n;",
		"SELECT 'a;''b', \"c;d\", [e;f], `g;h`;SELECT 2;",
		"CREATE TRIGGER t AFTER INSERT ON a BEGIN SELECT CASE WHEN 1 THEN 2 END; END; SELECT 9;",
		"EXPLAIN QUERY PLAN CREATE TEMP TRIGGER t AFTER INSERT ON a BEGIN SELECT ';END;'; END;",
		bom + "SELECT 1;\r\n" + bom + ";SELECT 2",
		"SELECT 'abc", "/* abc", ".mode csv\n", "SELECT \x00",
	} {
		f.Add(seed)
	}

	fuzzSplitter(f, sqlsplit.SQLite(), skipGap)
}

// FuzzSplitter_DuckDB is like FuzzSplitter, for the rules of DuckDB.
func FuzzSplitter_DuckDB(f *testing.F) {
	for _, seed := range []string{
		"SELECT $$a;b$$; SELECT $x$a;$$b$x$, $1;",
		`SELECT E'a\';b', e'\\'; SELECT 'a\'; SELECT 2`,
		"/* a; /* b; */ c; */ SELECT 1; SELECT [1, 2][1];",
		"SELECT 1 -- a;\r;\u00a0SELECT\u00a0E'\\';'",
		"SELECT $x$abc", "SELECT E'abc\\", "/* /* */",
	} {
		f.Add(seed)
	}
	fuzzSplitter(f, sqlsplit.DuckDB(), skipDuckDBGap)
}

func fuzzSplitter(f *testing.F, rules *sqlsplit.Rules, skipGap func(string) string) {
	f.Helper()
	f.Fuzz(func(t *testing.T, input string) {
		sp := sqlsplit.New(strings.NewReader(input), rules)
		rest := input
		for i := 0; ; i++ {
			if i > len(input) {
				t.Fatal("splitter returned more statements than input bytes")
			}
			stmt, err := sp.Next()
			if errors.Is(err, io.EOF) {
				if gap := skipGap(rest); gap != "" {
					t.Fatalf("dropped at end of input: %q", gap)
				}
				return
			}
			if err != nil {
				return
			}
			if stmt.Text == "" {
				t.Fatal("empty statement")
			}
			var ok bool
			if rest, ok = strings.CutPrefix(skipGap(rest), stmt.Text); !ok {
				t.Fatalf("statement %q isn't what comes next in the input", stmt.Text)
			}
		}
	})
}

// skipGap returns s without the whitespace, comments, terminators and byte
// order marks that it starts with.
func skipGap(s string) string {
	for {
		before := len(s)
		s = strings.TrimLeft(s, " \t\r\n\f;")
		s = strings.TrimPrefix(s, bom)
		if strings.HasPrefix(s, "--") {
			_, s, _ = strings.Cut(s, "\n")
		}
		if strings.HasPrefix(s, "/*") {
			if _, after, ok := strings.Cut(s[2:], "*/"); ok {
				s = after
			}
		}
		if len(s) == before {
			return s
		}
	}
}

// skipDuckDBGap is like skipGap, for DuckDB.
func skipDuckDBGap(s string) string {
	for {
		before := len(s)
		s = strings.TrimLeft(s, " \t\r\n\f\v;\u00a0\u202f\u205f\u2060\u3000\ufeff"+
			"\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u200b")
		if strings.HasPrefix(s, "--") {
			s = s[max(strings.IndexAny(s+"\n", "\r\n"), 0):]
		}
		if strings.HasPrefix(s, "/*") {
			depth := 1
			rest := s[2:]
			for depth > 0 && rest != "" {
				switch {
				case strings.HasPrefix(rest, "/*"):
					depth++
					rest = rest[2:]
				case strings.HasPrefix(rest, "*/"):
					depth--
					rest = rest[2:]
				default:
					rest = rest[1:]
				}
			}
			if depth == 0 {
				s = rest
			}
		}
		if len(s) == before {
			return s
		}
	}
}
