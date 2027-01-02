package cli_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/testh/tu"
)

func TestCmdSkill(t *testing.T) {
	t.Parallel()

	const src = "../plugins/sq/skills/sq"
	overview := tu.ReadFileToString(t, src+"/SKILL.md")
	for _, args := range [][]string{{"skill"}, {"skill", "overview"}, {"skill", "SKILL.md"}} {
		tr := testrun.New(t.Context(), t, nil)
		require.NoError(t, tr.Exec(args...))
		require.Equal(t, overview, tr.Out.String())
	}

	tr := testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("skills", "references/postgres.md"))
	require.Equal(t, tu.ReadFileToString(t, src+"/references/postgres.md"), tr.Out.String())

	for _, args := range [][]string{
		{"skill", "--list"},
		{"skills", "--list"},
		{"skill", "ls", "SKILL.md"},
		{"skill", "list"},
		{"skills", "list"},
		{"skill", "unknown"},
		{"skill", "references/clickhouse"},
		{"skill", "../README.md"},
		{"skill", "SKILL.md", "SKILL.md"},
		{"skill", "references"},
	} {
		tr = testrun.New(t.Context(), t, nil)
		require.Error(t, tr.Exec(args...))
		require.Empty(t, tr.Out.String())
	}
}

func TestCmdSkillLs(t *testing.T) {
	t.Parallel()

	const src = "../plugins/sq/skills/sq"
	refs, err := fs.Glob(os.DirFS(src), "references/*.md")
	require.NoError(t, err)
	require.NotEmpty(t, refs)

	tr := testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("skill", "ls"))
	topics := strings.Split(strings.TrimSuffix(tr.Out.String(), "\n"), "\n")
	require.Len(t, topics, len(refs)+1)
	require.Equal(t, "overview", topics[0])

	tr = testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("skill", "ls", "-v"))
	rows := strings.Split(strings.TrimSuffix(tr.Out.String(), "\n"), "\n")
	require.Len(t, rows, len(refs)+2)
	require.Equal(t, []string{"TOPIC", "FILE"}, strings.Fields(rows[0]))
	column := strings.Index(rows[0], "FILE")
	require.Equal(t, []string{"overview", "SKILL.md"}, strings.Fields(rows[1]))
	require.Equal(t, column, strings.Index(rows[1], "SKILL.md"))

	for i, ref := range refs {
		topic := strings.TrimSuffix(strings.TrimPrefix(ref, "references/"), ".md")
		require.Equal(t, topic, topics[i+1])
		require.Equal(t, []string{topic, ref}, strings.Fields(rows[i+2]))
		require.Equal(t, column, strings.Index(rows[i+2], ref))

		tr = testrun.New(t.Context(), t, nil)
		require.NoError(t, tr.Exec("skill", topic))
		require.Equal(t, tu.ReadFileToString(t, src+"/"+ref), tr.Out.String(), topic)
	}
}

func TestCmdSkill_Completion(t *testing.T) {
	c := testComplete(t, nil, "skill", "")
	require.Regexp(t, `(?m)^ls(\t|$)`, c.stdout)
	require.Contains(t, c.values, "SKILL.md")
	require.Contains(t, c.values, "overview")
	require.Contains(t, c.values, "clickhouse")
	require.Contains(t, c.values, "sqlite3")
	require.Contains(t, c.values, "references/sqlite3.md")
	require.Equal(t, cobra.ShellCompDirectiveNoFileComp, c.result)
	require.Empty(t, testComplete(t, nil, "skill", "SKILL.md", "").values)
	require.Empty(t, testComplete(t, nil, "skill", "clickhouse", "").values)
	for _, cmd := range []string{"install", "status"} {
		c = testComplete(t, nil, "skill", cmd, "--agent", "")
		require.ElementsMatch(t, []string{"all", "agents", "codex", "cursor", "claude-code"}, c.values)
	}
}

func skillWorkspace(t *testing.T) string {
	t.Helper()
	home := tu.TempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CODE_PLUGIN_CACHE_DIR", "")
	t.Chdir(tu.TempDir(t))
	return home
}

