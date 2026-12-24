package updatecheck_test

import (
	"path"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/updatecheck"
)

// fakeProbe returns a Probe for a host with the given files and envars.
func fakeProbe(goos, exe string, files []string, env map[string]string) updatecheck.Probe {
	return updatecheck.Probe{
		Getenv: envFunc(env),
		Exists: func(p string) bool {
			for _, f := range files {
				if f == p {
					return true
				}
			}
			return false
		},
		Glob: func(pattern string) []string {
			var matches []string
			for _, f := range files {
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
		files []string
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
			want: updatecheck.ChannelScoop,
		},
		{
			name: "scoop_mixed_case", goos: "windows",
			exe:  `C:\Users\Neil\Scoop\Apps\SQ\current\sq.exe`,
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
			want: updatecheck.ChannelScoop,
		},
		{
			name: "windows_other", goos: "windows",
			exe:  `C:\Program Files\sq\sq.exe`,
			want: updatecheck.ChannelUnknown,
		},
		{
			name: "apt", goos: "linux", exe: usrBin,
			files: []string{"/var/lib/dpkg/info/sq.list"},
			want:  updatecheck.ChannelApt,
		},
		{
			name: "apt_arch_qualified", goos: "linux", exe: usrBin,
			files: []string{"/var/lib/dpkg/info/sq:amd64.list"},
			want:  updatecheck.ChannelApt,
		},
		{
			name: "dnf", goos: "linux", exe: usrBin,
			files: []string{"/usr/bin/dnf", "/var/lib/rpm"},
			want:  updatecheck.ChannelDNF,
		},
		{
			name: "dnf_sysimage", goos: "linux", exe: usrBin,
			files: []string{"/usr/bin/dnf", "/usr/lib/sysimage/rpm"},
			want:  updatecheck.ChannelDNF,
		},
		{
			name: "rpm_without_dnf", goos: "linux", exe: usrBin,
			files: []string{"/usr/bin/zypper", "/usr/lib/sysimage/rpm"},
			want:  updatecheck.ChannelUnknown,
		},
		{
			name: "pacman", goos: "linux", exe: usrBin,
			files: []string{"/var/lib/pacman/local/sq-bin-0.58.2-1"},
			want:  updatecheck.ChannelPacman,
		},
		{
			name: "linux_other_path", goos: "linux", exe: "/usr/local/bin/sq",
			files: []string{"/var/lib/dpkg/info/sq.list"},
			want:  updatecheck.ChannelUnknown,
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
			name: "image_docker", goos: "linux", exe: "/usr/local/bin/sq",
			files: []string{"/.dockerenv", "/entrypoint.sh"},
			want:  updatecheck.ChannelImage,
		},
		{
			name: "image_podman", goos: "linux", exe: "/usr/local/bin/sq",
			files: []string{"/run/.containerenv", "/entrypoint.sh"},
			want:  updatecheck.ChannelImage,
		},
		{
			name: "container_other_binary", goos: "linux", exe: "/usr/local/bin/sq",
			files: []string{"/.dockerenv"},
			want:  updatecheck.ChannelUnknown,
		},
		{
			name: "container_apt", goos: "linux", exe: usrBin,
			files: []string{"/.dockerenv", "/var/lib/dpkg/info/sq.list"},
			want:  updatecheck.ChannelApt,
		},
		{
			name: "container_homebrew", goos: "linux",
			exe:   "/home/linuxbrew/.linuxbrew/Cellar/sq/0.58.2/bin/sq",
			files: []string{"/run/.containerenv"},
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

	docker, podman := []string{"/.dockerenv"}, []string{"/run/.containerenv"}
	require.True(t, updatecheck.InContainer(fakeProbe("linux", "", docker, nil)))
	require.True(t, updatecheck.InContainer(fakeProbe("linux", "", podman, nil)))
	require.False(t, updatecheck.InContainer(fakeProbe("linux", "", nil, nil)))
	require.False(t, updatecheck.InContainer(fakeProbe("darwin", "", docker, nil)))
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
		updatecheck.ChannelHomebrew: "brew upgrade sq",
		updatecheck.ChannelScoop:    "scoop update sq",
		updatecheck.ChannelApt:      "sudo apt update && sudo apt install --only-upgrade sq",
		updatecheck.ChannelDNF:      "sudo dnf upgrade sq",
		updatecheck.ChannelPacman:   "run the install command again, see https://sq.io/docs/install",
		updatecheck.ChannelImage:    "docker pull ghcr.io/neilotoole/sq",
		updatecheck.ChannelNix:      "",
		updatecheck.ChannelUnknown:  "see https://sq.io/docs/install#upgrade",
	}

	for ch, want := range testCases {
		require.Equal(t, want, updatecheck.UpgradeHint(ch), string(ch))
	}
}
