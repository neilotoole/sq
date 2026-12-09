package ast_test

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/testh/tu"
)

// concurrentSLQ is a set of SLQ queries that exercise a range of grammar
// rules, so that concurrent parses build different parts of the ANTLR DFA
// at the same time.
var concurrentSLQ = []string{
	".actor",
	"@sakila.film_actor",
	"@excel/datetime.datetime",
	".actor | .first_name, .last_name",
	".actor | where(.actor_id > 10 && .first_name == \"PENELOPE\")",
	".actor | .[0:10]",
	".actor | order_by(.last_name, .first_name-)",
	".actor | group_by(.last_name) | count",
	".actor | unique | count(.first_name):n",
	".actor | join(.film_actor, .actor_id) | .first_name:fn",
	"@sakila | .actor | left_join(.film_actor, .actor.actor_id == .film_actor.actor_id)",
	".payment | sum(.amount), avg(.amount), max(.amount)",
	".film | where(.rating == \"PG\" || .length < 60) | .title, .length * 2",
	".actor | rownum(), .first_name",
	".actor | .first_name | schema(\"public\")",
}

// startTogether runs fn in n goroutines, releasing them at once so that
// they overlap as much as possible, and waits for all of them.
func startTogether(n int, fn func(i int)) {
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		ready.Add(1)
		done.Go(func() {
			ready.Done()
			<-start
			fn(i)
		})
	}
	ready.Wait()
	close(start)
	done.Wait()
}

// TestParse_Concurrent parses SLQ from many goroutines at once. The ANTLR Go
// runtime shares its DFA cache across all parser instances and isn't safe for
// concurrent use, so before ast.Parse serialized parsing, this failed under
// -race (#1514).
//
// The race happens only while the shared DFA is still being built, so the test
// runs in a fresh process: in this one, the package's other tests have already
// warmed the DFA, and the test would pass even without the lock.
func TestParse_Concurrent(t *testing.T) {
	t.Parallel()
	if !tu.InFreshProcess(t) {
		return
	}

	startTogether(64, func(i int) {
		for j := range concurrentSLQ {
			input := concurrentSLQ[(i+j)%len(concurrentSLQ)]
			a, err := ast.Parse(nil, input)
			if !assertNoErr(t, err, input) {
				return
			}
			if a == nil {
				t.Errorf("nil AST for %q", input)
				return
			}
		}
	})
}

// TestTokenize_Concurrent runs the SLQ lexer from many goroutines at once. It
// checks that Tokenize, which doesn't take the parse lock, is safe without it.
// Like TestParse_Concurrent, it runs in a fresh process, with a cold lexer DFA.
func TestTokenize_Concurrent(t *testing.T) {
	t.Parallel()
	if !tu.InFreshProcess(t) {
		return
	}

	startTogether(64, func(i int) {
		for j := range concurrentSLQ {
			input := concurrentSLQ[(i+j)%len(concurrentSLQ)]
			if len(ast.Tokenize(input)) == 0 {
				t.Errorf("no tokens for %q", input)
				return
			}
		}
	})
}

// concurrentBadSLQ is a set of SLQ queries with syntax errors that exercise
// the lexer's error handling: rejected text, the lexer resuming at a
// character that can begin a token, and the placeholder parse.
var concurrentBadSLQ = []string{
	"@x | .日本",
	"@x | .日本 | .b",
	"@x | .t | (.<= 1)",
	"@x | .a == .&&& .b",
	"@x | .a ^ )",
	"@x | where(.a == .) )",
	"@?handle",
	`@x | ."a\日"`,
	"@x | .a.;\n@y | .b",
	"..",
}

// TestParse_ConcurrentErrors parses and tokenizes SLQ with syntax errors from
// many goroutines at once, in a fresh process, so that the first lexer error
// in the process, and its one-time setup, happen concurrently. Each result
// must match that of the same input parsed or tokenized alone.
func TestParse_ConcurrentErrors(t *testing.T) {
	t.Parallel()
	if !tu.InFreshProcess(t) {
		return
	}

	const n = 64
	gotErrs := make([][]string, n)
	gotToks := make([][][]ast.Token, n)
	startTogether(n, func(i int) {
		for j := range concurrentBadSLQ {
			input := concurrentBadSLQ[(i+j)%len(concurrentBadSLQ)]
			if i%2 == 0 {
				_, err := ast.Parse(nil, input)
				if err == nil {
					t.Errorf("no error for %q", input)
					return
				}
				gotErrs[i] = append(gotErrs[i], err.Error())
			} else {
				gotToks[i] = append(gotToks[i], ast.Tokenize(input))
			}
		}
	})

	for i := range n {
		for j := range concurrentBadSLQ {
			input := concurrentBadSLQ[(i+j)%len(concurrentBadSLQ)]
			if i%2 == 0 {
				_, err := ast.Parse(nil, input)
				require.Error(t, err)
				require.Equal(t, err.Error(), gotErrs[i][j], input)
			} else {
				require.Equal(t, ast.Tokenize(input), gotToks[i][j], input)
			}
		}
	}
}

// assertNoErr reports err via t.Errorf, which unlike require is safe to call
// from a goroutine other than the test's. It returns true if err is nil.
func assertNoErr(t *testing.T, err error, input string) bool {
	t.Helper()
	if err != nil {
		t.Errorf("%q: %v", input, err)
		return false
	}
	return true
}
