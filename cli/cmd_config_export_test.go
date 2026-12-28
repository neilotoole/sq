package cli_test

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	gokeyring "github.com/zalando/go-keyring"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/tu"
)

// TestCmdConfigExport_Portable verifies that without --expand, the
// output is valid YAML and any ${scheme:path} placeholder is written
// verbatim (no resolution attempt).
func TestCmdConfigExport_Portable(t *testing.T) {
	gokeyring.MockInit()

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@sakila",
		Location: location.Parse(drivertype.SQLite, "sqlite3://${keyring:abc123}"),
	}))

	err := tr.Exec("config", "export")
	require.NoError(t, err)

	got := tr.OutString()
	require.Contains(t, got, "config.version:")
	require.Contains(t, got, "@sakila")
	require.Contains(t, got, "${keyring:abc123}",
		"placeholder must be preserved without --expand")
	require.False(t, strings.Contains(got, "Warning:"),
		"no stderr warning without --expand")
	require.Equal(t, "", tr.ErrOut.String())
}

// TestCmdConfigExport_Expand_Keyring verifies that --expand substitutes
// keyring values into Location strings.
func TestCmdConfigExport_Expand_Keyring(t *testing.T) {
	gokeyring.MockInit()
	require.NoError(t, gokeyring.Set("sq", "abc123",
		"postgres://user:hunter2@db.local:5432/sakila"))

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@sakila",
		Location: location.Parse(drivertype.Pg, "${keyring:abc123}"),
	}))

	err := tr.Exec("config", "export", "--expand")
	require.NoError(t, err)

	got := tr.OutString()
	require.Contains(t, got, "postgres://user:hunter2@db.local:5432/sakila",
		"keyring placeholder must be expanded with --expand")
	require.NotContains(t, got, "${keyring:",
		"no raw placeholders after --expand")

	// The plaintext-warning audit entry is emitted to the logger, not to
	// stderr — we don't assert log output here to avoid coupling the test
	// to log routing details. Verified by reading the implementation.
	require.Equal(t, "", tr.ErrOut.String(),
		"no stderr output even when --expand is set")
}

// TestCmdConfigExport_Expand_Env verifies env: placeholders are resolved.
func TestCmdConfigExport_Expand_Env(t *testing.T) {
	gokeyring.MockInit()
	t.Setenv("SQ_TEST_DB_PASS", "envhunter")

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@sakila",
		Location: location.Parse(drivertype.Pg, "postgres://u:${env:SQ_TEST_DB_PASS}@h/db"),
	}))

	require.NoError(t, tr.Exec("config", "export", "--expand"))

	got := tr.OutString()
	require.Contains(t, got, "postgres://u:envhunter@h/db")
}

// TestCmdConfigExport_Expand_EscapesDollar verifies that --expand
// re-escapes the resolved literal before writing it: the exported
// file is itself a config, so its locations are placeholder templates,
// and a resolved value containing '$' must be written as '$$' or the
// new machine's connect path would corrupt it (a second unescape of
// '$$', or re-resolution of '${...}'-shaped text inside a secret
// value).
func TestCmdConfigExport_Expand_EscapesDollar(t *testing.T) {
	gokeyring.MockInit()
	t.Setenv("SQ_TEST_DB_PASS", "pa$$wd")

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@sakila",
		Location: location.Parse(drivertype.Pg, "postgres://u:${env:SQ_TEST_DB_PASS}@h/db"),
	}))

	require.NoError(t, tr.Exec("config", "export", "--expand"))

	// The literal password is 'pa$$wd'; the exported template form must
	// double every '$', so that expanding the export yields the literal.
	got := tr.OutString()
	require.Contains(t, got, "postgres://u:pa$$$$wd@h/db",
		"exported location must be the escaped template form of the resolved literal")
	require.NotContains(t, got, "postgres://u:pa$$wd@h/db",
		"raw literal must not appear: it would be unescaped at connect on the importing machine")
}

// TestCmdConfigExport_Expand_ZeroRefs_DollarRoundTrip verifies that
// --expand and the connect path agree for a location with no
// placeholders (gh #787): a stored template "pa$$wd" connects as the
// literal "pa$wd", and --expand must export the same template form
// "pa$$wd" (Expand unescapes to the literal, then export re-escapes),
// so the restored backup connects with an identical password.
// Historically the export wrote the half-unescaped "pa$wd", silently
// corrupting the password on restore.
func TestCmdConfigExport_Expand_ZeroRefs_DollarRoundTrip(t *testing.T) {
	gokeyring.MockInit()

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@sakila",
		Location: location.Parse(drivertype.Pg, "postgres://u:pa$$wd@h/db"),
	}))

	require.NoError(t, tr.Exec("config", "export", "--expand"))

	got := tr.OutString()
	require.Contains(t, got, "postgres://u:pa$$wd@h/db",
		"exported template must be byte-identical to the stored template")
	require.NotContains(t, got, "postgres://u:pa$wd@h/db",
		"the unescaped literal must not leak into the export")
}

