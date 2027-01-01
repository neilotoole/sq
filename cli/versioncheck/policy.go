package versioncheck

import (
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/cli/buildinfo"
)

// EnvarNoUpdateCheck turns off automatic update checks when set to any
// non-empty value. An explicit check, "sq version --check", still runs.
const EnvarNoUpdateCheck = "SQ_NO_UPDATE_CHECK"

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

// BuildAllows reports whether this build of sq checks for updates
// automatically. Arg setting is buildinfo.UpdateCheck, version is the build
// version, ch is the install channel, and inContainer is the result of
// InContainer. If not allowed, reason says why.
//
// Packagers decide by setting buildinfo.UpdateCheck. A build that doesn't set
// it checks only when installed by Homebrew, which builds sq from source
// without the sq release ldflags. Nix installs never check, and
// neither does sq in a container.
func BuildAllows(setting, version string, ch Channel, inContainer bool) (allowed bool, reason string) {
	switch {
	case IsDevVersion(version):
		return false, "development build"
	case setting == buildinfo.UpdateCheckDisabled:
		return false, "turned off in this build"
	case ch == ChannelNix:
		return false, "Nix install"
	case inContainer:
		return false, "container"
	case setting == buildinfo.UpdateCheckEnabled:
		return true, ""
	case setting == "" && ch == ChannelHomebrew:
		return true, ""
	case setting == "":
		return false, "not turned on in this build"
	default:
		return false, "unrecognized build setting " + strconv.Quote(setting)
	}
}

// UserAllows reports whether the user permits automatic update checks. Arg
// getenv is typically os.Getenv, and optEnabled is the value of the
// update.check option. If not allowed, reason says why.
func UserAllows(getenv func(string) string, optEnabled bool) (allowed bool, reason string) {
	if getenv(EnvarNoUpdateCheck) != "" {
		return false, EnvarNoUpdateCheck
	}
	if !optEnabled {
		return false, "update.check is false"
	}
	return true, ""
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
}

// noticeExcludedCmds are the commands, with their subcommands, that never
// get an update notice: commands about sq itself, which have their own
// update reporting or no place for a notice, and full-screen commands. The
// config commands are here so that "sq config set update.check false" doesn't
// make a request before it turns checks off, and the cache commands so that a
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

// InvocationAllows reports whether a command may check for updates in the
// background and show a notice. It allows only commands that a person is
// probably watching: both stdout and stderr are terminals, sq isn't in CI, and
// the command isn't excluded. That includes a command in a shell script that
// was started at a terminal, because sq can't tell the difference.
func InvocationAllows(inv Invocation) bool {
	if inv.Completing || inv.Version || inv.Help || !inv.StdoutTerminal || !inv.StderrTerminal {
		return false
	}
	for _, excluded := range noticeExcludedCmds {
		if inv.Command == excluded || strings.HasPrefix(inv.Command, excluded+" ") {
			return false
		}
	}
	return !IsCI(inv.Getenv)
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
