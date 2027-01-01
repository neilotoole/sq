package versioncheck_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/buildinfo"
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

func TestBuildAllows(t *testing.T) {
	t.Parallel()

	const (
		release  = "v0.58.2"
		enabled  = buildinfo.UpdateCheckEnabled
		disabled = buildinfo.UpdateCheckDisabled
	)

	testCases := []struct {
		name        string
		setting     string
		version     string
		ch          versioncheck.Channel
		inContainer bool
		wantOK      bool
		wantReason  string
	}{
		{name: "enabled", setting: enabled, version: release, ch: versioncheck.ChannelUnknown, wantOK: true},
		{name: "enabled_apt", setting: enabled, version: release, ch: versioncheck.ChannelApt, wantOK: true},
		{name: "enabled_homebrew", setting: enabled, version: release, ch: versioncheck.ChannelHomebrew, wantOK: true},
		{name: "unset_homebrew", setting: "", version: release, ch: versioncheck.ChannelHomebrew, wantOK: true},
		{
			name: "unset_apt", setting: "", version: release, ch: versioncheck.ChannelApt,
			wantReason: "not turned on in this build",
		},
		{
			name: "unset_unknown", setting: "", version: release, ch: versioncheck.ChannelUnknown,
			wantReason: "not turned on in this build",
		},
		{
			name: "disabled_homebrew", setting: disabled, version: release, ch: versioncheck.ChannelHomebrew,
			wantReason: "turned off in this build",
		},
		{
			name: "dev_enabled", setting: enabled, version: "v0.58.2-3-gabc1234", ch: versioncheck.ChannelUnknown,
			wantReason: "development build",
		},
		{
			name: "dev_before_disabled", setting: disabled, version: "", ch: versioncheck.ChannelUnknown,
			wantReason: "development build",
		},
		{
			name: "nix_enabled", setting: enabled, version: release, ch: versioncheck.ChannelNix,
			wantReason: "Nix install",
		},
		{
			name: "image_enabled", setting: enabled, version: release, ch: versioncheck.ChannelImage, inContainer: true,
			wantReason: "container",
		},
		{
			name: "container_apt_enabled", setting: enabled, version: release, ch: versioncheck.ChannelApt, inContainer: true,
			wantReason: "container",
		},
		{
			name: "container_homebrew_unset", setting: "", version: release, ch: versioncheck.ChannelHomebrew, inContainer: true,
			wantReason: "container",
		},
		{
			name: "unrecognized", setting: "yes", version: release, ch: versioncheck.ChannelHomebrew,
			wantReason: `unrecognized build setting "yes"`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ok, reason := versioncheck.BuildAllows(tc.setting, tc.version, tc.ch, tc.inContainer)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantReason, reason)
		})
	}
}

func TestUserAllows(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name       string
		env        map[string]string
		optEnabled bool
		wantOK     bool
		wantReason string
	}{
		{name: "defaults", optEnabled: true, wantOK: true},
		{name: "envar_empty", env: map[string]string{versioncheck.EnvarNoUpdateCheck: ""}, optEnabled: true, wantOK: true},
		{
			name: "envar_1", env: map[string]string{versioncheck.EnvarNoUpdateCheck: "1"}, optEnabled: true,
			wantReason: versioncheck.EnvarNoUpdateCheck,
		},
		{
			name: "envar_0", env: map[string]string{versioncheck.EnvarNoUpdateCheck: "0"}, optEnabled: true,
			wantReason: versioncheck.EnvarNoUpdateCheck,
		},
		{name: "option_false", optEnabled: false, wantReason: "update.check is false"},
		{
			name: "envar_wins", env: map[string]string{versioncheck.EnvarNoUpdateCheck: "true"}, optEnabled: false,
			wantReason: versioncheck.EnvarNoUpdateCheck,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ok, reason := versioncheck.UserAllows(envFunc(tc.env), tc.optEnabled)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantReason, reason)
		})
	}
}

func TestInvocationAllows(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		command string
		mod     func(inv *versioncheck.Invocation)
		want    bool
	}{
		{name: "ls", command: "sq ls", want: true},
		{name: "query", command: "sq slq", want: true},
		{name: "similar_name", command: "sq versionx", want: true},
		{name: "version", command: "sq version"},
		{name: "help", command: "sq help"},
		{name: "completion", command: "sq completion bash"},
		{name: "man", command: "sq man"},
		{name: "skill", command: "sq skill"},
		{name: "skill_install", command: "sq skill install"},
		{name: "explore", command: "sq explore"},
		{name: "config_set", command: "sq config set"},
		{name: "config_edit", command: "sq config edit"},
		{name: "theme_browse", command: "sq config theme browse"},
		{name: "cache_clear", command: "sq cache clear"},
		{name: "cache_stat", command: "sq cache stat"},
		{name: "command_group", command: "sq tbl", mod: func(inv *versioncheck.Invocation) { inv.Help = true }},
		{name: "version_flag", command: "sq ls", mod: func(inv *versioncheck.Invocation) { inv.Version = true }},
		{name: "completing", command: "sq ls", mod: func(inv *versioncheck.Invocation) { inv.Completing = true }},
		{name: "stdout_piped", command: "sq ls", mod: func(inv *versioncheck.Invocation) { inv.StdoutTerminal = false }},
		{
			name: "stderr_redirected", command: "sq ls",
			mod: func(inv *versioncheck.Invocation) { inv.StderrTerminal = false },
		},
		{
			name: "ci", command: "sq ls",
			mod: func(inv *versioncheck.Invocation) { inv.Getenv = envFunc(map[string]string{"CI": "true"}) },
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
			}
			if tc.mod != nil {
				tc.mod(&inv)
			}
			require.Equal(t, tc.want, versioncheck.InvocationAllows(inv))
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
