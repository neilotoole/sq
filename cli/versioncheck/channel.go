package versioncheck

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
	ChannelImage       Channel = "image"      // The slim sq container image.
	ChannelImageFull   Channel = "image_full" // The full sq container image.
	ChannelNix         Channel = "nix"
	ChannelHomebrew    Channel = "homebrew"
	ChannelScoop       Channel = "scoop"
	ChannelScoopGlobal Channel = "scoop_global"
	ChannelPacman      Channel = "pacman"
	ChannelApt         Channel = "apt"         // The sq apt repo.
	ChannelAptOldPin   Channel = "apt_old_pin" // Set up by install.sh before v0.58.0.
	ChannelDNF         Channel = "dnf"         // The sq yum repo.
)

// Files that tell DetectChannel how sq was installed.
const (
	// ImageMarker is a file that only the sq container image has. It holds the
	// variant, slim or full. It's created in packages/docker/alpine.Dockerfile.
	ImageMarker = "/etc/sq-image"

	// aptPin is the apt pin that install.sh writes. It makes apt prefer the sq
	// repo to the unrelated Sequoia package in Debian and Ubuntu, which is also
	// named sq, and has a higher version.
	aptPin = "/etc/apt/preferences.d/sq"

	// aptPinBlock is the line in aptPin that stops apt from installing any other
	// sq. Before v0.58.0, install.sh didn't write it. Without it, apt can replace
	// sq with Sequoia if it has no package index for the sq repo, for example
	// because the repo is disabled or unreachable.
	aptPinBlock = "Pin-Priority: -1"

	// aptList is the apt repo config that install.sh writes, and aptSources is
	// what "apt modernize-sources" converts it to.
	aptList    = "/etc/apt/sources.list.d/sq.list"
	aptSources = "/etc/apt/sources.list.d/sq.sources"

	// aptRepo is part of the URL of the sq apt repo.
	aptRepo = "//apt.fury.io/neilotoole"

	// yumRepo is the yum repo config that install.sh writes.
	yumRepo = "/etc/yum.repos.d/sq.repo"
)

// installDocsURL is the Upgrade section of the install docs.
const installDocsURL = "https://sq.io/docs/install#upgrade"

// Probe is what DetectChannel and InContainer need to know about the host.
// HostProbe returns the real one; tests construct their own.
type Probe struct {
	// Getenv is typically os.Getenv.
	Getenv func(key string) string

	// Exists reports whether a file exists at path.
	Exists func(path string) bool

	// ReadFile returns the content of the file at path, or empty if it can't be
	// read.
	ReadFile func(path string) string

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
		ReadFile: func(path string) string {
			data, _ := os.ReadFile(path)
			return string(data)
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
		if strings.TrimSpace(p.ReadFile(ImageMarker)) == "full" {
			return ChannelImageFull
		}
		return ChannelImage
	case p.GOOS != "linux" || exe != "/usr/bin/sq":
		return ChannelUnknown
	case len(p.Glob("/var/lib/pacman/local/sq-bin-*")) > 0:
		return ChannelPacman
	case p.Exists("/var/lib/dpkg/info/sq.list"), len(p.Glob("/var/lib/dpkg/info/sq:*.list")) > 0:
		return detectApt(p)
	case p.Exists(yumRepo) && p.Exists("/usr/bin/dnf"):
		return ChannelDNF
	default:
		return ChannelUnknown
	}
}

// InContainer reports whether sq is running in the sq container image, or in
// any Linux container run by Docker or Podman, judging by the marker files that
// they create. Podman leaves its file out if there's a mount at /run, but envar
// "container" is also set, by Podman or by the image: Red Hat's images set it to
// "oci". Other runtimes, such as containerd under Kubernetes, may be detected
// only for the sq image.
func InContainer(p Probe) bool {
	if p.GOOS != "linux" {
		return false
	}
	if env := p.Getenv("container"); env == "podman" || env == "oci" {
		return true
	}
	return p.Exists("/.dockerenv") || p.Exists("/run/.containerenv") || p.Exists(ImageMarker)
}

// detectApt returns the channel for an sq that dpkg installed. A .deb that was
// installed directly, without install.sh, has no pin.
func detectApt(p Probe) Channel {
	switch {
	case !p.Exists(aptPin):
		return ChannelUnknown
	case !strings.Contains(p.ReadFile(aptPin), aptPinBlock):
		return ChannelAptOldPin
	case !aptRepoEnabled(p):
		return ChannelUnknown
	default:
		return ChannelApt
	}
}

// aptRepoEnabled reports whether the sq apt repo is set up and enabled. Ubuntu
// disables other repos when it upgrades to a new release.
func aptRepoEnabled(p Probe) bool {
	for line := range strings.Lines(p.ReadFile(aptList)) {
		if strings.HasPrefix(strings.TrimSpace(line), "deb ") && strings.Contains(line, aptRepo) {
			return true
		}
	}

	for stanza := range strings.SplitSeq(p.ReadFile(aptSources), "\n\n") {
		enabled, isSQ := true, false
		for line := range strings.Lines(stanza) {
			key, value, _ := strings.Cut(line, ":")
			switch strings.ToLower(key) {
			case "enabled":
				enabled = strings.EqualFold(strings.TrimSpace(value), "yes")
			case "uris":
				isSQ = strings.Contains(value, aptRepo)
			}
		}
		if enabled && isSQ {
			return true
		}
	}
	return false
}

// detectScoop returns the Scoop channel for the executable at path, with
// forward slashes, or ChannelUnknown if it isn't in a Scoop app dir. Scoop has
// a dir for each user, and a global one. Envars SCOOP and SCOOP_GLOBAL override
// the defaults, so they're checked first. Windows paths are case-insensitive.
func detectScoop(getenv func(string) string, path string) Channel {
	path = strings.ToLower(path)
	inRoot := func(root, subdir string) bool {
		root = strings.ToLower(strings.TrimRight(strings.ReplaceAll(root, `\`, "/"), "/"))
		return root != "" && strings.HasPrefix(path, root+subdir+"/apps/sq/")
	}

	switch {
	case inRoot(getenv("SCOOP_GLOBAL"), ""):
		return ChannelScoopGlobal
	case inRoot(getenv("SCOOP"), ""):
		return ChannelScoop
	case inRoot(getenv("ProgramData"), "/scoop"):
		return ChannelScoopGlobal
	case inRoot(getenv("USERPROFILE"), "/scoop"):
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
		return "scoop update sq --global (as administrator)"
	case ChannelApt:
		return "sudo apt update && sudo apt install --only-upgrade sq"
	case ChannelDNF:
		return "sudo dnf upgrade sq"
	case ChannelPacman, ChannelAptOldPin:
		// For apt, install.sh also replaces the pin.
		return "run the install command again, see https://sq.io/docs/install"
	case ChannelImage:
		return "docker pull ghcr.io/neilotoole/sq"
	case ChannelImageFull:
		return "docker pull ghcr.io/neilotoole/sq:full"
	case ChannelNix:
		return ""
	case ChannelUnknown:
	}
	return "see " + installDocsURL
}
