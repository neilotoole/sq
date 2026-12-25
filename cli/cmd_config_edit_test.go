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
				Location: filepath.Join(dir, "data.csv"),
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
