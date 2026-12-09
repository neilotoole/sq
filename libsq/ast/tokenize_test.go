package ast

import (
	"runtime"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast/internal/slq"
)

func TestTokenize_Simple(t *testing.T) {
	got := Tokenize(".actor | .first_name")
	require.NotEmpty(t, got)

	// Filter to just the kinds for compactness.
	kinds := make([]TokenKind, len(got))
	texts := make([]string, len(got))
	for i, tok := range got {
		kinds[i] = tok.Kind
		texts[i] = tok.Text
	}

	require.Equal(t, []string{".actor", "|", ".first_name"}, texts)
	require.Equal(t, []TokenKind{TokenName, TokenPunc, TokenName}, kinds)
}

func TestTokenize_Handle(t *testing.T) {
	got := Tokenize("@sakila/local/sl3 | .actor")
	require.NotEmpty(t, got)
	require.Equal(t, "@sakila/local/sl3", got[0].Text)
	require.Equal(t, TokenHandle, got[0].Kind)
}

func TestTokenize_Keyword(t *testing.T) {
	got := Tokenize(".actor | sum(.id)")
	// Find the "sum" token.
	var sumTok *Token
	for i := range got {
		if got[i].Text == "sum" {
			sumTok = &got[i]
			break
		}
	}
	require.NotNil(t, sumTok, "expected to find a 'sum' token")
	require.Equal(t, TokenKeyword, sumTok.Kind)
}

func TestTokenize_Number(t *testing.T) {
	got := Tokenize(".actor | .[0:3]")
	// Find numeric tokens.
	var numCount int
	for _, tok := range got {
		if tok.Kind == TokenNumber {
			numCount++
		}
	}
	require.GreaterOrEqual(t, numCount, 1, "expected at least one number token in '.[0:3]'")
}

func TestTokenize_String(t *testing.T) {
	got := Tokenize(`.actor | .first_name == "BOB"`)
	var foundString bool
	for _, tok := range got {
		if tok.Text == `"BOB"` && tok.Kind == TokenString {
			foundString = true
			break
		}
	}
	require.True(t, foundString, "expected '\"BOB\"' to be a TokenString")
}

func TestTokenize_RuneOffsets(t *testing.T) {
	input := ".actor | gibberish"
	got := Tokenize(input)
	require.Len(t, got, 3, "expected three visible tokens")
	require.Equal(t, ".actor", got[0].Text)
	require.Equal(t, 0, got[0].Start)
	require.Equal(t, 5, got[0].Stop) // inclusive: rune 5 is 'r' of ".actor"
	require.Equal(t, "|", got[1].Text)
	require.Equal(t, 7, got[1].Start)
	require.Equal(t, 7, got[1].Stop)
	require.Equal(t, "gibberish", got[2].Text)
	require.Equal(t, 9, got[2].Start)
	require.Equal(t, 17, got[2].Stop)
}

func TestTokenize_RuneOffsets_NonASCII(t *testing.T) {
	// 'é' is a multibyte rune. Start/Stop are RUNE offsets, so tokens after
	// it must not be shifted by the extra byte: byte offsets would put '|' at
	// 8 and "gibberish" at 10.
	input := `"café" | gibberish`
	got := Tokenize(input)
	require.Len(t, got, 3, "expected three visible tokens")
	require.Equal(t, `"café"`, got[0].Text)
	require.Equal(t, 0, got[0].Start)
	require.Equal(t, 5, got[0].Stop) // inclusive: closing '"' is rune 5
	require.Equal(t, "|", got[1].Text)
	require.Equal(t, 7, got[1].Start)
	require.Equal(t, "gibberish", got[2].Text)
	require.Equal(t, 9, got[2].Start)
	require.Equal(t, 17, got[2].Stop)
}

func TestTokenize_EmptyInput(t *testing.T) {
	got := Tokenize("")
	require.Empty(t, got)
}

func TestTokenKind_String(t *testing.T) {
	require.Equal(t, "handle", TokenHandle.String())
	require.Equal(t, "keyword", TokenKeyword.String())
	require.Equal(t, "unknown", TokenUnknown.String())
	require.Equal(t, "TokenKind(999)", TokenKind(999).String())
}

func TestTokenize_CommentOmitted(t *testing.T) {
	got := Tokenize(".actor # note\n| .first_name #x")
	texts := make([]string, len(got))
	for i, tok := range got {
		texts[i] = tok.Text
	}
	require.Equal(t, []string{".actor", "|", ".first_name"}, texts)
}

