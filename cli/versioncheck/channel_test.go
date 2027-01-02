package versioncheck_test

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/versioncheck"
)

// aptList is the content of sq.list as install.sh writes it, and aptFuryList is
// what it wrote before v0.62.0.
const (
	aptList     = "deb [signed-by=/usr/share/keyrings/sq.gpg] https://pkg.sq.io/apt/ * *\n"
	aptFuryList = "deb [signed-by=/usr/share/keyrings/sq.gpg] https://apt.fury.io/neilotoole/ * *\n"
)

// aptPin is the content of the apt pin as install.sh writes it. aptFuryPin is
// what it wrote before v0.62.0, and aptOldPin is what it wrote before v0.58.0.
const (
	aptPinOther = "\nPackage: sq\nPin: version *\nPin-Priority: -1\n"
	aptPin      = "Package: sq\nPin: origin pkg.sq.io\nPin-Priority: 501\n" + aptPinOther
	aptOldPin   = "Package: sq\nPin: origin apt.fury.io\nPin-Priority: 501\n"
	aptFuryPin  = aptOldPin + aptPinOther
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
				"/var/lib/dpkg/info/sq.list":      "",
				"/etc/apt/sources.list.d/sq.list": aptList,
			},
			want: versioncheck.ChannelApt,
		},
		{
			name: "apt_fury", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq":       aptFuryPin,
				"/var/lib/dpkg/info/sq.list":      "",
				"/etc/apt/sources.list.d/sq.list": aptFuryList,
			},
			want: versioncheck.ChannelApt,
		},
		{
			// Without the pin, apt can replace sq with Sequoia's sq.
			name: "deb_without_pin", goos: "linux", exe: usrBin,
			files: map[string]string{"/var/lib/dpkg/info/sq.list": ""},
			want:  versioncheck.ChannelUnknown,
		},
		{
			// The old pin doesn't rule out Sequoia if apt has no index for the repo.
			name: "apt_old_pin", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptOldPin, "/var/lib/dpkg/info/sq.list": "",
				"/etc/apt/sources.list.d/sq.list": aptFuryList,
			},
			want: versioncheck.ChannelAptOldPin,
		},
		{
			name: "apt_old_pin_repo_removed", goos: "linux", exe: usrBin,
			files: map[string]string{"/etc/apt/preferences.d/sq": aptOldPin, "/var/lib/dpkg/info/sq.list": ""},
			want:  versioncheck.ChannelAptOldPin,
		},
		{
			name: "apt_repo_removed", goos: "linux", exe: usrBin,
			files: map[string]string{"/etc/apt/preferences.d/sq": aptPin, "/var/lib/dpkg/info/sq.list": ""},
			want:  versioncheck.ChannelUnknown,
		},
		{
			name: "apt_repo_commented_out", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptPin, "/var/lib/dpkg/info/sq.list": "",
				"/etc/apt/sources.list.d/sq.list": "# " + aptList,
			},
			want: versioncheck.ChannelUnknown,
		},
		{
			name: "apt_deb822", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptPin, "/var/lib/dpkg/info/sq.list": "",
				"/etc/apt/sources.list.d/sq.sources": "Types: deb\nURIs: https://pkg.sq.io/apt/\nSuites: *\n",
			},
			want: versioncheck.ChannelApt,
		},
		{
			name: "apt_fury_deb822", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptFuryPin, "/var/lib/dpkg/info/sq.list": "",
				"/etc/apt/sources.list.d/sq.sources": "Types: deb\nURIs: https://apt.fury.io/neilotoole/\nSuites: *\n",
			},
			want: versioncheck.ChannelApt,
		},
		{
			name: "apt_deb822_disabled", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptPin, "/var/lib/dpkg/info/sq.list": "",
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
				"/etc/apt/preferences.d/sq":        aptPin,
				"/var/lib/dpkg/info/sq:amd64.list": "",
				"/etc/apt/sources.list.d/sq.list":  aptList,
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
				"/var/lib/dpkg/info/sq.list":      "",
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
				"/var/lib/dpkg/info/sq.list":      "",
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
	require.Contains(t, string(data), "  replace_file \"$tmp/sq.list\" /etc/apt/sources.list.d/sq.list\n")
	require.Contains(t, string(data), "  replace_file \"$tmp/pin\" /etc/apt/preferences.d/sq\n")
	require.Contains(t, string(data), "  replace_file \"$tmp/repos/sq.repo\" /etc/yum.repos.d/sq.repo\n")

	_, pin, ok := strings.Cut(string(data), " > \"$tmp/pin\"\n")
	require.True(t, ok)
	pin, _, ok = strings.Cut(pin, "\nEOF\n")
	require.True(t, ok)
	require.Contains(t, pin+"\n", aptPinOther)

	// The pin has no effect unless it names the host in the repo's URL. It names
	// the old one too, because install.sh can stop before it changes the URL.
	require.Contains(t, pin, "Package: sq\nPin: origin pkg.sq.io\nPin-Priority: 501\n")
	require.Contains(t, pin, "Package: sq\nPin: origin apt.fury.io\nPin-Priority: 501\n")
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
		versioncheck.ChannelApt:         "sudo apt update && sudo apt install --only-upgrade sq",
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
