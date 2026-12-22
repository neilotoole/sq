package tablew_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/hostinfo"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
)

func TestVersionWriter_verbose_latestVersion(t *testing.T) {
	t.Parallel()

	bi := buildinfo.Info{
		Version:   "v0.53.0",
		Commit:    "abc123",
		Timestamp: time.Date(2026, 5, 26, 1, 21, 12, 0, time.UTC),
	}
	hi := hostinfo.Info{
		Platform:       "darwin",
		Arch:           "arm64",
		Kernel:         "Darwin",
		KernelVersion:  "25.5.0",
		Variant:        "macOS",
		VariantVersion: "26.5.1",
	}

	testCases := []struct {
		name   string
		latest string
		want   string
	}{
		{name: "newer", latest: "v0.54.0", want: "Latest version:        v0.54.0 available\n"},
		{name: "same", latest: "v0.53.0", want: "Latest version:        v0.53.0\n"},
		{name: "older", latest: "v0.52.0", want: "Latest version:        v0.52.0\n"},
		{name: "unknown", latest: "", want: "Latest version:        unknown\n"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			buf := &bytes.Buffer{}
			pr := output.NewPrinting()
			pr.Verbose = true
			pr.EnableColor(false)

			err := tablew.NewVersionWriter(buf, pr).Version(bi, tc.latest, hi)
			require.NoError(t, err)

			got := buf.String()
			require.Contains(t, got, tc.want)
			require.NotContains(t, got, "\x1b[")
		})
	}

	t.Run("newer_color", func(t *testing.T) {
		t.Parallel()

		buf := &bytes.Buffer{}
		pr := output.NewPrinting()
		pr.Verbose = true
		pr.EnableColor(true)

		err := tablew.NewVersionWriter(buf, pr).Version(bi, "v0.54.0", hi)
		require.NoError(t, err)

		got := buf.String()
		require.Contains(t, got, pr.UpdateAvailable.Sprint("v0.54.0 available"))
	})
}
