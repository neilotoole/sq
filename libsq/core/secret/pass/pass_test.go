// The tests in this file install POSIX shell stubs on PATH to drive the
// resolver without a real pass, gopass or passage, a password store, or a
// GPG or age key. The stubs can't run on Windows, so neither do the tests.
//go:build !windows

package pass_test

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/secret/pass"
	"github.com/neilotoole/sq/testh/tu"
)

// installStub writes a stub named name into a new dir, which becomes the
// first entry of PATH, and returns the stub's path. The stub writes its
// arguments to the returned argsFile, one per line and one block per call,
// then runs script.
func installStub(t *testing.T, name, script string) (binPath, argsFile string) {
	t.Helper()
	dir := tu.TempDir(t)
	argsFile = filepath.Join(dir, "args")
	binPath = filepath.Join(dir, name)
	src := "#!/bin/sh\nprintf '%s\\n' \"$@\" >>'" + argsFile + "'\n" + script + "\n"
	require.NoError(t, os.WriteFile(binPath, []byte(src), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return binPath, argsFile
}

// installOutput installs a stub that prints stdout and exits 0.
func installOutput(t *testing.T, name, stdout string) (binPath, argsFile string) {
	t.Helper()
	t.Setenv("SQ_TEST_PASS_STDOUT", stdout)
	return installStub(t, name, `printf '%s' "$SQ_TEST_PASS_STDOUT"`)
}

// installFailure installs a stub that prints stderr and exits 1.
func installFailure(t *testing.T, name, stderr string) {
	t.Helper()
	t.Setenv("SQ_TEST_PASS_STDERR", stderr)
	installStub(t, name, `printf '%s\n' "$SQ_TEST_PASS_STDERR" >&2; exit 1`)
}

func requireArgs(t *testing.T, argsFile string, want ...string) {
	t.Helper()
	got, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	require.Equal(t, strings.Join(want, "\n")+"\n", string(got))
}

func TestResolver_Binary(t *testing.T) {
	const val = "hunter2"
	testCases := []struct {
		name     string
		envar    string
		stub     string
		wantArgs []string
	}{
		{"unset", "", "pass", []string{"show", "--", "db/sakila"}},
		{"pass", "pass", "pass", []string{"show", "--", "db/sakila"}},
		{"gopass", "gopass", "gopass", []string{"show", "-o", "--", "db/sakila"}},
		{"passage", "passage", "passage", []string{"show", "--", "db/sakila"}},
		{"unknown", "my-pass", "my-pass", []string{"show", "--", "db/sakila"}},
		{"windows_name", "GoPass.exe", "GoPass.exe", []string{"show", "-o", "--", "db/sakila"}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(pass.EnvarBinary, tc.envar)
			_, argsFile := installOutput(t, tc.stub, val+"\n")

			got, err := pass.NewResolver().Resolve(t.Context(), "//db/sakila")
			require.NoError(t, err)
			require.Equal(t, val, got)
			requireArgs(t, argsFile, tc.wantArgs...)
		})
	}
}

// TestResolver_BinaryPath verifies that the envar can hold a path, and that
// the arguments are chosen by the path's last element.
func TestResolver_BinaryPath(t *testing.T) {
	binPath, argsFile := installOutput(t, "gopass", "hunter2\n")
	t.Setenv("PATH", tu.TempDir(t)+string(os.PathListSeparator)+"/bin"+string(os.PathListSeparator)+"/usr/bin")
	t.Setenv(pass.EnvarBinary, binPath)

	got, err := pass.NewResolver().Resolve(t.Context(), "//db/sakila")
	require.NoError(t, err)
	require.Equal(t, "hunter2", got)
	requireArgs(t, argsFile, "show", "-o", "--", "db/sakila")
}

// TestResolver_StorePath verifies that the store path reaches the CLI
// verbatim, as a single argument that can't be read as an option.
func TestResolver_StorePath(t *testing.T) {
	for _, storePath := range []string{
		"sakila",
		"db/sakila/dsn",
		"db/my secret",
		"db/$(touch x);`id`",
		"-c",
		"--clip",
	} {
		t.Run(storePath, func(t *testing.T) {
			t.Setenv(pass.EnvarBinary, "")
			_, argsFile := installOutput(t, "pass", "hunter2\n")

			_, err := pass.NewResolver().Resolve(t.Context(), "//"+storePath)
			require.NoError(t, err)
			requireArgs(t, argsFile, "show", "--", storePath)
		})
	}
}

// TestResolver_EmptyStorePath verifies that the CLI isn't run without a store
// path, because it would list the whole store.
func TestResolver_EmptyStorePath(t *testing.T) {
	t.Setenv(pass.EnvarBinary, "")
	_, argsFile := installOutput(t, "pass", "Password Store\n└── db\n")

	_, err := pass.NewResolver().Resolve(t.Context(), "//")
	require.ErrorContains(t, err, "no store path")
	require.NoFileExists(t, argsFile)
}

func TestResolver_FirstLine(t *testing.T) {
	testCases := []struct {
		name, stdout, want string
	}{
		{"lf", "hunter2\n", "hunter2"},
		{"crlf", "hunter2\r\nuser: alice\r\n", "hunter2"},
		{"no_newline", "hunter2", "hunter2"},
		{"more_lines", "hunter2\nuser: alice\nurl: x\n", "hunter2"},
		{"spaces_kept", "  hunter 2 \n", "  hunter 2 "},
		{"empty_first_line", "\nuser: alice\n", ""},
		{"same_as_entry_name", "db/sakila\n", "db/sakila"},
		{"same_as_entry_name_more_lines", "db/sakila\nuser: alice\n", "db/sakila"},
		{"second_line_like_tree", "hunter2\n|-- note\n", "hunter2"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(pass.EnvarBinary, "")
			installOutput(t, "pass", tc.stdout)

			got, err := pass.NewResolver().Resolve(t.Context(), "//db/sakila")
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestResolver_Folder verifies that a folder's name isn't returned as the
// secret. The outputs are what the CLIs print for a folder, with exit code 0.
func TestResolver_Folder(t *testing.T) {
	testCases := []struct {
		name, bin, storePath, stdout string
	}{
		{"pass_utf8", "pass", "db/sakila", "db/sakila\n└── \x1b[00mdsn\x1b[0m\n"},
		{"pass_ascii", "pass", "db/sakila", "db/sakila\n|-- \x1b[00mdsn\x1b[0m\n`-- \x1b[00mpw\x1b[0m\n"},
		{"pass_ascii_single", "pass", "db/sakila", "db/sakila\n`-- \x1b[00mdsn\x1b[0m\n"},
		{"pass_trailing_slash", "pass", "db/sakila/", "db/sakila\n├── \x1b[00mdsn\x1b[0m\n"},
		{"passage", "passage", "db/sakila", "db/sakila\n├── \x1b[00mdsn\x1b[0m\n└── \x1b[00mpw\x1b[0m\n"},
		{"gopass", "gopass", "db/sakila", "db/sakila/\n└── dsn\n\n"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(pass.EnvarBinary, tc.bin)
			installOutput(t, tc.bin, tc.stdout)

			got, err := pass.NewResolver().Resolve(t.Context(), "//"+tc.storePath)
			require.ErrorContains(t, err, "is a folder")
			require.NotErrorIs(t, err, secret.ErrNotFound)
			require.Empty(t, got)
		})
	}
}

// TestResolver_Failure uses the messages that the CLIs print to stderr.
func TestResolver_Failure(t *testing.T) {
	testCases := []struct {
		name, bin, stderr string
		wantNotFound      bool
	}{
		{"pass_not_found", "pass", "Error: db/x is not in the password store.", true},
		{"passage_not_found", "passage", "Error: db/x is not in the password store.", true},
		{
			"gopass_not_found", "gopass",
			`failed to retrieve secret "db/x": entry is not in the password store`, true,
		},
		{
			"pass_locked", "pass",
			"gpg: public key decryption failed: No secret key\ngpg: decryption failed: No secret key", false,
		},
		{"passage_locked", "passage", "age: error: no identity matched any of the recipients", false},
		{"gopass_locked", "gopass", `failed to retrieve secret "db/x": failed to decrypt`, false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(pass.EnvarBinary, tc.bin)
			installFailure(t, tc.bin, tc.stderr)

			_, err := pass.NewResolver().Resolve(t.Context(), "//db/x")
			require.Error(t, err)
			if tc.wantNotFound {
				require.ErrorIs(t, err, secret.ErrNotFound)
				return
			}
			require.NotErrorIs(t, err, secret.ErrNotFound)
			require.ErrorContains(t, err, tc.bin+" show db/x: "+tc.stderr)
		})
	}
}

// TestResolver_FailureOmitsStdout verifies that a CLI's stdout, which could
// hold a secret, isn't copied to the error.
func TestResolver_FailureOmitsStdout(t *testing.T) {
	t.Setenv(pass.EnvarBinary, "")
	installStub(t, "pass", "echo hunter2; exit 3")

	_, err := pass.NewResolver().Resolve(t.Context(), "//db/x")
	require.ErrorContains(t, err, "pass show db/x")
	require.ErrorContains(t, err, "exit status 3")
	require.NotContains(t, err.Error(), "hunter2")
}

func TestResolver_BinaryMissing(t *testing.T) {
	for _, bin := range []string{"pass", "gopass", filepath.Join(tu.TempDir(t), "passage")} {
		t.Run(filepath.Base(bin), func(t *testing.T) {
			t.Setenv("PATH", tu.TempDir(t))
			t.Setenv(pass.EnvarBinary, bin)

			_, err := pass.NewResolver().Resolve(t.Context(), "//db/x")
			require.ErrorContains(t, err, bin+": command not found")
			require.ErrorContains(t, err, pass.EnvarBinary)
			require.NotErrorIs(t, err, secret.ErrNotFound)
		})
	}
}

// TestResolver_ContextCancellation verifies that Resolve returns promptly when
// ctx is done, although the killed CLI leaves a child that holds its stdout
// open, as pass does when gpg is waiting for a passphrase.
func TestResolver_ContextCancellation(t *testing.T) {
	t.Setenv(pass.EnvarBinary, "")
	installStub(t, "pass", "sleep 30; echo hunter2")

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := pass.NewResolver().Resolve(ctx, "//db/x")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NotErrorIs(t, err, secret.ErrNotFound)
	require.Less(t, time.Since(start), 15*time.Second)
}

// TestResolver_Expand verifies the resolver through a secret.Registry: a value
// spliced into a URL's userinfo is percent-encoded, a whole-location value is
// used as is, and an entry used twice is read once.
func TestResolver_Expand(t *testing.T) {
	t.Setenv(pass.EnvarBinary, "")
	const pw = "p@ss:w/rd"
	_, argsFile := installOutput(t, "pass", pw+"\nuser: alice\n")

	reg := secret.NewRegistry()
	reg.Register("pass", pass.NewResolver())

	for range 2 {
		got, err := reg.Expand(t.Context(), "postgres://alice:${pass://db/sakila}@localhost/sakila")
		require.NoError(t, err)
		u, err := url.Parse(got)
		require.NoError(t, err)
		gotPw, _ := u.User.Password()
		require.Equal(t, pw, gotPw)
		require.Equal(t, "localhost", u.Host)
	}

	got, err := reg.Expand(t.Context(), "${pass://db/sakila}")
	require.NoError(t, err)
	require.Equal(t, pw, got)

	requireArgs(t, argsFile, "show", "--", "db/sakila")
}
