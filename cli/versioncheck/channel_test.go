package versioncheck_test

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	yaml "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/versioncheck"
)

// aptList is the content of sq.list as install.sh writes it, and aptFuryList is
// what it wrote before v0.62.0.
const (
	aptList     = "deb [signed-by=/usr/share/keyrings/sq.gpg] https://pkg.sq.io/apt/ * *\n"
	aptFuryList = "deb [signed-by=/usr/share/keyrings/sq.gpg] https://apt.fury.io/neilotoole/ * *\n"
)

// The content of the apt pin as install.sh writes it (aptPin), as it wrote it in
// v0.62.0 (aptBlockPin), from v0.58.1 to v0.61.0 (aptFuryBlockPin), and before
// that (aptOldPin).
const (
	aptPin = "Package: sq\nPin: origin pkg.sq.io\nPin-Priority: -2\n" +
		"\nPackage: sq\nPin: origin apt.fury.io\nPin-Priority: -2\n"
	aptPinOther     = "\nPackage: sq\nPin: version *\nPin-Priority: -1\n"
	aptBlockPin     = "Package: sq\nPin: origin pkg.sq.io\nPin-Priority: 501\n" + aptPinOther
	aptOldPin       = "Package: sq\nPin: origin apt.fury.io\nPin-Priority: 501\n"
	aptFuryBlockPin = aptOldPin + aptPinOther
)

// The files that dpkg has for the sqio package, and for the empty sq package
// that moves older installs to it.
const (
	dpkgSqio = "/var/lib/dpkg/info/sqio.list"
	dpkgSq   = "/var/lib/dpkg/info/sq.list"
)

// fakeProbe returns a Probe for a host with the given files, as a map of path
// to content, and envars.
func fakeProbe(goos, exe string, files, env map[string]string) versioncheck.Probe {
	return versioncheck.Probe{
		Getenv: envFunc(env),
		Exists: func(p string) bool {
			_, ok := files[p]
			return ok
		},
		ReadFile: func(p string) string { return files[p] },
		Glob: func(pattern string) []string {
			var matches []string
			for f := range files {
				if ok, _ := path.Match(pattern, f); ok {
					matches = append(matches, f)
				}
			}
			return matches
		},
		GOOS:       goos,
		Executable: exe,
	}
}

