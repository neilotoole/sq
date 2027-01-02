package versioncheck_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/versioncheck"
)

func envFunc(m map[string]string) func(string) string {
	return func(key string) string { return m[key] }
}

func TestIsDevVersion(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		version string
		want    bool
	}{
		{version: "", want: true},
		{version: "v0.0.0-dev", want: true},
		{version: "v0.58.2-7-gabc1234", want: true},
		{version: "v0.58.2-dev", want: true},
		{version: "v0.58.2+meta", want: true},
		{version: "0.58.2", want: true},
		{version: "garbage", want: true},
		{version: "v0.58.2", want: false},
		{version: "v1.0.0", want: false},
	}

	for _, tc := range testCases {
		t.Run(tc.version, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, versioncheck.IsDevVersion(tc.version))
		})
	}
}

func TestInvocationAllows(t *testing.T) {
	t.Parallel()

	const excluded = "excluded command"

	testCases := []struct {
		name    string
		command string
		mod     func(inv *versioncheck.Invocation)
		// wantReason is empty if the command may check.
		wantReason string
	}{
		{name: "ls", command: "sq ls"},
		{name: "query", command: "sq slq"},
		{name: "similar_name", command: "sq versionx"},
		{name: "version", command: "sq version", wantReason: excluded},
		{name: "help", command: "sq help", wantReason: excluded},
		{name: "completion", command: "sq completion bash", wantReason: excluded},
		{name: "man", command: "sq man", wantReason: excluded},
		{name: "skill", command: "sq skill", wantReason: excluded},
		{name: "skill_install", command: "sq skill install", wantReason: excluded},
		{name: "explore", command: "sq explore", wantReason: excluded},
		{name: "config_set", command: "sq config set", wantReason: excluded},
		{name: "config_edit", command: "sq config edit", wantReason: excluded},
		{name: "theme_browse", command: "sq config theme browse", wantReason: excluded},
		{name: "cache_clear", command: "sq cache clear", wantReason: excluded},
		{name: "cache_stat", command: "sq cache stat", wantReason: excluded},
		{
			name: "command_group", command: "sq tbl", wantReason: "command only prints help",
			mod: func(inv *versioncheck.Invocation) { inv.Help = true },
		},
		{
			name: "version_flag", command: "sq ls", wantReason: "--version",
			mod: func(inv *versioncheck.Invocation) { inv.Version = true },
		},
		{
			name: "completing", command: "sq ls", wantReason: "shell completion",
			mod: func(inv *versioncheck.Invocation) { inv.Completing = true },
		},
		{
			name: "stdout_piped", command: "sq ls", wantReason: "stdout is not a terminal",
			mod: func(inv *versioncheck.Invocation) { inv.StdoutTerminal = false },
		},
		{
			name: "stderr_redirected", command: "sq ls", wantReason: "stderr is not a terminal",
			mod: func(inv *versioncheck.Invocation) { inv.StderrTerminal = false },
		},
		{
			name: "ci", command: "sq ls", wantReason: "CI",
			mod: func(inv *versioncheck.Invocation) { inv.Getenv = envFunc(map[string]string{"CI": "true"}) },
		},
		{
			name: "script", command: "sq ls", wantReason: "not the process group leader",
			mod: func(inv *versioncheck.Invocation) { inv.GroupLeader = false },
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			inv := versioncheck.Invocation{
				Getenv:         envFunc(nil),
				Command:        tc.command,
				StdoutTerminal: true,
				StderrTerminal: true,
				GroupLeader:    true,
			}
			if tc.mod != nil {
				tc.mod(&inv)
			}
			allowed, reason := versioncheck.InvocationAllows(inv)
			require.Equal(t, tc.wantReason, reason)
			require.Equal(t, tc.wantReason == "", allowed)
		})
	}
}

func TestIsCI(t *testing.T) {
	t.Parallel()

	require.False(t, versioncheck.IsCI(envFunc(nil)))
	require.False(t, versioncheck.IsCI(envFunc(map[string]string{"CI": ""})))
	require.True(t, versioncheck.IsCI(envFunc(map[string]string{"CI": "true"})))
	require.True(t, versioncheck.IsCI(envFunc(map[string]string{"GITHUB_ACTIONS": "true"})))
	require.True(t, versioncheck.IsCI(envFunc(map[string]string{"JENKINS_URL": "http://ci"})))
}
