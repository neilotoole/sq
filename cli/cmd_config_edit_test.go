package cli_test

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/config/yamlstore"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/errz"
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

// TestCmdConfigEdit_Invalid verifies what sq config edit does with text that
// isn't valid. With a terminal, it opens the editor again with the user's text
// and the error at the top. If the user gives up, or there's no terminal, it
// keeps the temporary file, and its path is in the error.
func TestCmdConfigEdit_Invalid(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The test editor is a POSIX shell command.")
	}

	const (
		badKey   = "conn.max-opeen: 4"
		badValue = "conn.max-open: many"
	)

	for _, tc := range []struct {
		name string
		args []string
		// edits has a shell command for each time the editor opens. The
		// command edits the file "$0".
		edits    []string
		terminal bool
		// wantNotice is what the text the editor opens with the second time
		// must contain.
		wantNotice []string
		wantErr    string
		// wantSaved is what sq.yml must contain if the edit is saved.
		wantSaved []string
		// wantKept is what the file that's kept must contain.
		wantKept []string
		// repeat is the number of times that the last of edits runs, if more
		// than once.
		repeat int
	}{
		{
			name: "fixed", terminal: true,
			edits: []string{
				`printf "%s\n" "conn.max-idle: 7" "` + badKey + `" >> "$0"`,
				`sed "s/opeen/open/" "$0" > "$0.new" && mv "$0.new" "$0"`,
			},
			wantNotice: []string{"# NOT SAVED: invalid config key: conn.max-opeen\n", "conn.max-idle: 7\n" + badKey},
			wantSaved:  []string{"conn.max-idle: 7", "conn.max-open: 4"},
		},
		{
			name: "fixed_source", args: []string{"@data"}, terminal: true,
			edits: []string{
				`printf "%s\n" "  conn.max-idle: 7" "  ` + badKey + `" >> "$0"`,
				`sed "s/opeen/open/" "$0" > "$0.new" && mv "$0.new" "$0"`,
			},
			wantNotice: []string{"# NOT SAVED: invalid config key: conn.max-opeen\n", "  conn.max-idle: 7\n  " + badKey},
			wantSaved:  []string{"conn.max-idle: 7", "conn.max-open: 4"},
		},
		{
			name: "second_error_replaces_first", terminal: true,
			edits: []string{
				`echo "` + badKey + `" >> "$0"`,
				`sed "s/opeen: 4/open: many/" "$0" > "$0.new" && mv "$0.new" "$0"`,
				`grep -c "NOT SAVED" "$0" > "$0.count"; test "$(cat "$0.count")" = 1; ok=$?; rm "$0.count"; ` +
					`test $ok = 0 && sed "s/many/4/" "$0" > "$0.new" && mv "$0.new" "$0"`,
			},
			wantSaved: []string{"conn.max-open: 4"},
		},
		{
			name: "undone", terminal: true,
			edits: []string{
				`echo "` + badKey + `" >> "$0"`,
				`sed "/opeen/d" "$0" > "$0.new" && mv "$0.new" "$0"`,
			},
		},
		{
			name: "give_up", terminal: true,
			edits:    []string{`echo "` + badKey + `" >> "$0"`, `true`},
			wantErr:  "invalid config key: conn.max-opeen",
			wantKept: []string{badKey},
		},
		{
			name: "editor_fails_on_reopen", terminal: true,
			edits:    []string{`echo "` + badKey + `" >> "$0"`, `exit 3`},
			wantErr:  "exit status 3",
			wantKept: []string{badKey},
		},
		{
			// The editor replaces the file with one that others can read.
			name: "replaced_file", args: []string{"@data"}, terminal: true,
			edits: []string{
				`cp "$0" "$0.new"; echo "  ` + badKey + `" >> "$0.new"; chmod 644 "$0.new"; mv "$0.new" "$0"`,
				`cp "$0" "$0.new"; chmod 644 "$0.new"; mv "$0.new" "$0"`,
			},
			wantErr:  "invalid config key: conn.max-opeen",
			wantKept: []string{badKey, "hunter2"},
		},
		{
			name: "read_only_file", terminal: true,
			edits: []string{
				`echo "` + badKey + `" >> "$0"; chmod 400 "$0"`,
				`sed "s/opeen/open/" "$0" > "$0.new" && mv "$0.new" "$0"`,
			},
			wantSaved: []string{"conn.max-open: 4"},
		},
		{
			// The file can't be written again, so the first one is kept.
			name: "reopen_fails", terminal: true,
			edits:    []string{`echo "` + badKey + `" >> "$0"; chmod 500 "$TMPDIR"`},
			wantErr:  "invalid config key: conn.max-opeen",
			wantKept: []string{badKey},
		},
		{
			name: "deleted_on_reopen", terminal: true,
			edits:    []string{`echo "` + badKey + `" >> "$0"`, `rm "$0"`},
			wantErr:  "no such file",
			wantKept: []string{badKey},
		},
		{
			name: "deleted", terminal: true,
			edits:   []string{`rm "$0"`},
			wantErr: "no such file",
		},
		{
			// An editor that's a script can make a new mistake each time.
			name: "never_valid", terminal: true, repeat: 10,
			edits:    []string{`echo "` + badValue + `" >> "$0"`},
			wantErr:  "conn.max-open",
			wantKept: []string{badValue},
		},
		{
			name: "bom", terminal: true,
			edits: []string{
				`{ printf "\357\273\277"; cat "$0"; echo "conn.max-open: 4"; } > "$0.new" && mv "$0.new" "$0"`,
			},
			wantSaved: []string{"conn.max-open: 4"},
		},
		{
			name: "bom_source", args: []string{"@data"}, terminal: true,
			edits: []string{
				`{ printf "\357\273\277"; cat "$0"; echo "  conn.max-open: 4"; } > "$0.new" && mv "$0.new" "$0"`,
			},
			wantSaved: []string{"conn.max-open: 4"},
		},
		{
			name: "bom_only", args: []string{"@data"}, terminal: true,
			edits: []string{`{ printf "\357\273\277"; cat "$0"; } > "$0.new" && mv "$0.new" "$0"`},
		},
		{
			// The comment about the first error must go, although its line
			// endings changed.
			name: "crlf_on_reopen", terminal: true,
			edits: []string{
				`echo "` + badKey + `" >> "$0"`,
				`sed "s/opeen: 4/open: many/" "$0" | awk "{ printf \"%s\\r\\n\", \$0 }" > "$0.new" && mv "$0.new" "$0"`,
				`test "$(grep -c "NOT SAVED" "$0")" = 1 && sed "s/many/4/" "$0" > "$0.new" && mv "$0.new" "$0"`,
			},
			wantSaved: []string{"conn.max-open: 4"},
		},
		{
			name: "empty_location", args: []string{"@data"}, terminal: true,
			edits: []string{
				`sed "s/^location:.*/location:/" "$0" > "$0.new" && mv "$0.new" "$0"`,
				`sed "s/^location:.*/location: postgres:\/\/bob@localhost\/sakila/" "$0" > "$0.new" && mv "$0.new" "$0"`,
			},
			wantNotice: []string{"# NOT SAVED: @data: location is empty\n"},
			wantSaved:  []string{"location: postgres://bob@localhost/sakila"},
		},
		{
			name:     "no_terminal",
			edits:    []string{`echo "` + badValue + `" >> "$0"`},
			wantErr:  "conn.max-open",
			wantKept: []string{badValue},
		},
		{
			name: "no_terminal_source", args: []string{"@data"},
			edits:    []string{`echo "  ` + badValue + `" >> "$0"`},
			wantErr:  "conn.max-open",
			wantKept: []string{badValue},
		},
		{
			name:     "editor_fails_after_save",
			edits:    []string{`echo "conn.max-open: 4" >> "$0"; exit 3`},
			wantErr:  "exit status 3",
			wantKept: []string{"conn.max-open: 4"},
		},
		{
			name:    "editor_fails_without_changes",
			edits:   []string{`exit 3`},
			wantErr: "exit status 3",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "reopen_fails" && os.Getuid() == 0 {
				t.Skip("The root user can write to a read-only directory.")
			}
			t.Cleanup(cli.SetConfigEditIsTerminalForTest(func(io.Writer) bool { return tc.terminal }))

			// The editor saves what it opens as 1.open, 2.open, etc., and
			// runs 1.sh, 2.sh, etc. It fails if there's no script left.
			dir, tmpDir := tu.TempDir(t), tu.TempDir(t)
			t.Setenv("TMPDIR", tmpDir)
			t.Cleanup(func() { _ = os.Chmod(tmpDir, 0o700) })
			t.Setenv("SQ_TEST_EDIT_DIR", dir)
			edits := tc.edits
			for len(edits) < tc.repeat {
				edits = append(edits, tc.edits[len(tc.edits)-1])
			}
			for i, edit := range edits {
				require.NoError(t, os.WriteFile(filepath.Join(dir, strconv.Itoa(i+1)+".sh"), []byte(edit), 0o600))
			}
			script := filepath.Join(dir, "editor.sh")
			require.NoError(t, os.WriteFile(script, []byte(`d="$SQ_TEST_EDIT_DIR"
n=1
while [ -e "$d/$n.open" ]; do n=$((n + 1)); done
cp "$1" "$d/$n.open"
exec sh -c "$(cat "$d/$n.sh" || echo exit 99)" "$1"
`), 0o600))
			t.Setenv("SQ_EDITOR", `sh '`+script+`'`)

			tr := testrun.New(t.Context(), t, nil).Hush().Add(source.Source{
				Handle:   "@data",
				Location: location.Parse(drivertype.Pg, "postgres://alice:hunter2@localhost/sakila"),
			})
			store, ok := tr.Run.ConfigStore.(*yamlstore.Store)
			require.True(t, ok)
			before, err := os.ReadFile(store.Path)
			require.NoError(t, err)

			err = tr.Exec(append([]string{"config", "edit"}, tc.args...)...)

			opened, globErr := filepath.Glob(filepath.Join(dir, "*.open"))
			require.NoError(t, globErr)
			require.Len(t, opened, len(edits), "times that the editor opened")
			if len(tc.wantNotice) > 0 {
				got, readErr := os.ReadFile(filepath.Join(dir, "2.open"))
				require.NoError(t, readErr)
				require.True(t, strings.HasPrefix(string(got), "# $schema: "), "the directive stays first")
				for _, want := range tc.wantNotice {
					require.Contains(t, string(got), want)
				}
			}

			saved, readErr := os.ReadFile(store.Path)
			require.NoError(t, readErr)
			if len(tc.wantSaved) == 0 {
				require.Equal(t, string(before), string(saved))
			}
			for _, want := range tc.wantSaved {
				require.Contains(t, string(saved), want)
			}

			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}

			kept, globErr := filepath.Glob(filepath.Join(tmpDir, "*.yml"))
			require.NoError(t, globErr)
			if len(tc.wantKept) == 0 {
				require.Empty(t, kept, "the temporary file is deleted")
				return
			}
			require.Len(t, kept, 1)
			require.ErrorContains(t, err, kept[0])
			data, readErr := os.ReadFile(kept[0])
			require.NoError(t, readErr)
			for _, want := range tc.wantKept {
				require.Contains(t, string(data), want)
			}
			fi, statErr := os.Stat(kept[0])
			require.NoError(t, statErr)
			require.Equal(t, os.FileMode(0o600), fi.Mode().Perm(), "it can have a password")
		})
	}
}

