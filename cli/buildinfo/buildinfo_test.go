package buildinfo_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/buildinfo"
)

func TestInfo_OlderThan(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		version   string
		wantOlder bool // Older than v0.58.2?
	}{
		{version: "", wantOlder: true},
		{version: buildinfo.DefaultVersion, wantOlder: true},
		{version: "v0.58.1", wantOlder: true},
		{version: "v0.58.2"},
		{version: "v0.59.0"},
		{version: "v0.58.1-7-gabc1234", wantOlder: true},
		{version: "v0.58.2-7-gabc1234"},
		{version: "v0.58.2-7-gabc1234-dirty"},
		{version: "v0.58.2-dirty"},
	}

	for _, tc := range testCases {
		t.Run(tc.version, func(t *testing.T) {
			t.Parallel()
			bi := buildinfo.Info{Version: tc.version}
			require.Equal(t, tc.wantOlder, bi.OlderThan("v0.58.2"))
		})
	}
}
