package updatecheck

import (
	"slices"

	"golang.org/x/mod/semver"
)

// EnvarNoUpdateCheck turns off automatic update checks when set to any
// non-empty value. An explicit check, "sq version --check", still runs.
const EnvarNoUpdateCheck = "SQ_NO_UPDATE_CHECK"

// devVersion is the version of a build made without release ldflags.
const devVersion = "v0.0.0-dev"

// IsDevVersion reports whether version is not a release version: empty,
// v0.0.0-dev, or a version with a prerelease or build suffix, such as the
// "git describe" form v0.58.2-7-gabc1234. Semver sorts such a version below
// the release it builds on, so comparing it to the latest release would
// wrongly report an update.
func IsDevVersion(version string) bool {
	switch {
	case version == "", version == devVersion, !semver.IsValid(version):
		return true
	case semver.Prerelease(version) != "", semver.Build(version) != "":
		return true
	default:
		return false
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