// TestCmdConfigEdit_ErrorLine verifies that a line number in the comment about
// an error is that of the reopened file, in which the comment itself moves the
// lines below it.
func TestCmdConfigEdit_ErrorLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The test editor is a POSIX shell command.")
	}
	t.Cleanup(cli.SetConfigEditIsTerminalForTest(func(io.Writer) bool { return true }))

	dir := tu.TempDir(t)
	t.Setenv("TMPDIR", dir)
	capture := filepath.Join(dir, "capture")
	t.Setenv("SQ_TEST_EDIT_CAPTURE", capture)
	t.Setenv("SQ_EDITOR", `sh -c 'if grep -q "NOT SAVED" "$0"; then cp "$0" "$SQ_TEST_EDIT_CAPTURE"; `+
		`else echo "catalgo: x" >> "$0"; fi'`)

	tr := testrun.New(t.Context(), t, nil).Hush().Add(source.Source{
		Handle:   "@data",
		Location: location.Parse(drivertype.CSV, filepath.Join(dir, "data.csv")),
	})
	err := tr.Exec("config", "edit", "@data")
	require.ErrorContains(t, err, `unknown field "catalgo"`)

	data, err := os.ReadFile(capture)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Equal(t, "catalgo: x", lines[len(lines)-1])
	require.Contains(t, lines[1], "# NOT SAVED: ["+strconv.Itoa(len(lines))+":1] unknown field")
}