func TestDetectChannel(t *testing.T) {
	t.Parallel()

	const usrBin = "/usr/bin/sq"

	testCases := []struct {
		name  string
		goos  string
		exe   string
		files map[string]string
		env   map[string]string
		want  versioncheck.Channel
	}{
		{
			name: "homebrew_apple_silicon", goos: "darwin",
			exe:  "/opt/homebrew/Cellar/sq/0.58.2/bin/sq",
			want: versioncheck.ChannelHomebrew,
		},
		{
			name: "homebrew_intel", goos: "darwin",
			exe:  "/usr/local/Cellar/sq/0.58.2/bin/sq",
			want: versioncheck.ChannelHomebrew,
		},
		{
			name: "linuxbrew", goos: "linux",
			exe:  "/home/linuxbrew/.linuxbrew/Cellar/sq/0.58.2/bin/sq",
			want: versioncheck.ChannelHomebrew,
		},
		{
			name: "scoop_default", goos: "windows",
			exe:  `C:\Users\Neil\scoop\apps\sq\0.58.2\sq.exe`,
			env:  map[string]string{"USERPROFILE": `C:\Users\Neil`},
			want: versioncheck.ChannelScoop,
		},
		{
			name: "scoop_mixed_case", goos: "windows",
			exe:  `C:\Users\Neil\Scoop\Apps\SQ\current\sq.exe`,
			env:  map[string]string{"USERPROFILE": `c:\users\neil`},
			want: versioncheck.ChannelScoop,
		},
		{
			name: "scoop_custom_root", goos: "windows",
			exe:  `D:\Tools\apps\sq\current\sq.exe`,
			env:  map[string]string{"SCOOP": `D:\Tools\`},
			want: versioncheck.ChannelScoop,
		},
		{
			name: "scoop_global_root", goos: "windows",
			exe:  `C:\ProgramData\Packages\apps\sq\current\sq.exe`,
			env:  map[string]string{"SCOOP_GLOBAL": `C:\ProgramData\Packages`},
			want: versioncheck.ChannelScoopGlobal,
		},
		{
			name: "scoop_global_default", goos: "windows",
			exe:  `C:\ProgramData\scoop\apps\sq\0.58.2\sq.exe`,
			env:  map[string]string{"ProgramData": `C:\ProgramData`},
			want: versioncheck.ChannelScoopGlobal,
		},
		{
			name: "scoop_user_with_global_envars", goos: "windows",
			exe: `C:\Users\Neil\scoop\apps\sq\0.58.2\sq.exe`,
			env: map[string]string{
				"USERPROFILE": `C:\Users\Neil`, "ProgramData": `C:\ProgramData`, "SCOOP_GLOBAL": `D:\Scoop`,
			},
			want: versioncheck.ChannelScoop,
		},
		{
			name: "scoop_user_root_in_program_data", goos: "windows",
			exe:  `C:\ProgramData\scoop\apps\sq\0.58.2\sq.exe`,
			env:  map[string]string{"ProgramData": `C:\ProgramData`, "SCOOP": `C:\ProgramData\scoop`},
			want: versioncheck.ChannelScoop,
		},
		{
			// The root could be a global one, set in Scoop's config file.
			name: "scoop_unknown_root", goos: "windows",
			exe:  `D:\scoop\apps\sq\0.58.2\sq.exe`,
			env:  map[string]string{"USERPROFILE": `C:\Users\Neil`, "ProgramData": `C:\ProgramData`},
			want: versioncheck.ChannelUnknown,
		},
		{
			name: "windows_other", goos: "windows",
			exe:  `C:\Program Files\sq\sq.exe`,
			want: versioncheck.ChannelUnknown,
		},
		{
			name: "apt", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq":       aptPin,
				dpkgSqio:                          "",
				"/etc/apt/sources.list.d/sq.list": aptList,
			},
			want: versioncheck.ChannelApt,
		},
		{
			name: "deb_without_repo", goos: "linux", exe: usrBin,
			files: map[string]string{dpkgSqio: ""},
			want:  versioncheck.ChannelUnknown,
		},
		{
			// Nothing competes with sqio, so it doesn't need a pin.
			name: "apt_without_pin", goos: "linux", exe: usrBin,
			files: map[string]string{dpkgSqio: "", "/etc/apt/sources.list.d/sq.list": aptList},
			want:  versioncheck.ChannelApt,
		},
		{
			// The empty sq package moved this install to sqio.
			name: "apt_moved", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptBlockPin, dpkgSqio: "", dpkgSq: "",
				"/etc/apt/sources.list.d/sq.list": aptList,
			},
			want: versioncheck.ChannelApt,
		},
		{
			// As above, for an install that still uses the repo's old address.
			name: "apt_fury_moved", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptFuryBlockPin, dpkgSqio: "", dpkgSq: "",
				"/etc/apt/sources.list.d/sq.list": aptFuryList,
			},
			want: versioncheck.ChannelApt,
		},
		{
			// The old pin doesn't rule out Sequoia if apt has no index for the repo.
			name: "apt_moved_old_pin", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptOldPin, dpkgSqio: "", dpkgSq: "",
				"/etc/apt/sources.list.d/sq.list": aptFuryList,
			},
			want: versioncheck.ChannelAptOldPin,
		},
		{
			name: "apt_moved_old_pin_repo_removed", goos: "linux", exe: usrBin,
			files: map[string]string{"/etc/apt/preferences.d/sq": aptOldPin, dpkgSqio: "", dpkgSq: ""},
			want:  versioncheck.ChannelAptOldPin,
		},
		{
			// The current pin doesn't protect the empty sq package.
			name: "apt_moved_current_pin", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptPin, dpkgSqio: "", dpkgSq: "",
				"/etc/apt/sources.list.d/sq.list": aptList,
			},
			want: versioncheck.ChannelAptOldPin,
		},
		{
			name: "apt_moved_without_pin", goos: "linux", exe: usrBin,
			files: map[string]string{
				dpkgSqio: "", dpkgSq: "", "/etc/apt/sources.list.d/sq.list": aptList,
			},
			want: versioncheck.ChannelAptOldPin,
		},
		{
			// Once the empty sq package is gone, the old pin has no effect.
			name: "apt_old_pin", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptOldPin, dpkgSqio: "",
				"/etc/apt/sources.list.d/sq.list": aptFuryList,
			},
			want: versioncheck.ChannelApt,
		},
		{
			// This sq can't be from our .deb, which is called sqio.
			name: "deb_other_sq", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptPin, dpkgSq: "",
				"/etc/apt/sources.list.d/sq.list": aptList,
			},
			want: versioncheck.ChannelUnknown,
		},
		{
			name: "apt_repo_removed", goos: "linux", exe: usrBin,
			files: map[string]string{"/etc/apt/preferences.d/sq": aptPin, dpkgSqio: ""},
			want:  versioncheck.ChannelUnknown,
		},
		{
			name: "apt_repo_commented_out", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptPin, dpkgSqio: "",
				"/etc/apt/sources.list.d/sq.list": "# " + aptList,
			},
			want: versioncheck.ChannelUnknown,
		},
		{
			name: "apt_deb822", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptPin, dpkgSqio: "",
				"/etc/apt/sources.list.d/sq.sources": "Types: deb\nURIs: https://pkg.sq.io/apt/\nSuites: *\n",
			},
			want: versioncheck.ChannelApt,
		},
		{
			name: "apt_fury_deb822", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptFuryBlockPin, dpkgSqio: "", dpkgSq: "",
				"/etc/apt/sources.list.d/sq.sources": "Types: deb\nURIs: https://apt.fury.io/neilotoole/\nSuites: *\n",
			},
			want: versioncheck.ChannelApt,
		},
		{
			name: "apt_deb822_disabled", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptPin, dpkgSqio: "",
				"/etc/apt/sources.list.d/sq.sources": "Enabled: no\nTypes: deb\nURIs: https://pkg.sq.io/apt/\n",
			},
			want: versioncheck.ChannelUnknown,
		},
		{
			name: "apt_pin_without_package", goos: "linux", exe: usrBin,
			files: map[string]string{"/etc/apt/preferences.d/sq": aptPin},
			want:  versioncheck.ChannelUnknown,
		},
		{
			name: "apt_arch_qualified", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq":          aptPin,
				"/var/lib/dpkg/info/sqio:amd64.list": "",
				"/etc/apt/sources.list.d/sq.list":    aptList,
			},
			want: versioncheck.ChannelApt,
		},
		{
			name: "dnf", goos: "linux", exe: usrBin,
			files: map[string]string{"/usr/bin/dnf": "", "/etc/yum.repos.d/sq.repo": ""},
			want:  versioncheck.ChannelDNF,
		},
		{
			name: "rpm_without_repo", goos: "linux", exe: usrBin,
			files: map[string]string{"/usr/bin/dnf": "", "/usr/lib/sysimage/rpm": ""},
			want:  versioncheck.ChannelUnknown,
		},
		{
			name: "repo_without_dnf", goos: "linux", exe: usrBin,
			files: map[string]string{"/usr/bin/yum": "", "/etc/yum.repos.d/sq.repo": ""},
			want:  versioncheck.ChannelUnknown,
		},
		{
			name: "pacman", goos: "linux", exe: usrBin,
			files: map[string]string{"/var/lib/pacman/local/sq-bin-0.58.2-1": ""},
			want:  versioncheck.ChannelPacman,
		},
		{
			name: "linux_other_path", goos: "linux", exe: "/usr/local/bin/sq",
			files: map[string]string{
				"/etc/apt/preferences.d/sq":       aptPin,
				dpkgSqio:                          "",
				"/etc/apt/sources.list.d/sq.list": aptList,
			},
			want: versioncheck.ChannelUnknown,
		},
		{
			name: "linux_usr_bin_no_package", goos: "linux", exe: usrBin,
			want: versioncheck.ChannelUnknown,
		},
		{
			name: "nix", goos: "linux",
			exe:  "/nix/store/abc123-sq-0.58.2/bin/sq",
			want: versioncheck.ChannelNix,
		},
		{
			name: "image", goos: "linux", exe: "/usr/local/bin/sq",
			files: map[string]string{versioncheck.ImageMarker: "slim\n"},
			want:  versioncheck.ChannelImage,
		},
		{
			name: "image_full", goos: "linux", exe: "/usr/local/bin/sq",
			files: map[string]string{versioncheck.ImageMarker: "full\n"},
			want:  versioncheck.ChannelImageFull,
		},
		{
			name: "container_other_binary", goos: "linux", exe: "/usr/local/bin/sq",
			files: map[string]string{"/.dockerenv": "", "/entrypoint.sh": ""},
			want:  versioncheck.ChannelUnknown,
		},
		{
			name: "container_apt", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/.dockerenv":                     "",
				"/etc/apt/preferences.d/sq":       aptPin,
				dpkgSqio:                          "",
				"/etc/apt/sources.list.d/sq.list": aptList,
			},
			want: versioncheck.ChannelApt,
		},
		{
			name: "container_homebrew", goos: "linux",
			exe:   "/home/linuxbrew/.linuxbrew/Cellar/sq/0.58.2/bin/sq",
			files: map[string]string{"/run/.containerenv": ""},
			want:  versioncheck.ChannelHomebrew,
		},
		{
			name: "unknown_executable", goos: "darwin", exe: "",
			want: versioncheck.ChannelUnknown,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := fakeProbe(tc.goos, tc.exe, tc.files, tc.env)
			require.Equal(t, tc.want, versioncheck.DetectChannel(p))
		})
	}
}

// TestImageMarker verifies that the sq container image has the file that
// DetectChannel looks for, and sq at the path that it expects.
func TestImageMarker(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("..", "..", "packages", "docker", "alpine.Dockerfile"))
	require.NoError(t, err)
	require.Contains(t, string(data), "\nRUN echo slim > "+versioncheck.ImageMarker+"\n")
	_, full, ok := strings.Cut(string(data), "\nFROM base AS full\n")
	require.True(t, ok)
	full, _, _ = strings.Cut(full, "\nFROM ")
	require.Contains(t, full, "\nRUN echo full > "+versioncheck.ImageMarker+"\n")
	require.Contains(t, string(data), "/sq /usr/local/bin/sq\n")
}

// TestInstallScript verifies that install.sh writes the files, and the pin,
// that DetectChannel looks for.
func TestInstallScript(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("..", "..", "install.sh"))
	require.NoError(t, err)
	require.Contains(t, string(data), "  echo \""+strings.TrimSpace(aptList)+"\" > \"$tmp/sq.list\"\n")
	require.Contains(t, string(data), "  stage_file \"$tmp/sq.list\" /etc/apt/sources.list.d/sq.list\n")
	require.Contains(t, string(data), "  stage_file \"$tmp/sq-pin\" /etc/apt/preferences.d/sq\n")
	require.Contains(t, string(data), "  stage_file \"$tmp/repos/sq.repo\" /etc/yum.repos.d/sq.repo\n")

	_, pin, ok := strings.Cut(string(data), " > \"$tmp/sq-pin\"\n")
	require.True(t, ok)
	pin, _, ok = strings.Cut(pin, "\nEOF\n")
	require.True(t, ok)
	require.Contains(t, pin+"\n", "\n"+aptPin)
	// sq v0.58.1 to v0.62.0 takes this text to mean that apt can't replace it with
	// Sequoia, and then its update notice suggests an apt command, which would.
	require.NotContains(t, pin, "Pin-Priority: -1")

	// The rule that prefers our sqio must be in place before sqio is installed.
	before, _, ok := strings.Cut(string(data), "\n  apt install -y sqio sq-\n")
	require.True(t, ok)
	require.Contains(t, before, "  stage_file \"$tmp/sqio-pin\" /etc/apt/preferences.d/sqio\n")
	_, rule, ok := strings.Cut(before, " > \"$tmp/sqio-pin\"\n")
	require.True(t, ok)
	require.Contains(t, rule, "\nPackage: sqio\nPin: origin pkg.sq.io\nPin-Priority: 501\n")
	require.Contains(t, rule, "\nPackage: sqio\nPin: origin apt.fury.io\nPin-Priority: 501\nEOF\n")
	require.Contains(t, string(data), "\n  apt install -y sqio sq-\n")

	// The notice about the new package name links to a section of the docs.
	require.Contains(t, string(data), " https://sq.io/docs/install/other#sqio\n")
	docs, err := os.ReadFile(filepath.Join("..", "..", "site", "content", "en", "docs", "install", "other.md"))
	require.NoError(t, err)
	require.Contains(t, string(docs), "\nurl: /docs/install/other\n")
	require.Contains(t, string(docs), " {#sqio}\n")
}

// TestDebPackage verifies that the .deb has the name that DetectChannel looks
// for, and that it conflicts with every version of the sq package except the
// empty one in the sq apt repo, which moves older installs to it. If those
// versions differ, apt can't move them.
func TestDebPackage(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("..", "..", ".goreleaser.yml"))
	require.NoError(t, err)
	type override struct {
		PackageName string   `yaml:"package_name"`
		Conflicts   []string `yaml:"conflicts"`
		Replaces    []string `yaml:"replaces"`
	}
	type nfpm struct {
		Overrides map[string]override `yaml:"overrides"`
	}
	var cfg struct {
		NFPMs []nfpm `yaml:"nfpms"`
	}
	require.NoError(t, yaml.Unmarshal(data, &cfg))
	require.Len(t, cfg.NFPMs, 1)
	require.Len(t, cfg.NFPMs[0].Overrides, 1, "only the .deb is renamed")
	deb := cfg.NFPMs[0].Overrides["deb"]

	// The version is a literal, because the empty package is only published once.
	require.Equal(t, "sqio", deb.PackageName)
	require.Equal(t, []string{"sq (<< 0.63.0)", "sq (>> 0.63.0)"}, deb.Conflicts)
	require.Equal(t, []string{"sq (<< 0.63.0)"}, deb.Replaces)

	data, err = os.ReadFile(filepath.Join("..", "..", "packages", "apt", "sq", "control"))
	require.NoError(t, err)
	control := "\n" + string(data)
	require.Contains(t, control, "\nPackage: sq\n")
	require.Contains(t, control, "\nVersion: 0.63.0\n")
	require.Contains(t, control, "\nArchitecture: all\n")
	// Our repo may also have sqio 0.0.1, an empty package that reserved the name.
	require.Contains(t, control, "\nDepends: sqio (>= 0.63.0)\n")
	// install.sh uses the homepage to tell our sq from Sequoia.
	require.Contains(t, control, "\nHomepage: https://sq.io\n")
}

func TestHostProbe(t *testing.T) {
	t.Parallel()

	p := versioncheck.HostProbe()
	require.NotEmpty(t, p.GOOS)
	require.NotEmpty(t, p.Executable)
	require.True(t, p.Exists(p.Executable))
}

func TestUpgradeHint(t *testing.T) {
	t.Parallel()

	testCases := map[versioncheck.Channel]string{
		versioncheck.ChannelHomebrew:    "brew upgrade sq",
		versioncheck.ChannelScoop:       "scoop update sq",
		versioncheck.ChannelScoopGlobal: "scoop update sq --global (as administrator)",
		versioncheck.ChannelApt:         "sudo apt update && sudo apt install --only-upgrade sqio",
		versioncheck.ChannelAptOldPin:   "run the install command again, see https://sq.io/docs/install",
		versioncheck.ChannelDNF:         "sudo dnf upgrade sq",
		versioncheck.ChannelPacman:      "run the install command again, see https://sq.io/docs/install",
		versioncheck.ChannelImage:       "docker pull ghcr.io/neilotoole/sq",
		versioncheck.ChannelImageFull:   "docker pull ghcr.io/neilotoole/sq:full",
		versioncheck.ChannelNix:         "",
		versioncheck.ChannelUnknown:     "see https://sq.io/docs/install#upgrade",
	}

	for ch, want := range testCases {
		require.Equal(t, want, versioncheck.UpgradeHint(ch), string(ch))
	}
}