func TestCmdSkillInstall(t *testing.T) {
	src := tu.MustAbsFilepath("../plugins/sq/skills/sq")
	home := skillWorkspace(t)
	tr := testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("skill", "status"))
	require.Equal(t, 2, strings.Count(tr.Out.String(), "not installed"))
	require.NoDirExists(t, ".agents")
	require.NoDirExists(t, ".claude")

	tr = testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("skill", "install"))
	for _, dir := range []string{".agents/skills/sq", ".claude/skills/sq"} {
		require.NoDirExists(t, filepath.Join(home, dir))
		require.Contains(t, tu.ReadFileToString(t, dir+"/.sq-skill.json"), buildinfo.Version)
		require.NoError(t, fs.WalkDir(os.DirFS(src), ".", func(name string, d fs.DirEntry, err error) error {
			require.NoError(t, err)
			if !d.IsDir() {
				require.Equal(t, tu.ReadFileToString(t, filepath.Join(src, name)),
					tu.ReadFileToString(t, filepath.Join(dir, name)))
			}
			return nil
		}))
	}
	require.NoFileExists(t, "skills-lock.json")
	marker := ".agents/skills/sq/.sq-skill.json"
	initial := tu.MustStat(t, marker)
	tr = testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("skill", "install"))
	require.True(t, os.SameFile(initial, tu.MustStat(t, marker)))

	// Git can convert Markdown to CRLF when checking out a project.
	for _, name := range []string{".agents/skills/sq/SKILL.md", ".agents/skills/sq/references/csv.md"} {
		lf := strings.ReplaceAll(tu.ReadFileToString(t, name), "\r\n", "\n")
		data := strings.ReplaceAll(lf, "\n", "\r\n")
		require.NoError(t, os.WriteFile(name, []byte(data), 0o644))
	}
	tr = testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("skill", "status", "-a", "codex"))
	require.Contains(t, tr.Out.String(), "current (sq "+buildinfo.Version+")")

	// A previous sq release may have shipped the same files.
	data := strings.Replace(tu.ReadFileToString(t, marker), buildinfo.Version, "v0.1.0", 1)
	require.NoError(t, os.WriteFile(marker, []byte(data), 0o644))
	tr = testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("skill", "status"))
	require.Contains(t, tr.Out.String(), "different build (sq v0.1.0)")
	require.Contains(t, tr.Out.String(), "current (sq "+buildinfo.Version+")")
	tr = testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("skill", "install", "-a", "codex"))
	require.Contains(t, tu.ReadFileToString(t, marker), buildinfo.Version)
}

func TestCmdSkillInstall_NoHome(t *testing.T) {
	home := skillWorkspace(t)
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv(config.EnvarConfig, "")
	t.Setenv(config.EnvarConfigDir, "")
	t.Setenv(config.EnvarLogEnabled, "false")

	// Exercise configuration bootstrap, which testrun bypasses.
	var out, stderr bytes.Buffer
	exec := func(args ...string) error {
		out.Reset()
		stderr.Reset()
		return cli.Execute(t.Context(), nil, os.Stdin, &out, &stderr, args)
	}
	require.NoError(t, exec(cobra.ShellCompRequestCmd, "skill", ""))
	require.Contains(t, out.String(), "overview")
	require.NoError(t, exec(cobra.ShellCompNoDescRequestCmd, "skills", "install", "--agent", ""))
	require.Contains(t, out.String(), "claude-code")
	require.NoError(t, exec("skill", "install"))
	require.NoError(t, exec("skills", "status"))
	require.Equal(t, 2, strings.Count(out.String(), "current (sq "))
	require.Error(t, exec("skill", "install", "--global"))

	dir := filepath.Join(home, "custom")
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	require.Error(t, exec("skill", "install", "--global"))
	require.NoDirExists(t, dir)
	require.NoError(t, exec("skill", "install", "--global", "-a", "claude-code"))
	require.FileExists(t, filepath.Join(dir, "skills/sq/SKILL.md"))
	require.NoError(t, exec("skill", "status", "--global", "-a", "claude-code"))
	require.Contains(t, out.String(), "current (sq ")
	require.ErrorContains(t, exec("skill", "status", "--global"), ".agents")
	require.Contains(t, out.String(), filepath.Join(dir, "skills/sq")+": current (sq ")

	require.Error(t, exec("config", "ls"))
	t.Setenv(config.EnvarConfig, home)
	require.NoError(t, exec("skill", "status"))
	require.NoError(t, os.WriteFile(filepath.Join(home, "sq.yml"), []byte("["), 0o644))
	require.Error(t, exec("skill", "status"))
	require.Error(t, exec(cobra.ShellCompRequestCmd, "skill", ""))
}

func TestCmdSkillInstall_GlobalDefaults(t *testing.T) {
	home := skillWorkspace(t)
	tr := testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("skill", "install", "--global"))
	agents := filepath.Join(home, ".agents/skills/sq")
	claude := filepath.Join(home, ".claude/skills/sq")
	require.FileExists(t, filepath.Join(claude, "SKILL.md"))

	// A broken marker should not hide the other target's status.
	require.NoError(t, os.WriteFile(filepath.Join(agents, ".sq-skill.json"), []byte("{"), 0o644))
	tr = testrun.New(t.Context(), t, nil)
	require.ErrorContains(t, tr.Exec("skill", "status", "--global"), agents)
	require.Contains(t, tr.Out.String(), claude+": current (sq ")
	tr = testrun.New(t.Context(), t, nil)
	require.ErrorContains(t, tr.Exec("skill", "install", "--global"), agents)
}