// TestEndsInComment verifies endsInComment, which reports whether text
// appended to input on the same line would be part of a comment, and
// whether input lexed without error.
func TestEndsInComment(t *testing.T) {
	testCases := []struct {
		input          string
		comment, clean bool
	}{
		{input: "", clean: true},
		{input: "#", comment: true, clean: true},
		{input: "# note", comment: true, clean: true},
		{input: "@q.a # note", comment: true, clean: true},
		{input: "@q.a\n# note", comment: true, clean: true},
		{input: "@q.a # note\r", comment: true, clean: true},
		{input: ".a#x", comment: true, clean: true},
		{input: "@q.a", clean: true},
		{input: "# note\n", clean: true},
		{input: "@q.a # note\n", clean: true},
		{input: `"a # b"`, clean: true},
		{input: `@q.a | where(.b == "#")`, clean: true},
		{input: `"a #`},     // An unclosed string: not a comment.
		{input: "^ # note"}, // After a lex error, the '#' isn't reliably a comment.
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			comment, clean := endsInComment(tc.input)
			require.Equal(t, tc.comment, comment, "comment")
			require.Equal(t, tc.clean, clean, "clean")
		})
	}
}

// joinQueryArgsTests is the case table of TestJoinQueryArgs, and seeds
// FuzzJoinQueryArgs. In particular, an arg that doesn't lex cleanly, here
// because a string literal is still open, mustn't be taken as a point where
// the lexer can restart: the '#' args after it are inside the literal, not
// comments.
var joinQueryArgsTests = []struct {
	args []string
	want string
}{
	{args: []string{"@q.a", "| .b"}, want: "@q.a | .b"},
	{args: []string{"@q.a # note", "| .b"}, want: "@q.a # note\n| .b"},
	{args: []string{"@q.a # note", "", "| .b"}, want: "@q.a # note\n | .b"},
	{args: []string{"@q.a", "# note", "# more", "| .b"}, want: "@q.a # note\n# more\n| .b"},
	{args: []string{`"a #`, `b"`}, want: `"a # b"`},
	{args: []string{`"a #`, `# b`, `c"`}, want: `"a # # b c"`},
	{args: []string{`.x, "#"`, "# note", "| .b"}, want: ".x, \"#\" # note\n| .b"},
	{args: []string{`"a\"#`, `# b`, `"`, "# c", ".d"}, want: "\"a\\\"# # b \" # c\n.d"},
	{args: []string{"^ # x", "# y", ".z"}, want: "^ # x # y .z"},
	{args: []string{"@q.a # c\r", "| .b"}, want: "@q.a # c\r\n| .b"},
	{args: []string{`."a #`, `b" # c`, ".d"}, want: ".\"a # b\" # c\n.d"},
}

// TestJoinQueryArgs verifies JoinQueryArgs, which joins the query args with
// a space, or with a newline after an arg that ends inside a comment.
func TestJoinQueryArgs(t *testing.T) {
	for _, tc := range joinQueryArgsTests {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			require.Equal(t, tc.want, JoinQueryArgs(tc.args))
		})
	}
}

// naiveJoinQueryArgs is the reference for FuzzJoinQueryArgs: it does what
// JoinQueryArgs does, but lexes the whole query so far for every arg, rather
// than only after an arg with a '#', from a point where the lexer restarts.
func naiveJoinQueryArgs(args []string) string {
	var sb strings.Builder
	for i, arg := range args {
		if i > 0 {
			if comment, _ := endsInComment(sb.String()); comment {
				sb.WriteByte('\n')
			} else {
				sb.WriteByte(' ')
			}
		}
		sb.WriteString(arg)
	}
	return sb.String()
}

// fuzzArgSep separates the query args in a FuzzJoinQueryArgs input.
const fuzzArgSep = "\x1f"

// FuzzJoinQueryArgs checks that JoinQueryArgs, which lexes only part of the
// query at a time, joins the args the same as naiveJoinQueryArgs, which lexes
// all of it each time. The input is the args separated by fuzzArgSep.
func FuzzJoinQueryArgs(f *testing.F) {
	for _, tc := range joinQueryArgsTests {
		f.Add(strings.Join(tc.args, fuzzArgSep))
	}

	f.Fuzz(func(t *testing.T, s string) {
		args := strings.Split(s, fuzzArgSep)
		require.Equal(t, naiveJoinQueryArgs(args), JoinQueryArgs(args), "args %q", args)
	})
}

