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

	f.Fuzz(func(t *testing.T, input string) {
		sp := sqlsplit.New(strings.NewReader(input), sqlsplit.SQLite())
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