// writePluginCache creates a cached copy of the sq plugin's skill in an
// agent's plugins directory, as Claude Code and Codex lay it out. If orphaned
// is true, it marks the version as Claude Code does after an update or
// uninstall.
func writePluginCache(t *testing.T, pluginsDir, mkt, version string, orphaned bool) {
	t.Helper()
	verDir := filepath.Join(pluginsDir, "cache", mkt, "sq", version)
	skillDir := filepath.Join(verDir, "skills", "sq")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), nil, 0o644))
	if orphaned {
		require.NoError(t, os.WriteFile(filepath.Join(verDir, ".orphaned_at"), nil, 0o644))
	}
}

func TestCmdSkillInstall_Global(t *testing.T) {
	// The plugin's marketplace is sq-io, an install from Anthropic's directory
	// uses its own name, and any other name must be found too.
	for _, mkt := range []string{"sq-io", "anthropic-plugin-directory", "sq"} {
		t.Run(mkt, func(t *testing.T) {
			want := "found sq@" + mkt + " in "
			home := skillWorkspace(t)
			for _, envar := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR"} {
				dir := filepath.Join(home, envar)
				t.Setenv(envar, dir)
				writePluginCache(t, filepath.Join(dir, "plugins"), mkt, "1.2.8", false)
			}
			tr := testrun.New(t.Context(), t, nil)
			require.NoError(t, tr.Exec("skill", "status", "--global"))
			require.NotContains(t, tr.ErrOut.String(), want)
			tr = testrun.New(t.Context(), t, nil)
			require.NoError(t, tr.Exec("skill", "install", "--global", "--agent", "claude-code"))
			require.Contains(t, tr.ErrOut.String(), want)
			require.FileExists(t, filepath.Join(home, "CLAUDE_CONFIG_DIR/skills/sq/SKILL.md"))
			require.NoDirExists(t, filepath.Join(home, ".agents"))

			tr = testrun.New(t.Context(), t, nil)
			require.NoError(t, tr.Exec("skill", "install", "-g", "-a", "codex"))
			require.Contains(t, tr.ErrOut.String(), want)
			require.FileExists(t, filepath.Join(home, ".agents/skills/sq/SKILL.md"))
			require.NoFileExists(t, filepath.Join(home, ".agents/.skill-lock.json"))
			require.NoDirExists(t, ".agents")
			require.NoDirExists(t, ".claude")
			tr = testrun.New(t.Context(), t, nil)
			require.NoError(t, tr.Exec("skill", "status", "--global"))
			require.Equal(t, 2, strings.Count(tr.ErrOut.String(), want))
		})
	}
}

func TestCmdSkillInstall_PluginWarning(t *testing.T) {
	install := func(t *testing.T, agent string) string {
		t.Helper()
		tr := testrun.New(t.Context(), t, nil)
		require.NoError(t, tr.Exec("skill", "install", "--agent", agent))
		return tr.ErrOut.String()
	}

	t.Run("orphaned", func(t *testing.T) {
		home := skillWorkspace(t)
		plugins := filepath.Join(home, ".claude", "plugins")
		writePluginCache(t, plugins, "sq-io", "1.2.10", true)
		require.NotContains(t, install(t, "claude-code"), "Warning: ")

		// A current version in another marketplace still warns, once.
		writePluginCache(t, plugins, "sq", "1.2.11", false)
		writePluginCache(t, plugins, "sq", "1.2.10", true)
		got := install(t, "claude-code")
		require.Equal(t, 1, strings.Count(got, "Warning: "))
		require.Contains(t, got, "found sq@sq in "+plugins+".")
	})

	t.Run("claude_plugin_cache_dir", func(t *testing.T) {
		home := skillWorkspace(t)
		plugins := filepath.Join(home, "elsewhere")
		t.Setenv("CLAUDE_CODE_PLUGIN_CACHE_DIR", plugins)
		writePluginCache(t, plugins, "sq", "1.2.11", false)
		require.Contains(t, install(t, "claude-code"), "found sq@sq in "+plugins+".")
	})

	t.Run("cursor", func(t *testing.T) {
		home := skillWorkspace(t)
		writePluginCache(t, filepath.Join(home, ".codex", "plugins"), "sq", "1.2.11", false)
		require.NotContains(t, install(t, "cursor"), "Warning: ")
		require.Contains(t, install(t, "codex"), "found sq@sq in ")
	})
}

