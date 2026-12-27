package cli_test

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	gokeyring "github.com/zalando/go-keyring"

	"github.com/neilotoole/sq/cli/config/yamlstore"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
)

var (
	goldenSchemaLineRx  = regexp.MustCompile(`(?m)^# \$schema: .*$`)
	goldenConfigVersRx  = regexp.MustCompile(`(?m)^config\.version: .*$`)
	goldenListingArgSet = [][]string{{"ls"}, {"ls", "-v"}, {"ls", "-j"}, {"ls", "-y"}, {"group", "-j"}}
)

// TestLocation_Golden records what the CLI shows, exports, saves and adds for
// the core locations of the corpus.
func TestLocation_Golden(t *testing.T) {
	// The CLI registers the real keyring.
	gokeyring.MockInit()
	reg := loccorpus.Setup(t)

	var cases []loccorpus.Case
	for _, c := range loccorpus.Cases() {
		if c.Core {
			cases = append(cases, c)
		}
	}

	got := map[string]string{}
	// sq won't load a source with no driver or an empty location.
	var loadable, expandable []loccorpus.Case
	for _, c := range cases {
		if c.Type == drivertype.None || strings.TrimSpace(c.Location) == "" {
			continue
		}
		loadable = append(loadable, c)
		if canExpand(t.Context(), reg, c.Location) {
			expandable = append(expandable, c)
		}
	}

	base := newLocationRun(t, loadable)
	exec := func(from *testrun.TestRun, args ...string) {
		tr := testrun.New(t.Context(), t, from).Hush()
		require.NoError(t, tr.Exec(args...), "sq %s", strings.Join(args, " "))
		got["sq "+strings.Join(args, " ")] = withoutVersion(tr.Out.String())
	}

	for _, args := range goldenListingArgSet {
		exec(base, args...)
		exec(base, append(args, "--reveal")...)
	}
	exec(base, "config", "export")

	// Without the other sources, one bad placeholder doesn't make "config
	// export --expand" fail, and nothing reads the developer's secrets.
	expandBase := newLocationRun(t, expandable)
	for _, args := range [][]string{{"ls", "-j", "--expand"}, {"ls", "-v", "--expand"}} {
		exec(expandBase, args...)
		exec(expandBase, append(args, "--reveal")...)
	}
	exec(expandBase, "config", "export", "--expand")

	// What sq writes to the config file when it saves it.
	tr := testrun.New(t.Context(), t, base).Hush()
	require.NoError(t, tr.Exec("src", "@"+loadable[0].Name))
	store, ok := tr.Run.ConfigStore.(*yamlstore.Store)
	require.True(t, ok)
	data, err := os.ReadFile(store.Path)
	require.NoError(t, err)
	got["saved sq.yml"] = withoutVersion(string(data))

	for _, c := range cases {
		got["add "+c.Name] = addLocationRecord(t, c)
	}

	golden.Check(t, "testdata/location_golden.txt", got)
}

// withoutVersion returns out with the lines of a config that name the version
// of sq replaced.
func withoutVersion(out string) string {
	out = goldenSchemaLineRx.ReplaceAllString(out, "# $$schema: <schema>")
	return goldenConfigVersRx.ReplaceAllString(out, "config.version: <version>")
}

// canExpand reports whether reg can resolve every placeholder of loc. Arg reg
// has only the env resolver.
func canExpand(ctx context.Context, reg *secret.Registry, loc string) bool {
	_, err := reg.Expand(ctx, loc)
	return err == nil
}

// newLocationRun returns a run whose config has a source for each case.
func newLocationRun(t *testing.T, cases []loccorpus.Case) *testrun.TestRun {
	t.Helper()
	tr := testrun.New(t.Context(), t, nil).Hush()
	srcs := make([]source.Source, len(cases))
	for i, c := range cases {
		srcs[i] = source.Source{Handle: "@" + c.Name, Type: c.Type, Location: location.Parse(c.Type, c.Location)}
	}
	tr.Add(srcs...)
	return tr
}

// addLocationRecord returns the location that "sq add" stores for c, or its
// error.
func addLocationRecord(t *testing.T, c loccorpus.Case) string {
	t.Helper()
	handle := "@" + c.Name
	args := []string{"add", c.Location, "--handle", handle, "--skip-verify"}
	if c.Type == drivertype.None {
		// Without a driver, sq add can read a file or make a request.
		return "not run: no driver"
	}
	args = append(args, "--driver", string(c.Type))

	tr := testrun.New(t.Context(), t, nil).Hush()
	if err := tr.Exec(args...); err != nil {
		return golden.ErrText(err)
	}

	cfg, err := tr.Run.ConfigStore.Load(t.Context())
	require.NoError(t, err)
	src, err := cfg.Collection.Get(handle)
	require.NoError(t, err)
	return "location: " + src.Location.Reveal()
}
