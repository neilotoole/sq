package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/plugins"
)

func isSkillCmd(cmd *cobra.Command) bool {
	return cmd != nil && (cmd.Name() == "skill" || (cmd.HasParent() && cmd.Parent().Name() == "skill"))
}

func newSkillCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "skill [TOPIC|FILE]",
		Aliases: []string{"skills"},
		Short:   "Print or install the embedded sq agent skill",
		Long: `Print SKILL.md from this build of sq. The default topic is "overview".
Give a topic or file path to print a reference. For example, "sq skill clickhouse"
prints references/clickhouse.md.

Use "sq skill ls" to list topics or "sq skill ls -v" to include file paths.
Use "sq skill install" to copy the skill and all its references.`,
		Args: cobra.MaximumNArgs(1),
		Example: `  $ sq skill
  $ sq skill clickhouse
  $ sq skill ls
  $ sq skill ls -v
  $ sq skill references/postgres.md
  $ sq skill install --global`,
		ValidArgsFunction: completeSkillFile,
		RunE:              execSkill,
	}
}

func skillFiles() ([]string, error) {
	var names []string
	err := fs.WalkDir(plugins.Skill(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return errz.Err(err)
		}
		if !d.IsDir() {
			names = append(names, name)
		}
		return nil
	})
	return names, errz.Err(err)
}

func skillTopic(name string) string {
	if name == "SKILL.md" {
		return "overview"
	}
	if ok, _ := path.Match("references/*.md", name); ok {
		return strings.TrimSuffix(path.Base(name), ".md")
	}
	return ""
}

func completeSkillFile(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names, err := skillFiles()
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}
	for _, name := range names {
		if topic := skillTopic(name); topic != "" {
			names = append(names, topic)
		}
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}

func newSkillLsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "ls",
		Short: "List embedded skill topics",
		Long: `Print one topic per line, starting with overview. Add -v to include file paths.
Pass a topic or file path to "sq skill" to read it.`,
		Example: `  $ sq skill ls
  $ sq skill ls -v`,
		Args: cobra.NoArgs,
		RunE: execSkillLs,
	}
}

func execSkillLs(cmd *cobra.Command, _ []string) error {
	ru := run.FromContext(cmd.Context())
	names, err := skillFiles()
	if err != nil {
		return err
	}
	if ru.Writers.PrOut.Verbose {
		w := tabwriter.NewWriter(ru.Out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "TOPIC\tFILE")
		for _, name := range names {
			fmt.Fprintf(w, "%s\t%s\n", skillTopic(name), name)
		}
		return errz.Err(w.Flush())
	}
	for _, name := range names {
		if topic := skillTopic(name); topic != "" {
			if _, err = fmt.Fprintln(ru.Out, topic); err != nil {
				return errz.Err(err)
			}
		}
	}
	return nil
}

func execSkill(cmd *cobra.Command, args []string) error {
	ru := run.FromContext(cmd.Context())

	name := "SKILL.md"
	if len(args) > 0 && args[0] != "overview" {
		name = args[0]
	}
	files := plugins.Skill()
	data, err := fs.ReadFile(files, name)
	if errors.Is(err, fs.ErrNotExist) && !strings.Contains(name, "/") {
		data, err = fs.ReadFile(files, "references/"+name+".md")
	}
	if err != nil {
		return errz.Wrapf(err, "unknown skill topic or file %q", name)
	}
	_, err = ru.Out.Write(data)
	return errz.Err(err)
}

func newSkillInstallCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install or refresh the embedded sq agent skill",
		Long: `Copy the skill into .agents/skills/sq (Codex, Cursor and others) and
.claude/skills/sq (Claude Code) in the current directory. Use --global
to install for all projects. No network access or agent CLI is needed.

Run the same command after upgrading sq. If you edited the files or
installed them another way, move that copy aside first.`,
		Example: `  $ sq skill install
  $ sq skill install --global --agent claude-code
  $ sq skill install --agent codex`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return execSkillTargets(cmd, true) },
	}
	addSkillFlags(cmd)
	return cmd
}

func newSkillStatusCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Check installed skills against this build of sq",
		Example: `  $ sq skill status
  $ sq skill status --global`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return execSkillTargets(cmd, false) },
	}
	addSkillFlags(cmd)
	return cmd
}

