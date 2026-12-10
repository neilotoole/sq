package cli

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/run"
)

// TestLogArgs verifies that the "EXECUTE" log line never carries
// operands or flag values that may hold secrets.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestLogArgs(t *testing.T) {
	const secret = "s3cr3tVALUE"

	testCases := []struct {
		name string
		args []string
		want string
	}{
		{name: "empty", args: nil, want: ""},
		{
			name: "add_location_with_password",
			args: []string{"add", "--handle", "@pg", "postgres://alice:" + secret + "@host/db"},
			want: "add --handle",
		},
		{
			name: "add_flag_value_inline",
			args: []string{"add", "postgres://alice:" + secret + "@host/db", "--handle=@pg"},
			want: "add --handle",
		},
		{
			name: "keyring_create_value",
			args: []string{"config", "keyring", "create", "pg/prod", secret},
			want: "config keyring create",
		},
		{
			name: "keyring_update_value",
			args: []string{"config", "keyring", "update", "pg/prod", secret},
			want: "config keyring update",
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
			want: "@sakila.actor --json",
		},
		{
			name: "slq_location_given_by_mistake",
			args: []string{"postgres://alice:" + secret + "@host/db"},
			want: "postgres://alice:xxxxx@host/db",
		},
		{
			name: "sql_query_operand",
			args: []string{"sql", "--src", "@pg", "SELECT '" + secret + "'"},
			want: "sql --src",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			rootCmd := newCommandTree(&run.Run{Out: io.Discard, ErrOut: io.Discard})
			got := logArgs(rootCmd, tc.args)
			require.Equal(t, tc.want, got)
			require.NotContains(t, got, secret)
		})
	}
}
