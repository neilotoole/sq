package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestJoinQueryArgs verifies joinQueryArgs, which joins the query args with
// a space, or with a newline after an arg that ends inside a comment. In
// particular, an arg that doesn't lex cleanly, here because a string literal
// is still open, mustn't be taken as a point where the lexer can restart:
// the '#' args after it are inside the literal, not comments.
func TestJoinQueryArgs(t *testing.T) {
	testCases := []struct {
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
	}

	for _, tc := range testCases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			require.Equal(t, tc.want, joinQueryArgs(tc.args))
		})
	}
}