func addSkillFlags(cmd *cobra.Command) {
	cmd.Flags().BoolP(flag.SkillGlobal, "g", false, "Use the home directory instead of the current directory")
	cmd.Flags().StringP(flag.SkillAgent, "a", "all", "Target agent (all, agents, codex, cursor, claude-code)")
	setFlagSupportedValues(cmd, flag.SkillAgent, "all", "agents", "codex", "cursor", "claude-code")
}

type skillTarget struct {
	pathErr               error
	base, dir, pluginHome string
}

func skillTargets(cmd *cobra.Command) ([]skillTarget, error) {
	agents := skillTarget{base: ".", dir: ".agents/skills/sq", pluginHome: os.Getenv("CODEX_HOME")}
	claude := skillTarget{base: ".", dir: ".claude/skills/sq", pluginHome: os.Getenv("CLAUDE_CONFIG_DIR")}

	// Project installs only use the home directory for optional plugin warnings.
	home, homeErr := os.UserHomeDir()
	if homeErr == nil {
		agents.pluginHome = cmp.Or(agents.pluginHome, filepath.Join(home, ".codex"))
		claude.pluginHome = cmp.Or(claude.pluginHome, filepath.Join(home, ".claude"))
	}

	if cmdFlagBool(cmd, flag.SkillGlobal) {
		// OpenRoot follows symlinks in the user's global skills path. For
		// projects, keep the entire path confined to the working directory.
		if homeErr != nil {
			agents.pathErr = errz.Wrap(homeErr, "locate global .agents directory")
		} else {
			agents.base, agents.dir = filepath.Join(home, ".agents", "skills"), "sq"
		}
		if claude.pluginHome == "" {
			claude.pathErr = errz.Wrap(homeErr, "locate global Claude Code directory")
		} else {
			claude.base, claude.dir = filepath.Join(claude.pluginHome, "skills"), "sq"
		}
	}

	agent, _ := cmd.Flags().GetString(flag.SkillAgent)
	switch agent {
	case "all":
		return []skillTarget{agents, claude}, nil
	case "agents", "codex":
		return []skillTarget{agents}, nil
	case "cursor":
		agents.pluginHome = ""
		return []skillTarget{agents}, nil
	case "claude-code":
		return []skillTarget{claude}, nil
	default:
		return nil, errz.Errorf("unknown agent %q", agent)
	}
}

// pluginMarketplaces are the names of the marketplace that publishes the sq
// plugin. It was renamed from "sq-io" to "sq" in plugin 1.2.11. Claude Code
// keeps the name a marketplace had when the user added it, so an older install
// stays in the plugin cache under "sq-io".
var pluginMarketplaces = []string{"sq", "sq-io"}

func (t skillTarget) warnPlugin(ru *run.Run) {
	if t.pluginHome == "" {
		return
	}
	for _, mkt := range pluginMarketplaces {
		matches, _ := fs.Glob(os.DirFS(t.pluginHome), "plugins/cache/"+mkt+"/sq/*/skills/sq/SKILL.md")
		if len(matches) > 0 {
			fmt.Fprintf(ru.ErrOut, "Warning: found sq@%s in %s. Your agent may load both sq:sq and sq.\n",
				mkt, t.pluginHome)
		}
	}
}

func execSkillTargets(cmd *cobra.Command, install bool) error {
	ru := run.FromContext(cmd.Context())
	targets, err := skillTargets(cmd)
	if err != nil {
		return err
	}
	want, err := skillStampFor(plugins.Skill())
	if err != nil {
		return err
	}

	// Check both destinations before changing either one.
	var checkErr error
	for _, target := range targets {
		if target.pathErr != nil {
			checkErr = errz.Append(checkErr, target.pathErr)
			continue
		}
		status, err := target.check(want)
		if err != nil {
			checkErr = errz.Append(checkErr, errz.Wrapf(err, "check skill in %s", target.path()))
			continue
		}
		if !install {
			if status.state != skillMissing {
				target.warnPlugin(ru)
			}
			fmt.Fprintf(ru.Out, "%s: %s\n", target.path(), status)
		} else if status.conflict() {
			checkErr = errz.Append(checkErr, errz.Errorf("%s: %s", target.path(), status))
		}
	}
	if checkErr != nil {
		return checkErr
	}

	if install {
		for _, target := range targets {
			if err := target.install(want); err != nil {
				return errz.Wrapf(err, "install skill in %s", target.path())
			}
			target.warnPlugin(ru)
			fmt.Fprintf(ru.Out, "%s: sq %s\n", target.path(), buildinfo.Version)
		}
	}
	return nil
}
