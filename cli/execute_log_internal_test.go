package cli

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/run"
)

// TestLogCommand verifies that the "EXECUTE" log line carries only
// command names, never an operand or flag that may hold a secret.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestLogCommand(t *testing.T) {
	const secret = "S3CRET"

	testCases := []struct {
		name string
		args []string
		want string
	}{
		{name: "empty", args: nil, want: "slq"},
		{
			name: "add_location_with_password",
			args: []string{"add", "--handle", "@pg", "postgres://alice:" + secret + "@host/db"},
			want: "add",
		},
		{
			name: "add_attached_short_flag_value",
			args: []string{"add", "-n@" + secret, "postgres://alice@host/db"},
			want: "add",
		},
		{
			name: "leading_flag_before_command",
			args: []string{"--json", "add", "postgres://alice:" + secret + "@host/db"},
			want: "add",
		},
		{
			name: "keyring_create_value",
			args: []string{"config", "keyring", "create", "pg/prod", secret},
			want: "config keyring create",
		},
		{
			name: "keyring_create_dash_value_after_terminator",
			args: []string{"config", "keyring", "create", "pg/prod", "--", "-" + secret},
			want: "config keyring create",
		},
		{
			name: "keyring_update_dash_value",
			args: []string{"config", "keyring", "update", "pg/prod", "-" + secret},
			want: "config keyring update",
		},
		{
			name: "mistyped_command",
			args: []string{"confg", "keyring", "create", "pg/prod", secret},
			want: "slq",
		},
		{
			name: "unknown_leading_flag",
			args: []string{"--no-such", "config", "keyring", "create", "pg/prod", secret},
			want: "slq",
		},
		{
			name: "help_with_location",
			args: []string{"help", "add", "postgres://alice:" + secret + "@host/db"},
			want: "help",
		},
		{
			name: "completion_script",
			args: []string{"completion", "zsh"},
			want: "completion zsh",
		},
		{
			name: "completion_script_after_flag",
			args: []string{"--monochrome", "completion", "zsh"},
			want: "completion zsh",
		},
		{
			name: "arg_value_is_command_name",
			args: []string{"--arg", "name", "completion", "$name"},
			want: "slq",
		},
		{
			name: "arg_flag_before_cmd",
			args: []string{"--arg", "name", secret, "inspect", "@sakila"},
			want: "slq",
		},
		{
			name: "argjson_flag_before_cmd",
			args: []string{"--argjson", "name", secret, "inspect", "@sakila"},
			want: "slq",
		},
		{
			name: "complete_arg_value_is_command_name",
			args: []string{"__complete", "--arg", "name", "ls", ""},
			want: "__complete",
		},
		{
			name: "complete_no_word",
			args: []string{"__complete"},
			want: "__complete",
		},
		{
			name: "complete_cmd_name_word",
			args: []string{"__complete", "--json", "completion"},
			want: "__complete",
		},
		{
			name: "complete_add_partial_location",
			args: []string{"__complete", "add", "postgres://alice:" + secret},
			want: "__complete add",
		},
		{
			name: "complete_nodesc_keyring_value",
			args: []string{"__completeNoDesc", "config", "keyring", "create", "pg/prod", secret},
			want: "__completeNoDesc config keyring create",
		},
		{
			name: "complete_slq_partial",
			args: []string{"__complete", "@sak"},
			want: "__complete",
		},
		{
			name: "slq_query",
			args: []string{"@sakila.actor", "--json"},
			want: "slq",
		},
		{
			name: "slq_arg_value",
			args: []string{"@pg.actor", "--arg", "pw", secret},
			want: "slq",
		},
		{
			name: "slq_location_given_by_mistake",
			args: []string{"postgres://alice:" + secret + "@host/db"},
			want: "slq",
		},
		{
			name: "sql_query_operand",
			args: []string{"sql", "--src", "@pg", "SELECT '" + secret + "'"},
			want: "sql",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			rootCmd, _ := newCommandTree(&run.Run{Out: io.Discard, ErrOut: io.Discard})
			got := logCommand(rootCmd, tc.args)
			require.Equal(t, tc.want, got)
			require.NotContains(t, got, secret)
		})
	}
}
