package cli_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/config/yamlstore"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

func TestCmdConfigEdit_SchemaDirective(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The test editor is a POSIX shell command.")
	}

	for _, tc := range []struct {
		name            string
		args            []string
		fragment        string
		removeDirective bool
	}{
		{name: "options", fragment: "#/$defs/Options"},
		{name: "options_verbose", args: []string{"-v"}, fragment: "#/$defs/Options", removeDirective: true},
		{name: "source", args: []string{"@data"}, fragment: "#/$defs/Source"},
		{name: "source_verbose", args: []string{"@data", "-v"}, fragment: "#/$defs/Source", removeDirective: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			capture := filepath.Join(dir, "editor.yml")
			t.Setenv("SQ_TEST_EDIT_CAPTURE", capture)
			editor := `cp "$0" "$SQ_TEST_EDIT_CAPTURE"`
			if tc.removeDirective {
				editor += ` && sed 1d "$SQ_TEST_EDIT_CAPTURE" > "$0"`
			}
			t.Setenv("SQ_EDITOR", `sh -c '`+editor+`'`)

			tr := testrun.New(t.Context(), t, nil).Hush().Add(source.Source{
				Handle:   "@data",
				Type:     drivertype.CSV,
				Location: location.Parse(drivertype.CSV, filepath.Join(dir, "data.csv")),
			})
			store, ok := tr.Run.ConfigStore.(*yamlstore.Store)
			require.True(t, ok)
			saved, err := os.ReadFile(store.Path)
			require.NoError(t, err)
			_, body, _ := strings.Cut(string(saved), "\n")
			original := []byte("# Existing config comment\n" + body)
			require.NoError(t, os.WriteFile(store.Path, original, 0o600))

			require.NoError(t, tr.Exec(append([]string{"config", "edit"}, tc.args...)...))
			data, err := os.ReadFile(capture)
			require.NoError(t, err)
			first, _, _ := strings.Cut(string(data), "\n")
			require.Equal(t, "# $schema: "+buildinfo.ConfigSchemaURL()+tc.fragment, first)

			data, err = os.ReadFile(store.Path)
			require.NoError(t, err)
			require.Equal(t, original, data)
		})
	}
}

// TestCmdConfigEditSource_KeepsPassword verifies that sq config edit opens the
// editor with the source's location as it's stored, and saves it unchanged: a
// masked location in either place would overwrite the password.
func TestCmdConfigEditSource_KeepsPassword(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The test editor is a POSIX shell command.")
	}

	const loc = "postgres://alice:hunter2@localhost/sakila?password=${env:PW}"

	for _, tc := range []struct {
		name string
		args []string
		// edit is a sed expression that sets one option.
		edit string
		// want is the line that the edit adds to sq.yml.
		want string
		// shownLoc is true if the editor's text holds the location.
		shownLoc bool
	}{
		{
			name: "source", args: []string{"@pg"},
			edit: "s/^  #conn.max-open:.*/  conn.max-open: 7/", want: "conn.max-open: 7", shownLoc: true,
		},
		{
			name: "source_verbose", args: []string{"@pg", "-v"},
			edit: "s/^  #conn.max-open:.*/  conn.max-open: 7/", want: "conn.max-open: 7", shownLoc: true,
		},
		{name: "options", edit: "s/^#conn.max-open:.*/conn.max-open: 7/", want: "conn.max-open: 7"},
		{
			name: "options_verbose", args: []string{"-v"},
			edit: "s/^#conn.max-open:.*/conn.max-open: 7/", want: "conn.max-open: 7",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := tu.TempDir(t)
			capture := filepath.Join(dir, "editor.yml")
			t.Setenv("SQ_TEST_EDIT_CAPTURE", capture)
			t.Setenv("SQ_EDITOR",
				`sh -c 'cp "$0" "$SQ_TEST_EDIT_CAPTURE" && sed "`+tc.edit+`" "$SQ_TEST_EDIT_CAPTURE" > "$0"'`)

			tr := testrun.New(t.Context(), t, nil).Hush().Add(source.Source{
				Handle:   "@pg",
				Type:     drivertype.Pg,
				Location: location.Parse(drivertype.Pg, loc),
			})
			store, ok := tr.Run.ConfigStore.(*yamlstore.Store)
			require.True(t, ok)
			locLines := func() []string {
				data, err := os.ReadFile(store.Path)
				require.NoError(t, err)
				var lines []string
				for line := range strings.Lines(string(data)) {
					if strings.Contains(line, "location:") {
						lines = append(lines, line)
					}
				}
				return lines
			}
			before := locLines()
			require.Len(t, before, 1)
			require.Contains(t, before[0], loc)

			require.NoError(t, tr.Exec(append([]string{"config", "edit"}, tc.args...)...))
			require.Equal(t, before, locLines())

			saved, err := os.ReadFile(store.Path)
			require.NoError(t, err)
			require.Contains(t, string(saved), tc.want, "the edit must be saved")

			shown, err := os.ReadFile(capture)
			require.NoError(t, err)
			if tc.shownLoc {
				require.Contains(t, string(shown), "location: "+loc+"\n")
			}
		})
	}
}