// TestTokenize_ResumesAtFailedOnChar verifies that Tokenize, like the
// parser's lexer, resumes at a failed-on character that can begin a token:
// in ".<=", the '.' is rejected and "<=" is still one token, so that
// colorized error output matches what the parser saw.
func TestTokenize_ResumesAtFailedOnChar(t *testing.T) {
	got := Tokenize(`@x | where(.<= 2)`)
	var texts []string
	for _, tok := range got {
		texts = append(texts, tok.Text)
	}
	require.Equal(t, []string{"@x", "|", "where", "(", "<=", "2", ")"}, texts)
	require.Equal(t, 12, got[4].Start)
	require.Equal(t, 13, got[4].Stop)
}

// TestTokenize_LexErrorAllocs verifies that a lex error, here a '^' that no
// token can begin with, doesn't make Tokenize copy its whole input: the
// allocations are about those for the same input without the error.
func TestTokenize_LexErrorAllocs(t *testing.T) {
	big := "@x | .a # " + strings.Repeat("a", 1<<20)
	_ = Tokenize("^ " + big) // Warm up, so that one-time costs aren't measured.
	allocs := func(input string) uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_ = Tokenize(input)
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}

	clean, withErr := allocs(big), allocs("^ "+big)
	require.Less(t, float64(withErr)/float64(clean), 1.5,
		"without error: %d bytes; with error: %d bytes", clean, withErr)
}

// TestCanBeginToken verifies canBeginToken for runes that begin a token,
// complete or not, and for runes that no token can begin with.
func TestCanBeginToken(t *testing.T) {
	testCases := []struct {
		r    rune
		want bool
	}{
		{'.', true},
		{'<', true},
		{')', true},
		{';', true},
		{'"', true},
		{'$', true},
		{'@', true},
		{'#', true},
		{' ', true},
		{'a', true},
		{'1', true},
		{'=', true},
		{'!', true},
		{'\n', true},
		{'\t', true},
		{'\r', true},
		{'^', false},
		{'?', false},
		{0, false},
		{'日', false},
		{'\u0301', false},
		{'\u00a0', false},
		{'\ufffd', false},
		{'\U0001f600', false},
		{-1, false},
		{unicode.MaxRune + 1, false},
	}
	for _, tc := range testCases {
		require.Equal(t, tc.want, canBeginToken(tc.r), "rune %q", tc.r)
	}
}

// TestCanBeginToken_NonASCII verifies, against the lexer itself, that no
// non-ASCII rune can begin a token, which canBeginToken assumes. The grammar
// would have to change for one to. With -short, it checks a sample: all of
// Latin-1, and every 97th rune beyond.
func TestCanBeginToken_NonASCII(t *testing.T) {
	stride := rune(1)
	if testing.Short() {
		stride = 97
	}
	for r := rune(utf8.RuneSelf); r <= unicode.MaxRune; r++ {
		if r > 0xff && (r-0x100)%stride != 0 {
			continue
		}
		if utf8.ValidRune(r) && lexerCanBeginToken(r) {
			t.Fatalf("rune %U can begin a token: canBeginToken must account for it", r)
		}
	}
}

// TestCanBeginToken_FirstCharSet verifies canBeginToken against the lexer's
// ATN, which gives the set of characters that any token can begin with. That
// set must be all ASCII, as canBeginToken assumes, and match its answers.
// Unlike TestCanBeginToken_NonASCII, it's exact for every rune with -short,
// so a grammar change that lets a token begin with a non-ASCII character
// fails in every test run.
func TestCanBeginToken_FirstCharSet(t *testing.T) {
	atn := slq.NewSLQLexer(nil).GetATN()
	set := atn.NextTokens(atn.DecisionToState[0], nil)

	var first [utf8.RuneSelf]bool
	for _, iv := range set.GetIntervals() {
		// An interval's Stop is exclusive.
		require.LessOrEqual(t, iv.Stop, utf8.RuneSelf,
			"a token can begin with a non-ASCII character, in %v", iv)
		for c := max(iv.Start, 0); c < iv.Stop; c++ {
			first[c] = true
		}
	}
	for r := range first {
		require.Equal(t, first[r], canBeginToken(rune(r)), "rune %q", rune(r))
	}
}

// TestCanBeginToken_NoAllocs verifies that canBeginToken neither builds a
// lexer nor keeps anything for a rune it hasn't seen, so that input with many
// distinct runes doesn't grow a cache.
func TestCanBeginToken_NoAllocs(t *testing.T) {
	r := rune(0x4e00)
	allocs := testing.AllocsPerRun(1000, func() {
		_ = canBeginToken(r)
		r++
	})
	require.Zero(t, allocs)
}