// TestCmdConfigExport_Expand_MissingKeyring errors clearly when a
// placeholder cannot be resolved.
func TestCmdConfigExport_Expand_MissingKeyring(t *testing.T) {
	gokeyring.MockInit() // empty keyring

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@orphan",
		Location: location.Parse(drivertype.SQLite, "sqlite3://${keyring:missing}"),
	}))

	err := tr.Exec("config", "export", "--expand")
	require.Error(t, err)
	require.Contains(t, err.Error(), "@orphan",
		"error must name the source whose placeholder failed")
	require.Contains(t, err.Error(), "missing",
		"error must reference the failing placeholder path")
}

// TestCmdConfigExport_Output_Portable verifies -o writes a regular file
// with mode 0600, with no --expand (placeholders preserved).
func TestCmdConfigExport_Output_Portable(t *testing.T) {
	gokeyring.MockInit()

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@sakila",
		Location: location.Parse(drivertype.SQLite, "sqlite3://${keyring:abc123}"),
	}))

	out := filepath.Join(tu.TempDir(t), "out.yml")
	require.NoError(t, tr.Exec("config", "export", "-o", out))

	data, err := os.ReadFile(out)
	require.NoError(t, err)
	require.Contains(t, string(data), "${keyring:abc123}")
	require.Contains(t, string(data), "@sakila")

	if runtime.GOOS != "windows" {
		info, err := os.Stat(out)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm(),
			"-o must create file with mode 0600 even without --expand")
	}
}

// TestCmdConfigExport_Output_Expand verifies --expand -o substitutes
// secrets and still produces a 0600 file.
func TestCmdConfigExport_Output_Expand(t *testing.T) {
	gokeyring.MockInit()
	require.NoError(t, gokeyring.Set("sq", "abc123",
		"postgres://user:hunter2@db.local:5432/sakila"))

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@sakila",
		Location: location.Parse(drivertype.Pg, "${keyring:abc123}"),
	}))

	out := filepath.Join(tu.TempDir(t), "out.yml")
	require.NoError(t, tr.Exec("config", "export", "--expand", "-o", out))

	data, err := os.ReadFile(out)
	require.NoError(t, err)
	require.Contains(t, string(data), "user:hunter2@db.local")

	if runtime.GOOS != "windows" {
		info, err := os.Stat(out)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
}

// TestCmdConfigExport_Expand_File verifies that ${file:PATH}
// placeholders are read from disk and spliced into Location.
func TestCmdConfigExport_Expand_File(t *testing.T) {
	gokeyring.MockInit()

	secretPath := filepath.Join(tu.TempDir(t), "dsn.txt")
	require.NoError(t, os.WriteFile(secretPath,
		[]byte("postgres://u:filehunter@h/db"), 0o600))

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@sakila",
		Location: location.Parse(drivertype.Pg, "${file:"+secretPath+"}"),
	}))

	require.NoError(t, tr.Exec("config", "export", "--expand"))

	got := tr.OutString()
	require.Contains(t, got, "postgres://u:filehunter@h/db",
		"file placeholder must be expanded with --expand")
	require.NotContains(t, got, "${file:",
		"no raw file placeholders after --expand")
}

// TestCmdConfigExport_Expand_MultiSource verifies that --expand
// handles a collection with multiple sources whose Locations use
// different placeholder schemes (or none), and that inline-credentialed
// sources pass through unchanged.
func TestCmdConfigExport_Expand_MultiSource(t *testing.T) {
	gokeyring.MockInit()
	require.NoError(t, gokeyring.Set("sq", "pg_dsn",
		"postgres://k_user:k_pass@k.host/db"))
	t.Setenv("SQ_TEST_MYSQL_PASS", "envmysql")

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	// 1) Keyring-backed.
	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@pg",
		Location: location.Parse(drivertype.Pg, "${keyring:pg_dsn}"),
	}))
	// 2) Env-backed (placeholder inside DSN, not whole DSN).
	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@mysql",
		Location: location.Parse(drivertype.MySQL, "mysql://m_user:${env:SQ_TEST_MYSQL_PASS}@m.host/db"),
	}))
	// 3) Inline plaintext credentials — no placeholders.
	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@sqlite",
		Location: location.Parse(drivertype.SQLite, "sqlite3:///tmp/inline.db"),
	}))

	require.NoError(t, tr.Exec("config", "export", "--expand"))

	got := tr.OutString()

	require.Contains(t, got, "postgres://k_user:k_pass@k.host/db",
		"keyring source must be resolved")
	require.Contains(t, got, "mysql://m_user:envmysql@m.host/db",
		"env placeholder inside DSN must be resolved")
	require.Contains(t, got, "sqlite3:///tmp/inline.db",
		"inline-credentialed source must pass through verbatim")

	require.NotContains(t, got, "${keyring:")
	require.NotContains(t, got, "${env:")
}

