package updatecheck_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/updatecheck"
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
			require.Equal(t, tc.want, updatecheck.IsDevVersion(tc.version))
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
		{name: "envar_empty", env: map[string]string{updatecheck.EnvarNoUpdateCheck: ""}, optEnabled: true, wantOK: true},
		{
			name: "envar_1", env: map[string]string{updatecheck.EnvarNoUpdateCheck: "1"}, optEnabled: true,
			wantReason: updatecheck.EnvarNoUpdateCheck,
		},
		{
			name: "envar_0", env: map[string]string{updatecheck.EnvarNoUpdateCheck: "0"}, optEnabled: true,
			wantReason: updatecheck.EnvarNoUpdateCheck,
		},
		{name: "option_false", optEnabled: false, wantReason: "update.check is false"},
		{
			name: "envar_wins", env: map[string]string{updatecheck.EnvarNoUpdateCheck: "true"}, optEnabled: false,
			wantReason: updatecheck.EnvarNoUpdateCheck,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ok, reason := updatecheck.UserAllows(envFunc(tc.env), tc.optEnabled)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantReason, reason)
		})
	}
}

func TestIsCI(t *testing.T) {
	t.Parallel()

	require.False(t, updatecheck.IsCI(envFunc(nil)))
	require.False(t, updatecheck.IsCI(envFunc(map[string]string{"CI": ""})))
	require.True(t, updatecheck.IsCI(envFunc(map[string]string{"CI": "true"})))
	require.True(t, updatecheck.IsCI(envFunc(map[string]string{"GITHUB_ACTIONS": "true"})))
	require.True(t, updatecheck.IsCI(envFunc(map[string]string{"JENKINS_URL": "http://ci"})))
}
