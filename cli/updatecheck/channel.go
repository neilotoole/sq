package updatecheck

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Channel is the way sq was installed.
type Channel string

// Channels that DetectChannel reports.
const (
	ChannelUnknown   Channel = "unknown"
	ChannelContainer Channel = "container"
	ChannelNix       Channel = "nix"
	ChannelHomebrew  Channel = "homebrew"
	ChannelScoop     Channel = "scoop"
	ChannelPacman    Channel = "pacman"
	ChannelApt       Channel = "apt"
	ChannelRPM       Channel = "rpm"
)

// installDocsURL is the Upgrade section of the install docs.
const installDocsURL = "https://sq.io/docs/install#upgrade"

// Probe is what DetectChannel needs to know about the host. HostProbe
// returns the real one; tests construct their own.
type Probe struct {
	// Getenv is typically os.Getenv.
	Getenv func(key string) string

	// Exists reports whether a file exists at path.
	Exists func(path string) bool

	// Glob is typically filepath.Glob, ignoring the error.
	Glob func(pattern string) []string

	// GOOS is typically runtime.GOOS.
	GOOS string

	// Executable is the path of the sq executable, with symlinks resolved,
	// or empty if unknown.
	Executable string
}

// HostProbe returns a Probe for the host that sq is running on.
func HostProbe() Probe {
	exe, err := os.Executable()
	if err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
	} else {
		exe = ""
	}

	return Probe{
		Getenv: os.Getenv,
		Exists: func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		},
		Glob: func(pattern string) []string {
			matches, _ := filepath.Glob(pattern)
			return matches
		},
		GOOS:       runtime.GOOS,
		Executable: exe,
	}
}

// DetectChannel returns the way sq was installed, judging by where the
// executable is and what the host's package databases say about it. The
// first match wins, and containers come first, because a container image
// can hold a package manager install.
func DetectChannel(p Probe) Channel {
	exe := p.Executable
	slashed := strings.ReplaceAll(exe, `\`, "/")

	switch {
	case p.GOOS == "linux" && (p.Exists("/.dockerenv") || p.Exists("/run/.containerenv")):
		return ChannelContainer
	case strings.HasPrefix(exe, "/nix/store/"):
		return ChannelNix
	case strings.Contains(slashed, "/Cellar/sq/"):
		return ChannelHomebrew
	case p.GOOS == "windows" && isScoop(p.Getenv, slashed):
		return ChannelScoop
	case p.GOOS != "linux" || exe != "/usr/bin/sq":
		return ChannelUnknown
	case len(p.Glob("/var/lib/pacman/local/sq-bin-*")) > 0:
		return ChannelPacman
	case len(p.Glob("/var/lib/dpkg/info/sq.list")) > 0 || len(p.Glob("/var/lib/dpkg/info/sq:*.list")) > 0:
		return ChannelApt
	case p.Exists("/var/lib/rpm") || p.Exists("/usr/lib/sysimage/rpm"):
		return ChannelRPM
	default:
		return ChannelUnknown
	}
}

// isScoop reports whether the executable at path, with forward slashes,
// is in a Scoop app dir, either the default or one under the dir named by
// envar SCOOP or SCOOP_GLOBAL. Windows paths are case-insensitive.
func isScoop(getenv func(string) string, path string) bool {
	path = strings.ToLower(path)
	if strings.Contains(path, "/scoop/apps/sq/") {
		return true
	}

	for _, key := range []string{"SCOOP", "SCOOP_GLOBAL"} {
		root := strings.ToLower(strings.ReplaceAll(getenv(key), `\`, "/"))
		if root == "" {
			continue
		}
		if strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/apps/sq/") {
			return true
		}
	}
	return false
}

// UpgradeHint returns how to upgrade sq for the channel, or empty if there's
// nothing to suggest. Nix users manage upgrades through their Nix config.
func UpgradeHint(ch Channel) string {
	switch ch {
	case ChannelHomebrew:
		return "brew upgrade sq"
	case ChannelScoop:
		return "scoop update sq"
	case ChannelApt:
		return "sudo apt update && sudo apt install --only-upgrade sq"
	case ChannelRPM:
		return "sudo dnf upgrade sq"
	case ChannelPacman:
		return "run the install command again, see https://sq.io/docs/install"
	case ChannelContainer:
		return "docker pull ghcr.io/neilotoole/sq"
	case ChannelNix:
		return ""
	case ChannelUnknown:
	}
	return "see " + installDocsURL
}