// TestCmdConfigEdit_SaveFails verifies that sq config edit keeps the edited
// text if the config can't be saved, and that the message for the user has the
// file's path.
func TestCmdConfigEdit_SaveFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The test editor is a POSIX shell command.")
	}
	if os.Getuid() == 0 {
		t.Skip("The root user can write to a read-only directory.")
	}

	tr := testrun.New(t.Context(), t, nil).Hush()
	store, ok := tr.Run.ConfigStore.(*yamlstore.Store)
	require.True(t, ok)
	cfgDir, tmpDir := filepath.Dir(store.Path), tu.TempDir(t)
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("SQ_TEST_EDIT_DIR", cfgDir)
	t.Setenv("SQ_EDITOR", `sh -c 'echo "conn.max-open: 4" >> "$0"; chmod 500 "$SQ_TEST_EDIT_DIR"'`)
	t.Cleanup(func() { _ = os.Chmod(cfgDir, 0o700) })

	err := tr.Exec("config", "edit")
	require.Error(t, err)
	kept, globErr := filepath.Glob(filepath.Join(tmpDir, "*.yml"))
	require.NoError(t, globErr)
	require.Len(t, kept, 1)
	require.Contains(t, errz.HumanMessage(err), kept[0])
	require.Contains(t, errz.HumanMessage(err), "isn't writable")
	data, readErr := os.ReadFile(kept[0])
	require.NoError(t, readErr)
	require.Contains(t, string(data), "conn.max-open: 4")
}
