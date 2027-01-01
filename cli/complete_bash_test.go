package cli_test

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/testh/tu"
)

// bashCompleteStubs stands in for the parts of a completion that the script
// from "sq completion bash" gets from elsewhere: bash itself, the
// bash-completion package, and sq. The args are the word being completed,
// COMP_TYPE, and sq's suggestions. It prints the resulting COMPREPLY.
const bashCompleteStubs = `
typed=$1 comp_type=$2
shift 2
suggestions=("$@")

_init_completion() {
    cur=$typed
    words=(sq add "$typed")
    cword=2
}

sq() {
    printf '%s\n' "${suggestions[@]}" ":34"
}

COMP_WORDBREAKS=$' \t\n"\'><=;|&(:'
COMP_TYPE=$comp_type
__start_sq 2>/dev/null
printf '%s\n' "${COMPREPLY[@]}"
`

// TestCompletionBash_WordBreaks verifies that the script from "sq completion
// bash" returns only the part of each suggestion that bash inserts. Bash
// splits words at ":" and "=", and a location can have both.
func TestCompletionBash_WordBreaks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("On Windows, bash may be WSL's, which can't be relied on")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not available")
	}

	tr := testrun.New(t.Context(), t, nil).Hush()
	require.NoError(t, tr.Exec("completion", "bash"))
	script := tr.Out.String() + bashCompleteStubs

	// These are the values that bash gives COMP_TYPE: for Tab, and for a
	// second Tab, which only lists the suggestions.
	const (
		tab  = "9"
		list = "63"
	)

	testCases := []struct {
		name        string
		typed       string
		compType    string
		suggestions []string
		want        []string
	}{
		{
			name:        "no_break",
			typed:       "@sak",
			compType:    tab,
			suggestions: []string{"@sakila"},
			want:        []string{"@sakila"},
		},
		{
			name:        "colon",
			typed:       "sqlite3://my",
			compType:    tab,
			suggestions: []string{"sqlite3://my.db"},
			want:        []string{"//my.db"},
		},
		{
			name:        "equals",
			typed:       "dir=1/my",
			compType:    tab,
			suggestions: []string{"dir=1/my.db"},
			want:        []string{"1/my.db"},
		},
		{
			name:        "colon_equals",
			typed:       "sqlite3://dt=1/re",
			compType:    tab,
			suggestions: []string{"sqlite3://dt=1/real.db"},
			want:        []string{"1/real.db"},
		},
		{
			name:        "equals_colon",
			typed:       "sqlite3://dt=1/a:b",
			compType:    tab,
			suggestions: []string{"sqlite3://dt=1/a:b.db"},
			want:        []string{"b.db"},
		},
		{
			name:        "param_value",
			typed:       "postgres://u@h/db?sslmode=dis",
			compType:    tab,
			suggestions: []string{"postgres://u@h/db?sslmode=disable"},
			want:        []string{"disable"},
		},
		{
			name:        "param_value_escaped",
			typed:       `postgres://u@h/db\?sslmode=dis`,
			compType:    tab,
			suggestions: []string{"postgres://u@h/db?sslmode=disable"},
			want:        []string{"disable"},
		},
		{
			name:        "param_values_escaped",
			typed:       `postgres://u@h/db\?sslmode=`,
			compType:    tab,
			suggestions: []string{"postgres://u@h/db?sslmode=allow", "postgres://u@h/db?sslmode=disable"},
			want:        []string{"allow", "disable"},
		},
		{
			name:        "second_param",
			typed:       `mysql://u@h/db\?tls=true\&read`,
			compType:    tab,
			suggestions: []string{"mysql://u@h/db?tls=true&readTimeout="},
			want:        []string{`true\&readTimeout=`},
		},
		{
			// Bash inserts "true\&allow", the part that they share.
			name:        "second_params",
			typed:       `mysql://u@h/db\?tls=true\&a`,
			compType:    tab,
			suggestions: []string{"mysql://u@h/db?tls=true&allowAllFiles=", "mysql://u@h/db?tls=true&allowOldPasswords="},
			want:        []string{`true\&allowAllFiles=`, `true\&allowOldPasswords=`},
		},
		{
			name:        "second_params_list",
			typed:       `mysql://u@h/db\?tls=true\&allow`,
			compType:    list,
			suggestions: []string{"mysql://u@h/db?tls=true&allowAllFiles=", "mysql://u@h/db?tls=true&allowOldPasswords="},
			want:        []string{"true&allowAllFiles=", "true&allowOldPasswords="},
		},
		{
			// They share only what's typed, so bash inserts nothing. If they
			// were escaped, it would insert the "\" on the first Tab.
			name:        "params_nothing_to_insert",
			typed:       "sqlite3://my.db?",
			compType:    tab,
			suggestions: []string{"sqlite3://my.db?cache=", "sqlite3://my.db?mode="},
			want:        []string{"//my.db?cache=", "//my.db?mode="},
		},
		{
			name:        "space",
			typed:       `sqlite3://my\ dir=1/a`,
			compType:    tab,
			suggestions: []string{"sqlite3://my dir=1/a b.db"},
			want:        []string{`1/a\ b.db`},
		},
		{
			// Bash doesn't split at an escaped ":".
			name:        "escaped_colon",
			typed:       `sqlite3://c\:d/v`,
			compType:    tab,
			suggestions: []string{"sqlite3://c:d/vv.db"},
			want:        []string{"//c:d/vv.db"},
		},
		{
			name:        "none",
			typed:       "sqlite3://dt=1/re",
			compType:    tab,
			suggestions: nil,
			want:        nil,
		},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.name), func(t *testing.T) {
			args := append([]string{"--noprofile", "--norc", "-s", "--", tc.typed, tc.compType}, tc.suggestions...)
			cmd := exec.CommandContext(t.Context(), bash, args...)
			cmd.Stdin = strings.NewReader(script)
			got, err := cmd.CombinedOutput()
			require.NoError(t, err, string(got))
			require.Equal(t, strings.Join(tc.want, "\n"), strings.TrimSuffix(string(got), "\n"))
		})
	}
}
