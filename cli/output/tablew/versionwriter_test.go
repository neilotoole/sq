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

func TestVersionWriter_text(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		version string
		ui      output.UpdateInfo
		want    string
	}{
		{
			name: "check_newer", version: "v0.53.0",
			ui:   output.UpdateInfo{Latest: "v0.54.0", Check: true},
			want: "sq v0.53.0    Update available: v0.54.0\n",
		},
		{
			name: "check_same", version: "v0.53.0",
			ui:   output.UpdateInfo{Latest: "v0.53.0", Check: true},
			want: "sq v0.53.0    Latest version\n",
		},
		{
			name: "check_dev_ahead", version: "v0.53.0-7-gabc1234",
			ui:   output.UpdateInfo{Latest: "v0.53.0", Check: true},
			want: "sq v0.53.0-7-gabc1234    Latest version: v0.53.0\n",
		},
		{
			name: "notify_newer", version: "v0.53.0",
			ui:   output.UpdateInfo{Latest: "v0.54.0", Notify: true},
			want: "sq v0.53.0    Update available: v0.54.0\n",
		},
		{
			name: "notify_same", version: "v0.53.0",
			ui:   output.UpdateInfo{Latest: "v0.53.0", Notify: true},
			want: "sq v0.53.0\n",
		},
		{name: "default", version: "v0.53.0", want: "sq v0.53.0\n"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			buf := &bytes.Buffer{}
			pr := output.NewPrinting()
			pr.EnableColor(false)
			err := tablew.NewVersionWriter(buf, pr).Version(buildinfo.Info{Version: tc.version}, tc.ui, hostinfo.Info{})
			require.NoError(t, err)
			require.Equal(t, tc.want, buf.String())
		})
	}
}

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
	const hint = "brew upgrade sq"

	testCases := []struct {
		name    string
		ui      output.UpdateInfo
		want    []string
		notWant []string
	}{
		{
			name: "newer",
			ui:   output.UpdateInfo{Latest: "v0.54.0", Hint: hint, Notify: true},
			want: []string{
				"Latest version:        v0.54.0 available\n",
				"Upgrade:               brew upgrade sq\n",
				"Version notices:       on\n",
			},
		},
		{
			name:    "newer_no_hint",
			ui:      output.UpdateInfo{Latest: "v0.54.0"},
			want:    []string{"Latest version:        v0.54.0 available\n"},
			notWant: []string{"Upgrade:"},
		},
		{
			name:    "same",
			ui:      output.UpdateInfo{Latest: "v0.53.0", Hint: hint},
			want:    []string{"Latest version:        v0.53.0\n"},
			notWant: []string{"Upgrade:"},
		},
		{
			name:    "older",
			ui:      output.UpdateInfo{Latest: "v0.52.0", Hint: hint},
			want:    []string{"Latest version:        v0.52.0\n"},
			notWant: []string{"Upgrade:"},
		},
		{
			name: "unknown",
			ui:   output.UpdateInfo{Hint: hint, Notify: true},
			want: []string{"Latest version:        unknown\n", "Version notices:       on\n"},
		},
		{
			name: "off",
			ui:   output.UpdateInfo{Hint: hint},
			want: []string{
				"Latest version:        not checked\n",
				"Version notices:       off\n",
			},
			notWant: []string{"Upgrade:"},
		},
		{
			name: "blocked",
			ui:   output.UpdateInfo{Notify: true, Blocked: "CI", Hint: hint},
			want: []string{
				"Latest version:        not checked\n",
				"Version notices:       off (CI)\n",
			},
			notWant: []string{"Upgrade:"},
		},
		{
			name: "blocked_with_check",
			ui:   output.UpdateInfo{Latest: "v0.54.0", Notify: true, Blocked: "development build", Hint: hint},
			want: []string{
				"Latest version:        v0.54.0 available\n",
				"Upgrade:               brew upgrade sq\n",
				"Version notices:       off (development build)\n",
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			buf := &bytes.Buffer{}
			pr := output.NewPrinting()
			pr.Verbose = true
			pr.EnableColor(false)

			err := tablew.NewVersionWriter(buf, pr).Version(bi, tc.ui, hi)
			require.NoError(t, err)

			got := buf.String()
			for _, want := range tc.want {
				require.Contains(t, got, want)
			}
			for _, notWant := range tc.notWant {
				require.NotContains(t, got, notWant)
			}
			require.NotContains(t, got, "\x1b[")
		})
	}

	t.Run("newer_color", func(t *testing.T) {
		t.Parallel()

		buf := &bytes.Buffer{}
		pr := output.NewPrinting()
		pr.Verbose = true
		pr.EnableColor(true)

		err := tablew.NewVersionWriter(buf, pr).Version(bi, output.UpdateInfo{Latest: "v0.54.0"}, hi)
		require.NoError(t, err)
		require.Contains(t, buf.String(), pr.UpdateAvailable.Sprint("v0.54.0 available"))
	})
}