// TestCmdConfigExport_Output_CreatesParentDir verifies that -o creates
// missing parent directories, matching the convenience the framework's
// -o auto-redirect provides for other sq commands.
func TestCmdConfigExport_Output_CreatesParentDir(t *testing.T) {
	gokeyring.MockInit()

	th := testh.New(t)
	tr := testrun.New(th.Context, t, nil)

	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@sakila",
		Location: location.Parse(drivertype.SQLite, "sqlite3:///tmp/inline.db"),
	}))

	// Path with a parent dir that does NOT yet exist.
	tmp := tu.TempDir(t)
	out := filepath.Join(tmp, "nested", "deeper", "backup.yml")
	require.NoError(t, tr.Exec("config", "export", "-o", out),
		"-o must create missing parent dirs")

	data, err := os.ReadFile(out)
	require.NoError(t, err)
	require.Contains(t, string(data), "@sakila")

	if runtime.GOOS != "windows" {
		// Freshly-created dirs should be 0o700 (not world-readable),
		// since the file may contain credentials.
		for _, dir := range []string{
			filepath.Join(tmp, "nested"),
			filepath.Join(tmp, "nested", "deeper"),
		} {
			info, err := os.Stat(dir)
			require.NoError(t, err)
			require.Equal(t, os.FileMode(0o700), info.Mode().Perm(),
				"new parent dir %s must be 0700", dir)
		}
	}
}

// TestCmdConfigExport_Output_ExistingFile verifies that -o makes an existing file
// private, because the export can have passwords in it.
func TestCmdConfigExport_Output_ExistingFile(t *testing.T) {
	tr := testrun.New(testh.New(t).Context, t, nil)
	out := filepath.Join(tu.TempDir(t), "out.yml")
	require.NoError(t, os.WriteFile(out, []byte("old"), 0o600))
	require.NoError(t, os.Chmod(out, 0o644))

	require.NoError(t, tr.Exec("config", "export", "-o", out))

	data, err := os.ReadFile(out)
	require.NoError(t, err)
	require.Contains(t, string(data), "config.version")
	if runtime.GOOS != "windows" {
		require.Equal(t, os.FileMode(0o600), tu.MustStat(t, out).Mode().Perm())
	}
}

// TestCmdConfigExport_Output_NotRegularFile verifies that -o writes to a pipe or device, and
// doesn't replace it with a file.
func TestCmdConfigExport_Output_NotRegularFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mkfifo isn't available on Windows")
	}
	require.NoError(t, testrun.New(testh.New(t).Context, t, nil).Exec("config", "export", "-o", os.DevNull))

	pipe := filepath.Join(tu.TempDir(t), "pipe")
	require.NoError(t, exec.Command("mkfifo", pipe).Run())
	// Opened for reading and writing, a pipe doesn't wait for the other end.
	f, err := os.OpenFile(pipe, os.O_RDWR, 0)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, f.Close()) })

	require.NoError(t, testrun.New(testh.New(t).Context, t, nil).Exec("config", "export", "-o", pipe))
	require.Equal(t, os.ModeNamedPipe, tu.MustStat(t, pipe).Mode().Type())
	line, err := bufio.NewReader(f).ReadString('\n')
	require.NoError(t, err)
	require.NotEmpty(t, line)

	// Like "-o /dev/stdout >> file", which must not lose what's in the file.
	fp := filepath.Join(tu.TempDir(t), "out.yml")
	out, err := os.OpenFile(fp, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, out.Close()) })
	_, err = out.WriteString("# before\n")
	require.NoError(t, err)
	require.NoError(t, testrun.New(testh.New(t).Context, t, nil).
		Exec("config", "export", "-o", fmt.Sprintf("/dev/fd/%d", out.Fd())))
	got, err := os.ReadFile(fp)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(string(got), "# before\n"), string(got))
	require.Contains(t, string(got), "config.version")
}