func TestCmdSkillInstall_Conflicts(t *testing.T) {
	skillWorkspace(t)
	tr := testrun.New(t.Context(), t, nil)
	require.ErrorContains(t, tr.Exec("skill", "install", "--agent", "unknown"), "unknown agent")
	require.NoDirExists(t, ".agents")

	const dir = ".claude/skills/sq"
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(dir+"/SKILL.md", []byte("mine"), 0o644))
	tr = testrun.New(t.Context(), t, nil)
	require.ErrorContains(t, tr.Exec("skill", "install"), "not managed")
	require.Equal(t, "mine", tu.ReadFileToString(t, dir+"/SKILL.md"))
	require.NoDirExists(t, ".agents")

	tr = testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("skill", "install", "--agent", "cursor"))
	const ref = ".agents/skills/sq/references/csv.md"
	require.NoError(t, os.WriteFile(ref, []byte("edited"), 0o644))
	tr = testrun.New(t.Context(), t, nil)
	require.ErrorContains(t, tr.Exec("skill", "install", "-a", "agents"), "modified")
	require.Equal(t, "edited", tu.ReadFileToString(t, ref))
}

func TestCmdSkillInstall_BlockedParent(t *testing.T) {
	for _, tc := range []struct {
		name, parent string
		global, link bool
	}{
		{name: "global file", parent: ".claude", global: true},
		{name: "project file", parent: ".claude/skills"},
		{name: "dangling agent link", parent: ".claude", link: true},
		{name: "dangling skills link", parent: ".claude/skills", link: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.link && runtime.GOOS == "windows" {
				t.Skip("Creating symlinks requires privileges on Windows")
			}
			home := skillWorkspace(t)
			base := "."
			if tc.global {
				base = home
			}
			parent := filepath.Join(base, tc.parent)
			require.NoError(t, os.MkdirAll(filepath.Dir(parent), 0o755))
			if tc.link {
				require.NoError(t, os.Symlink("missing", parent))
			} else {
				require.NoError(t, os.WriteFile(parent, []byte("file"), 0o644))
			}

			for _, cmd := range []string{"status", "install"} {
				args := []string{"skill", cmd}
				if tc.global {
					args = append(args, "--global")
				}
				tr := testrun.New(t.Context(), t, nil)
				require.ErrorContains(t, tr.Exec(args...), filepath.Join(base, ".claude/skills/sq"))
				if cmd == "status" {
					require.Contains(t, tr.Out.String(), filepath.Join(base, ".agents/skills/sq")+": not installed")
				}
				require.NoDirExists(t, filepath.Join(base, ".agents"))
			}
		})
	}
}

func TestCmdSkillInstall_Symlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Creating symlinks requires privileges on Windows")
	}
	home := skillWorkspace(t)
	require.NoError(t, os.Symlink(home, ".agents"))
	tr := testrun.New(t.Context(), t, nil)
	require.Error(t, tr.Exec("skill", "install", "--agent", "codex"))
	require.NoDirExists(t, filepath.Join(home, "skills"))

	require.NoError(t, os.MkdirAll(".claude/skills", 0o755))
	require.NoError(t, os.Symlink(home, ".claude/skills/sq"))
	tr = testrun.New(t.Context(), t, nil)
	require.ErrorContains(t, tr.Exec("skill", "install", "--agent", "claude-code"), "not managed")
	require.NoFileExists(t, filepath.Join(home, "SKILL.md"))

	// Global agent directories and their skills directories may be symlinks.
	agents, skills := tu.TempDir(t), tu.TempDir(t)
	require.NoError(t, os.Symlink(agents, filepath.Join(home, ".agents")))
	require.NoError(t, os.Mkdir(filepath.Join(home, ".claude"), 0o755))
	// A dangling second target must block both writes.
	skills = filepath.Join(skills, "shared")
	require.NoError(t, os.Symlink(skills, filepath.Join(home, ".claude/skills")))
	tr = testrun.New(t.Context(), t, nil)
	require.ErrorContains(t, tr.Exec("skill", "install", "--global"), filepath.Join(home, ".claude/skills"))
	require.NoDirExists(t, filepath.Join(agents, "skills"))
	require.NoError(t, os.Mkdir(skills, 0o755))
	tr = testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("skill", "install", "--global"))
	require.FileExists(t, filepath.Join(agents, "skills/sq/SKILL.md"))
	require.FileExists(t, filepath.Join(skills, "sq/SKILL.md"))
	tr = testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Exec("skill", "status", "--global"))
	require.Equal(t, 2, strings.Count(tr.Out.String(), "current (sq "))
}
