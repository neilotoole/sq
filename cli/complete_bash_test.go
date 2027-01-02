package cli_test

import (
	"cmp"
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
// COMP_TYPE, COMP_WORDBREAKS, the directive from sq, and the suggestions. In
// the word, "|" marks the cursor, if it isn't at the end. The suggestions are
// from sq or, if the directive is 8 or 16 (complete file or directory names),
// from _filedir. It prints each element of the resulting COMPREPLY in brackets.
const bashCompleteStubs = `
typed=$1 comp_type=$2 wordbreaks=$3 sq_directive=$4
shift 4
suggestions=("$@")

_init_completion() {
    cur=${typed%|*}
    words=(sq add "${typed/|/}")
    cword=2
}

sq() {
    [[ $sq_directive == 8 || $sq_directive == 16 ]] || printf '%s\n' "${suggestions[@]}"
    printf ':%s\n' "$sq_directive"
}

_filedir() {
    COMPREPLY=("${suggestions[@]}")
}

# The builtin works only when bash calls the function.
compopt() {
    :
}

COMP_WORDBREAKS=$wordbreaks
COMP_TYPE=$comp_type
__start_sq
for reply in "${COMPREPLY[@]}"; do
    printf '[%s]\n' "$reply"
done
`

// TestCompletionBash_WordBreaks verifies that the script from "sq completion
// bash" returns only the part of each suggestion that bash inserts. Bash
// splits words at ":" and "=", and a location can have both.
func TestCompletionBash_WordBreaks(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("On Windows, bash may be WSL's, which can't be relied on")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not available")
	}

	major, err := exec.CommandContext(t.Context(), bash, "-c", "echo $BASH_VERSINFO").Output()
	require.NoError(t, err)
	isBash3 := strings.TrimSpace(string(major)) == "3"

	tr := testrun.New(t.Context(), t, nil).Hush()
	require.NoError(t, tr.Exec("completion", "bash"))
	script := tr.Out.String() + bashCompleteStubs

	const (
		// These are values that bash gives COMP_TYPE: for Tab, for a second
		// Tab, which only lists the suggestions, for menu-complete, and for
		// insert-completions.
		tab    = "9"
		list   = "63"
		menu   = "37"
		insert = "42"

		// This is bash's default COMP_WORDBREAKS, without the "@". The
		// bash-completion package turns off the option that adds it.
		defaultBreaks = " \t\n\"'><=;|&(:"
	)

	testCases := []struct {
		name        string
		notBash3    bool // Cobra's part of the script fails in bash 3.2.
		typed       string
		compType    string
		breaks      string // Default is defaultBreaks.
		directive   string // Default is "34": NoSpace and KeepOrder.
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
			// Bash inserts the part that they share, so the "\&" must be kept.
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
			// They share only what's typed, so bash must insert nothing.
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
			name:        "escaped_backslash",
			typed:       `sqlite3://a\\=b/v`,
			compType:    tab,
			suggestions: []string{`sqlite3://a\=b/vv.db`},
			want:        []string{"b/vv.db"},
		},
		{
			// Nor at a quoted one.
			name:        "single_quotes",
			typed:       "postgres://u:'p=w'@h/db?sslm",
			compType:    tab,
			suggestions: []string{"postgres://u:p=w@h/db?sslmode="},
			want:        []string{`p=w@h/db\?sslmode=`},
		},
		{
			name:        "double_quotes",
			typed:       `mysql://u@h/"db?tls=true&parseTime"=t`,
			compType:    tab,
			suggestions: []string{"mysql://u@h/db?tls=true&parseTime=true"},
			want:        []string{"true"},
		},
		{
			name:        "double_quotes_escape",
			typed:       `postgres://u:"a\"b:"@h/db?sslmode=dis`,
			compType:    tab,
			suggestions: []string{`postgres://u:a"b:@h/db?sslmode=disable`},
			want:        []string{"disable"},
		},
		{
			name:        "double_quotes_backslash",
			notBash3:    true,
			typed:       `postgres://u:"a\b:"@h/db?sslmode=dis`,
			compType:    tab,
			suggestions: []string{`postgres://u:a\b:@h/db?sslmode=disable`},
			want:        []string{"disable"},
		},
		{
			name:        "not_word_break",
			typed:       "postgres://u@h/db?sslmode=dis",
			compType:    tab,
			breaks:      ":",
			suggestions: []string{"postgres://u@h/db?sslmode=disable"},
			want:        []string{`//u@h/db\?sslmode=disable`},
		},
		{
			// If they were escaped, bash would insert "report\", because
			// they'd share the "\" too.
			name:        "differ_at_special_chars",
			typed:       "sqlite3://re",
			compType:    tab,
			suggestions: []string{"sqlite3://report 1.db", "sqlite3://report(2).db"},
			want:        []string{"//report 1.db", "//report(2).db"},
		},
		{
			// Cobra has escaped these already.
			name:        "menu_complete",
			notBash3:    true,
			typed:       `mysql://u@h/db\?tls=true\&a`,
			compType:    menu,
			suggestions: []string{"mysql://u@h/db?tls=true&allowAllFiles=", "mysql://u@h/db?tls=true&allowOldPasswords="},
			want:        []string{`true\&allowAllFiles=`, `true\&allowOldPasswords=`},
		},
		{
			name:        "insert_completions",
			notBash3:    true,
			typed:       `mysql://u@h/db\?tls=true\&a`,
			compType:    insert,
			suggestions: []string{"mysql://u@h/db?tls=true&allowAllFiles=", "mysql://u@h/db?tls=true&allowOldPasswords="},
			want:        []string{`true\&allowAllFiles=`, `true\&allowOldPasswords=`},
		},
		{
			// Bash escapes file and directory names itself.
			name:        "files",
			typed:       `./my\ f`,
			compType:    tab,
			directive:   "8",
			suggestions: []string{"./my file1", "./my file2"},
			want:        []string{"./my file1", "./my file2"},
		},
		{
			name:        "directories",
			typed:       `./my\ d`,
			compType:    tab,
			directive:   "16",
			suggestions: []string{"./my dir1", "./my dir2"},
			want:        []string{"./my dir1", "./my dir2"},
		},
		{
			name:        "single_quotes_backslash",
			notBash3:    true,
			typed:       `postgres://u:'a\$'b:c@h/db?sslmode=dis`,
			compType:    tab,
			suggestions: []string{`postgres://u:a\$b:c@h/db?sslmode=disable`},
			want:        []string{"disable"},
		},
		{
			name:        "double_quotes_escapes",
			notBash3:    true,
			typed:       "postgres://u:\"a\\$b\\`c\\\\d:\"@h/db?sslmode=dis",
			compType:    tab,
			suggestions: []string{"postgres://u:a$b`c\\d:@h/db?sslmode=disable"},
			want:        []string{"disable"},
		},
		{
			// Bash replaces the text after the opening quote, and escapes
			// would be literal there.
			name:        "in_single_quotes",
			notBash3:    true,
			typed:       "'mysql://u@h/db?tls=true&a|'",
			compType:    tab,
			suggestions: []string{"mysql://u@h/db?tls=true&allowAllFiles=", "mysql://u@h/db?tls=true&allowOldPasswords="},
			want:        []string{"mysql://u@h/db?tls=true&allowAllFiles=", "mysql://u@h/db?tls=true&allowOldPasswords="},
		},
		{
			name:        "in_double_quotes",
			notBash3:    true,
			typed:       `"mysql://u:a\"b@h/db?a|"`,
			compType:    tab,
			suggestions: []string{`mysql://u:a"b@h/db?allowAllFiles=`, `mysql://u:a"b@h/db?allowOldPasswords=`},
			want:        []string{`mysql://u:a\"b@h/db?allowAllFiles=`, `mysql://u:a\"b@h/db?allowOldPasswords=`},
		},
		{
			name:        "in_quotes_after_break",
			notBash3:    true,
			typed:       "sqlite3://dt=1/'re|'",
			compType:    tab,
			suggestions: []string{"sqlite3://dt=1/real.db", "sqlite3://dt=1/rest.db"},
			want:        []string{"real.db", "rest.db"},
		},
		{
			name:        "quote_in_quotes",
			typed:       `postgres://u:"p'w:x"@h/db?sslmode=dis`,
			compType:    tab,
			suggestions: []string{"postgres://u:p'w:x@h/db?sslmode=disable"},
			want:        []string{"disable"},
		},
		{
			name:        "in_quotes_after_break_single",
			notBash3:    true,
			typed:       "sqlite3://dt=1/'re|'",
			compType:    tab,
			suggestions: []string{"sqlite3://dt=1/real.db"},
			want:        []string{"real.db"},
		},
		{
			name:        "glob_chars",
			typed:       `sqlite3://[a]\*=1/\[b]\ r`,
			compType:    tab,
			suggestions: []string{"sqlite3://[a]*=1/[b] r1.db", "sqlite3://[a]*=1/[b] r2.db"},
			want:        []string{`1/\[b]\ r1.db`, `1/\[b]\ r2.db`},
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
			t.Parallel()

			if tc.notBash3 && isBash3 {
				t.Skip("Cobra's part of the script fails in bash 3.2")
			}
			args := []string{
				"--noprofile", "--norc", "-s", "--",
				tc.typed, tc.compType, cmp.Or(tc.breaks, defaultBreaks), cmp.Or(tc.directive, "34"),
			}
			cmd := exec.CommandContext(t.Context(), bash, append(args, tc.suggestions...)...)
			cmd.Stdin = strings.NewReader(script)
			got, err := cmd.CombinedOutput()
			require.NoError(t, err, string(got))

			var want strings.Builder
			for _, s := range tc.want {
				want.WriteString("[" + s + "]\n")
			}
			require.Equal(t, want.String(), string(got))
		})
	}
}

// TestCompletionBash_ParentHelp verifies that changing the "completion bash"
// command doesn't add the global flags to the help for "completion".
func TestCompletionBash_ParentHelp(t *testing.T) {
	tr := testrun.New(t.Context(), t, nil).Hush()
	require.NoError(t, tr.Exec("help", "--json"))
	require.Contains(t, tr.Out.String(), `"usage": "sq completion"`)
}
