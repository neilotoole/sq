package updatecheck_test

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/updatecheck"
)

// aptList is the content of sq.list as install.sh writes it.
const aptList = "deb [signed-by=/usr/share/keyrings/sq.gpg] https://apt.fury.io/neilotoole/ * *\n"

// aptPin is the content of the apt pin as install.sh writes it, and aptOldPin
// is what it wrote before v0.58.0.
const (
	aptOldPin = "Package: sq\nPin: origin apt.fury.io\nPin-Priority: 501\n"
	aptPin    = aptOldPin + "\nPackage: sq\nPin: version *\nPin-Priority: -1\n"
)

// fakeProbe returns a Probe for a host with the given files, as a map of path
// to content, and envars.
func fakeProbe(goos, exe string, files, env map[string]string) updatecheck.Probe {
	return updatecheck.Probe{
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
		want  updatecheck.Channel
	}{
		{
			name: "homebrew_apple_silicon", goos: "darwin",
			exe:  "/opt/homebrew/Cellar/sq/0.58.2/bin/sq",
			want: updatecheck.ChannelHomebrew,
		},
		{
			name: "homebrew_intel", goos: "darwin",
			exe:  "/usr/local/Cellar/sq/0.58.2/bin/sq",
			want: updatecheck.ChannelHomebrew,
		},
		{
			name: "linuxbrew", goos: "linux",
			exe:  "/home/linuxbrew/.linuxbrew/Cellar/sq/0.58.2/bin/sq",
			want: updatecheck.ChannelHomebrew,
		},
		{
			name: "scoop_default", goos: "windows",
			exe:  `C:\Users\Neil\scoop\apps\sq\0.58.2\sq.exe`,
			env:  map[string]string{"USERPROFILE": `C:\Users\Neil`},
			want: updatecheck.ChannelScoop,
		},
		{
			name: "scoop_mixed_case", goos: "windows",
			exe:  `C:\Users\Neil\Scoop\Apps\SQ\current\sq.exe`,
			env:  map[string]string{"USERPROFILE": `c:\users\neil`},
			want: updatecheck.ChannelScoop,
		},
		{
			name: "scoop_custom_root", goos: "windows",
			exe:  `D:\Tools\apps\sq\current\sq.exe`,
			env:  map[string]string{"SCOOP": `D:\Tools\`},
			want: updatecheck.ChannelScoop,
		},
		{
			name: "scoop_global_root", goos: "windows",
			exe:  `C:\ProgramData\Packages\apps\sq\current\sq.exe`,
			env:  map[string]string{"SCOOP_GLOBAL": `C:\ProgramData\Packages`},
			want: updatecheck.ChannelScoopGlobal,
		},
		{
			name: "scoop_global_default", goos: "windows",
			exe:  `C:\ProgramData\scoop\apps\sq\0.58.2\sq.exe`,
			env:  map[string]string{"ProgramData": `C:\ProgramData`},
			want: updatecheck.ChannelScoopGlobal,
		},
		{
			name: "scoop_user_with_global_envars", goos: "windows",
			exe: `C:\Users\Neil\scoop\apps\sq\0.58.2\sq.exe`,
			env: map[string]string{
				"USERPROFILE": `C:\Users\Neil`, "ProgramData": `C:\ProgramData`, "SCOOP_GLOBAL": `D:\Scoop`,
			},
			want: updatecheck.ChannelScoop,
		},
		{
			name: "scoop_user_root_in_program_data", goos: "windows",
			exe:  `C:\ProgramData\scoop\apps\sq\0.58.2\sq.exe`,
			env:  map[string]string{"ProgramData": `C:\ProgramData`, "SCOOP": `C:\ProgramData\scoop`},
			want: updatecheck.ChannelScoop,
		},
		{
			// The root could be a global one, set in Scoop's config file.
			name: "scoop_unknown_root", goos: "windows",
			exe:  `D:\scoop\apps\sq\0.58.2\sq.exe`,
			env:  map[string]string{"USERPROFILE": `C:\Users\Neil`, "ProgramData": `C:\ProgramData`},
			want: updatecheck.ChannelUnknown,
		},
		{
			name: "windows_other", goos: "windows",
			exe:  `C:\Program Files\sq\sq.exe`,
			want: updatecheck.ChannelUnknown,
		},
		{
			name: "apt", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq":       aptPin,
				"/var/lib/dpkg/info/sq.list":      "",
				"/etc/apt/sources.list.d/sq.list": aptList,
			},
			want: updatecheck.ChannelApt,
		},
		{
			// Without the pin, apt can replace sq with Sequoia's sq.
			name: "deb_without_pin", goos: "linux", exe: usrBin,
			files: map[string]string{"/var/lib/dpkg/info/sq.list": ""},
			want:  updatecheck.ChannelUnknown,
		},
		{
			// The old pin doesn't rule out Sequoia if apt has no index for the repo.
			name: "apt_old_pin", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptOldPin, "/var/lib/dpkg/info/sq.list": "",
				"/etc/apt/sources.list.d/sq.list": aptList,
			},
			want: updatecheck.ChannelAptOldPin,
		},
		{
			name: "apt_old_pin_repo_removed", goos: "linux", exe: usrBin,
			files: map[string]string{"/etc/apt/preferences.d/sq": aptOldPin, "/var/lib/dpkg/info/sq.list": ""},
			want:  updatecheck.ChannelAptOldPin,
		},
		{
			name: "apt_repo_removed", goos: "linux", exe: usrBin,
			files: map[string]string{"/etc/apt/preferences.d/sq": aptPin, "/var/lib/dpkg/info/sq.list": ""},
			want:  updatecheck.ChannelUnknown,
		},
		{
			name: "apt_repo_commented_out", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptPin, "/var/lib/dpkg/info/sq.list": "",
				"/etc/apt/sources.list.d/sq.list": "# " + aptList,
			},
			want: updatecheck.ChannelUnknown,
		},
		{
			name: "apt_deb822", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptPin, "/var/lib/dpkg/info/sq.list": "",
				"/etc/apt/sources.list.d/sq.sources": "Types: deb\nURIs: https://apt.fury.io/neilotoole/\nSuites: *\n",
			},
			want: updatecheck.ChannelApt,
		},
		{
			name: "apt_deb822_disabled", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq": aptPin, "/var/lib/dpkg/info/sq.list": "",
				"/etc/apt/sources.list.d/sq.sources": "Enabled: no\nTypes: deb\nURIs: https://apt.fury.io/neilotoole/\n",
			},
			want: updatecheck.ChannelUnknown,
		},
		{
			name: "apt_pin_without_package", goos: "linux", exe: usrBin,
			files: map[string]string{"/etc/apt/preferences.d/sq": aptPin},
			want:  updatecheck.ChannelUnknown,
		},
		{
			name: "apt_arch_qualified", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/etc/apt/preferences.d/sq":        aptPin,
				"/var/lib/dpkg/info/sq:amd64.list": "",
				"/etc/apt/sources.list.d/sq.list":  aptList,
			},
			want: updatecheck.ChannelApt,
		},
		{
			name: "dnf", goos: "linux", exe: usrBin,
			files: map[string]string{"/usr/bin/dnf": "", "/etc/yum.repos.d/sq.repo": ""},
			want:  updatecheck.ChannelDNF,
		},
		{
			name: "rpm_without_repo", goos: "linux", exe: usrBin,
			files: map[string]string{"/usr/bin/dnf": "", "/usr/lib/sysimage/rpm": ""},
			want:  updatecheck.ChannelUnknown,
		},
		{
			name: "repo_without_dnf", goos: "linux", exe: usrBin,
			files: map[string]string{"/usr/bin/yum": "", "/etc/yum.repos.d/sq.repo": ""},
			want:  updatecheck.ChannelUnknown,
		},
		{
			name: "pacman", goos: "linux", exe: usrBin,
			files: map[string]string{"/var/lib/pacman/local/sq-bin-0.58.2-1": ""},
			want:  updatecheck.ChannelPacman,
		},
		{
			name: "linux_other_path", goos: "linux", exe: "/usr/local/bin/sq",
			files: map[string]string{
				"/etc/apt/preferences.d/sq":       aptPin,
				"/var/lib/dpkg/info/sq.list":      "",
				"/etc/apt/sources.list.d/sq.list": aptList,
			},
			want: updatecheck.ChannelUnknown,
		},
		{
			name: "linux_usr_bin_no_package", goos: "linux", exe: usrBin,
			want: updatecheck.ChannelUnknown,
		},
		{
			name: "nix", goos: "linux",
			exe:  "/nix/store/abc123-sq-0.58.2/bin/sq",
			want: updatecheck.ChannelNix,
		},
		{
			name: "image", goos: "linux", exe: "/usr/local/bin/sq",
			files: map[string]string{updatecheck.ImageMarker: "slim\n"},
			want:  updatecheck.ChannelImage,
		},
		{
			name: "image_full", goos: "linux", exe: "/usr/local/bin/sq",
			files: map[string]string{updatecheck.ImageMarker: "full\n"},
			want:  updatecheck.ChannelImageFull,
		},
		{
			name: "container_other_binary", goos: "linux", exe: "/usr/local/bin/sq",
			files: map[string]string{"/.dockerenv": "", "/entrypoint.sh": ""},
			want:  updatecheck.ChannelUnknown,
		},
		{
			name: "container_apt", goos: "linux", exe: usrBin,
			files: map[string]string{
				"/.dockerenv":                     "",
				"/etc/apt/preferences.d/sq":       aptPin,
				"/var/lib/dpkg/info/sq.list":      "",
				"/etc/apt/sources.list.d/sq.list": aptList,
			},
			want: updatecheck.ChannelApt,
		},
		{
			name: "container_homebrew", goos: "linux",
			exe:   "/home/linuxbrew/.linuxbrew/Cellar/sq/0.58.2/bin/sq",
			files: map[string]string{"/run/.containerenv": ""},
			want:  updatecheck.ChannelHomebrew,
		},
		{
			name: "unknown_executable", goos: "darwin", exe: "",
			want: updatecheck.ChannelUnknown,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := fakeProbe(tc.goos, tc.exe, tc.files, tc.env)
			require.Equal(t, tc.want, updatecheck.DetectChannel(p))
		})
	}
}

func TestInContainer(t *testing.T) {
	t.Parallel()

	docker, podman := map[string]string{"/.dockerenv": ""}, map[string]string{"/run/.containerenv": ""}
	require.True(t, updatecheck.InContainer(fakeProbe("linux", "", docker, nil)))
	require.True(t, updatecheck.InContainer(fakeProbe("linux", "", podman, nil)))
	require.True(t, updatecheck.InContainer(fakeProbe("linux", "", map[string]string{updatecheck.ImageMarker: ""}, nil)))
	require.True(t, updatecheck.InContainer(fakeProbe("linux", "", nil, map[string]string{"container": "podman"})))
	require.True(t, updatecheck.InContainer(fakeProbe("linux", "", nil, map[string]string{"container": "oci"})))
	require.False(t, updatecheck.InContainer(fakeProbe("linux", "", nil, nil)))
	require.False(t, updatecheck.InContainer(fakeProbe("linux", "", nil, map[string]string{"container": "flatpak"})))
	require.False(t, updatecheck.InContainer(fakeProbe("darwin", "", docker, nil)))
}

// TestImageMarker verifies that the sq container image has the file that
// DetectChannel looks for, and sq at the path that it expects.
func TestImageMarker(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("..", "..", "packages", "docker", "alpine.Dockerfile"))
	require.NoError(t, err)
	require.Contains(t, string(data), "\nRUN echo slim > "+updatecheck.ImageMarker+"\n")
	_, full, ok := strings.Cut(string(data), "\nFROM base AS full\n")
	require.True(t, ok)
	full, _, _ = strings.Cut(full, "\nFROM ")
	require.Contains(t, full, "\nRUN echo full > "+updatecheck.ImageMarker+"\n")
	require.Contains(t, string(data), "/sq /usr/local/bin/sq\n")
}

// TestInstallScript verifies that install.sh writes the files, and the pin,
// that DetectChannel looks for.
func TestInstallScript(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("..", "..", "install.sh"))
	require.NoError(t, err)
	require.Contains(t, string(data), " > /etc/apt/sources.list.d/sq.list\n")
	require.Contains(t, string(data), " > /etc/yum.repos.d/sq.repo\n")

	_, pin, ok := strings.Cut(string(data), " > /etc/apt/preferences.d/sq\n")
	require.True(t, ok)
	pin, _, ok = strings.Cut(pin, "\nEOF\n")
	require.True(t, ok)
	require.Contains(t, pin+"\n", "\nPackage: sq\nPin: version *\nPin-Priority: -1\n")
}

func TestHostProbe(t *testing.T) {
	t.Parallel()

	p := updatecheck.HostProbe()
	require.NotEmpty(t, p.GOOS)
	require.NotEmpty(t, p.Executable)
	require.True(t, p.Exists(p.Executable))
}

func TestUpgradeHint(t *testing.T) {
	t.Parallel()

	testCases := map[updatecheck.Channel]string{
		updatecheck.ChannelHomebrew:    "brew upgrade sq",
		updatecheck.ChannelScoop:       "scoop update sq",
		updatecheck.ChannelScoopGlobal: "scoop update sq --global (as administrator)",
		updatecheck.ChannelApt:         "sudo apt update && sudo apt install --only-upgrade sq",
		updatecheck.ChannelAptOldPin:   "run the install command again, see https://sq.io/docs/install",
		updatecheck.ChannelDNF:         "sudo dnf upgrade sq",
		updatecheck.ChannelPacman:      "run the install command again, see https://sq.io/docs/install",
		updatecheck.ChannelImage:       "docker pull ghcr.io/neilotoole/sq",
		updatecheck.ChannelImageFull:   "docker pull ghcr.io/neilotoole/sq:full",
		updatecheck.ChannelNix:         "",
		updatecheck.ChannelUnknown:     "see https://sq.io/docs/install#upgrade",
	}

	for ch, want := range testCases {
		require.Equal(t, want, updatecheck.UpgradeHint(ch), string(ch))
	}
}
