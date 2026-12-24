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
	ChannelUnknown     Channel = "unknown"
	ChannelImage       Channel = "image" // The sq container image.
	ChannelNix         Channel = "nix"
	ChannelHomebrew    Channel = "homebrew"
	ChannelScoop       Channel = "scoop"
	ChannelScoopGlobal Channel = "scoop_global"
	ChannelPacman      Channel = "pacman"
	ChannelApt         Channel = "apt" // The sq apt repo.
	ChannelDNF         Channel = "dnf" // The sq yum repo.
)

// Files that tell DetectChannel how sq was installed.
const (
	// ImageMarker is a file that only the sq container image has. It's created
	// in packages/docker/alpine.Dockerfile.
	ImageMarker = "/etc/sq-image"

	// aptPin is the apt pin that install.sh writes. Without it, apt could
	// "upgrade" sq to the unrelated Sequoia package in Debian and Ubuntu, which
	// is also named sq, and has a higher version.
	aptPin = "/etc/apt/preferences.d/sq"

	// yumRepo is the yum repo config that install.sh writes.
	yumRepo = "/etc/yum.repos.d/sq.repo"
)

// installDocsURL is the Upgrade section of the install docs.
const installDocsURL = "https://sq.io/docs/install#upgrade"

// Probe is what DetectChannel and InContainer need to know about the host. HostProbe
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
// first match wins. Running in a container doesn't decide the channel, because
// sq can be installed with a package manager there, as in a dev container. See
// InContainer.
//
// The apt and dnf channels need the repo config from install.sh. A .deb or
// .rpm that was installed directly has no repo to upgrade from.
func DetectChannel(p Probe) Channel {
	exe := p.Executable
	slashed := strings.ReplaceAll(exe, `\`, "/")

	switch {
	case strings.HasPrefix(exe, "/nix/store/"):
		return ChannelNix
	case strings.Contains(slashed, "/Cellar/sq/"):
		return ChannelHomebrew
	case p.GOOS == "windows":
		return detectScoop(p.Getenv, slashed)
	case p.GOOS == "linux" && exe == "/usr/local/bin/sq" && p.Exists(ImageMarker):
		return ChannelImage
	case p.GOOS != "linux" || exe != "/usr/bin/sq":
		return ChannelUnknown
	case len(p.Glob("/var/lib/pacman/local/sq-bin-*")) > 0:
		return ChannelPacman
	case p.Exists(aptPin) &&
		(p.Exists("/var/lib/dpkg/info/sq.list") || len(p.Glob("/var/lib/dpkg/info/sq:*.list")) > 0):
		return ChannelApt
	case p.Exists(yumRepo) && p.Exists("/usr/bin/dnf"):
		return ChannelDNF
	default:
		return ChannelUnknown
	}
}

// InContainer reports whether sq is running in the sq container image, or in
// any Docker or Podman container, judging by the marker files that they create.
// Podman leaves its file out if there's a mount at /run, but also sets envar
// "container". Other runtimes, such as containerd under Kubernetes, may be
// detected only for the sq image.
func InContainer(p Probe) bool {
	if p.GOOS != "linux" {
		return false
	}
	return p.Exists("/.dockerenv") || p.Exists("/run/.containerenv") ||
		p.Getenv("container") == "podman" || p.Exists(ImageMarker)
}

// detectScoop returns the Scoop channel for the executable at path, with
// forward slashes, or ChannelUnknown if it isn't in a Scoop app dir. Scoop has
// a dir for each user, and a global one. Envars SCOOP and SCOOP_GLOBAL override
// the defaults. Windows paths are case-insensitive.
func detectScoop(getenv func(string) string, path string) Channel {
	path = strings.ToLower(path)
	inRoot := func(root, subdir string) bool {
		root = strings.ToLower(strings.TrimRight(strings.ReplaceAll(root, `\`, "/"), "/"))
		return root != "" && strings.HasPrefix(path, root+subdir+"/apps/sq/")
	}

	switch {
	case inRoot(getenv("SCOOP_GLOBAL"), ""), inRoot(getenv("ProgramData"), "/scoop"):
		return ChannelScoopGlobal
	case inRoot(getenv("SCOOP"), ""), strings.Contains(path, "/scoop/apps/sq/"):
		return ChannelScoop
	default:
		return ChannelUnknown
	}
}

// UpgradeHint returns how to upgrade sq for the channel, or empty if there's
// nothing to suggest. Nix users manage upgrades through their Nix config.
func UpgradeHint(ch Channel) string {
	switch ch {
	case ChannelHomebrew:
		return "brew upgrade sq"
	case ChannelScoop:
		return "scoop update sq"
	case ChannelScoopGlobal:
		return "scoop update sq --global"
	case ChannelApt:
		return "sudo apt update && sudo apt install --only-upgrade sq"
	case ChannelDNF:
		return "sudo dnf upgrade sq"
	case ChannelPacman:
		return "run the install command again, see https://sq.io/docs/install"
	case ChannelImage:
		return "docker pull ghcr.io/neilotoole/sq"
	case ChannelNix:
		return ""
	case ChannelUnknown:
	}
	return "see " + installDocsURL
}
