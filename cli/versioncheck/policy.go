package versioncheck

import (
	"slices"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/cli/buildinfo"
)

// IsDevVersion reports whether version is not a release version: empty,
// v0.0.0-dev, or a version with a prerelease or build suffix, such as the
// "git describe" form v0.58.2-7-gabc1234. Semver sorts such a version below
// the release it builds on, so comparing it to the latest release would
// wrongly report an update.
func IsDevVersion(version string) bool {
	switch {
	case version == "", version == buildinfo.DefaultVersion, !semver.IsValid(version):
		return true
	case semver.Prerelease(version) != "", semver.Build(version) != "":
		return true
	default:
		return false
	}
}

// Invocation describes a command, for InvocationAllows.
type Invocation struct {
	// Getenv is typically os.Getenv.
	Getenv func(key string) string

	// Command is the command path, such as "sq config edit".
	Command string

	// Completing is true for shell completion.
	Completing bool

	// Version is true when the --version flag is set.
	Version bool

	// Help is true if the command only prints its help, as a command group
	// such as "sq tbl" does.
	Help bool

	// StdoutTerminal is true if the command's output goes to a terminal. It's
	// false if --output is set.
	StdoutTerminal bool

	// StderrTerminal is true if stderr is a terminal.
	StderrTerminal bool

	// GroupLeader is typically the result of IsProcessGroupLeader.
	GroupLeader bool
}

// noticeExcludedCmds are the commands, with their subcommands, that never
// get a version notice: commands about sq itself, which have their own
// update reporting or no place for a notice, and full-screen commands. The
// config commands are here so that "sq config set version.notify false" doesn't
// make a request before it turns notices off, and the cache commands so that a
// check doesn't write to the cache that "sq cache clear" is clearing.
var noticeExcludedCmds = []string{
	"sq version",
	"sq help",
	"sq completion",
	"sq man",
	"sq skill",
	"sq explore",
	"sq config",
	"sq cache",
}

// InvocationAllows reports whether a command may check for a new version in the
// background and show a notice, and if not, the reason, for the log. It allows
// only commands that a person probably typed: both stdout and stderr are
// terminals, sq isn't in CI, sq leads its process group, and the command isn't
// excluded.
//
// A command in a script file usually isn't the leader of its group. The
// exceptions are a command that the script runs with exec, a script that the
// user sources or that turns on job control, and a lone command in "bash -c".
// On Windows, sq can't tell that it's in a script.
func InvocationAllows(inv Invocation) (allowed bool, reason string) {
	switch {
	case inv.Completing:
		return false, "shell completion"
	case inv.Version:
		return false, "--version"
	case inv.Help:
		return false, "command only prints help"
	case isNoticeExcluded(inv.Command):
		return false, "excluded command"
	case !inv.StdoutTerminal:
		return false, "stdout is not a terminal"
	case !inv.StderrTerminal:
		return false, "stderr is not a terminal"
	case IsCI(inv.Getenv):
		return false, "CI"
	case !inv.GroupLeader:
		return false, "not the process group leader"
	default:
		return true, ""
	}
}

// isNoticeExcluded reports whether command is one of noticeExcludedCmds, or a
// subcommand of one.
func isNoticeExcluded(command string) bool {
	return slices.ContainsFunc(noticeExcludedCmds, func(excluded string) bool {
		return command == excluded || strings.HasPrefix(command, excluded+" ")
	})
}

// ciEnvars are set by common CI systems.
var ciEnvars = []string{
	"CI",
	"BUILD_NUMBER",
	"RUN_ID",
	"GITHUB_ACTIONS",
	"GITLAB_CI",
	"TF_BUILD",
	"BUILDKITE",
	"CIRCLECI",
	"JENKINS_URL",
	"TEAMCITY_VERSION",
}

// CIEnvars returns the envars that IsCI checks.
func CIEnvars() []string {
	return slices.Clone(ciEnvars)
}

// IsCI reports whether sq appears to be running in CI. Arg getenv is
// typically os.Getenv.
func IsCI(getenv func(string) string) bool {
	for _, name := range ciEnvars {
		if getenv(name) != "" {
			return true
		}
	}
	return false
}
