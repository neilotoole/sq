package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"syscall"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/execz"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// Export for testing.
var (
	GetSourceMetadata     = getSourceMetadata
	GetTableColumnNames   = getTableColumnNames
	GetTableMetadata      = getTableMetadata
	IsErrRelationNotExist = isErrRelationNotExist
	NewInsertMungeFunc    = newInsertMungeFunc
	StableReadSetting     = stableReadSetting
	WithEmptySearchPath   = withEmptySearchPath
)

func TestLogSearchPathChange_RedactsLiteralPassword(t *testing.T) {
	const password = "${env:SYNTHETIC_PG_PASSWORD}"
	src := &source.Source{
		Location: location.ParseLiteral(drivertype.None, "postgres://alice@localhost/db?password="+password),
		Schema:   "reports",
	}
	poolCfg, err := getPoolConfig(src, false)
	require.NoError(t, err)
	require.Equal(t, password, poolCfg.ConnConfig.Password)

	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	logSearchPathChange(log, src, poolCfg.ConnString(), "public", `"reports", public`)

	require.NotContains(t, logs.String(), "SYNTHETIC_PG_PASSWORD")
	require.Contains(t, logs.String(), `conn="postgres://alice@localhost/db?password=xxxxx"`)
}

// TestGetPoolConfig_ParseError checks that even debug output cannot print
// the password suffix after an unescaped @ in an invalid location (#1561).
func TestGetPoolConfig_ParseError(t *testing.T) {
	const base = "postgres://alice:synthetic@SYNTHETIC_SUFFIX@localhost"
	for _, tc := range []struct {
		name string
		loc  string
		want string
	}{
		{"invalid port", base + ":bad/db", "invalid port"},
		{"invalid pool size", base + "/db?pool_max_conns=bad", "pool_max_conns"},
		{"invalid timeout", base + "/db?connect_timeout=bad", "connect_timeout"},
		{"invalid URL", base + "/db%xx", "invalid PostgreSQL connection string"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := &source.Source{Handle: "@test", Location: location.ParseLiteral(drivertype.None, tc.loc)}
			_, err := getPoolConfig(src, false)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "SYNTHETIC_SUFFIX")
			require.ErrorContains(t, err, tc.want)
			require.NotContains(t, fmt.Sprintf("%+v", err), "SYNTHETIC_SUFFIX")
			require.Nil(t, errors.Unwrap(err))

			var logs bytes.Buffer
			log := slog.New(slog.NewJSONHandler(&logs, nil))
			log.Error("open", "err", err)
			require.Contains(t, logs.String(), tc.want)
			require.NotContains(t, logs.String(), "SYNTHETIC_SUFFIX")
		})
	}
}

// TestGetPoolConfig_HostWithAt checks that a location is rejected if every host
// has an '@'. pgx ends the password at the first unescaped '@', so the rest of
// the password becomes part of the host, which the connection error would show.
func TestGetPoolConfig_HostWithAt(t *testing.T) {
	const wantErr = "invalid PostgreSQL connection string: host has an '@' in it"

	for _, tc := range []struct {
		loc     string
		wantErr string
	}{
		{"postgres://alice:synthetic@SYNTHETIC_SUFFIX@localhost/db", wantErr},
		{"postgres://alice:synthetic@SYNTHETIC_SUFFIX@localhost:5432/db", wantErr},
		{"postgres://alice:synthetic@SYNTHETIC_SUFFIX%40localhost/db", wantErr},
		{"postgres://alice:synthetic@a@SYNTHETIC_SUFFIX,b@c/db", wantErr},
		{"postgres://alice:synthetic@localhost/db?host=a@SYNTHETIC_SUFFIX", wantErr},
		{"host=a@SYNTHETIC_SUFFIX user=alice password=synthetic", wantErr},

		// These can connect.
		{"postgres://alice:synthetic%40SYNTHETIC_SUFFIX@localhost/db", ""},
		{"postgres://alice:synthetic@SYNTHETIC_SUFFIX@localhost,localhost/db", ""},
		{"postgres://alice:synthetic@SYNTHETIC_SUFFIX@old/db?host=localhost", ""},
		{"postgres://alice:synthetic@/db?host=/var/run/a@b", ""},
	} {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			src := &source.Source{Handle: "@test", Location: location.ParseLiteral(drivertype.None, tc.loc)}
			_, err := getPoolConfig(src, false)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tc.wantErr)
			require.NotContains(t, fmt.Sprintf("%+v", err), "SYNTHETIC_SUFFIX")
		})
	}
}

// TestPing_ErrorOmitsPassword checks that a connection error doesn't quote a
// host, port or database that could be part of a password. Nothing listens on
// port 1, and names in the "invalid" domain never resolve.
func TestPing_ErrorOmitsPassword(t *testing.T) {
	for _, tc := range []struct {
		name string
		loc  string
		want string
	}{
		{
			"every host has an @", "postgres://alice:synthetic@SYNTHETIC_SUFFIX@127.0.0.1:1/db",
			"invalid PostgreSQL connection string: host has an '@' in it",
		},
		{
			"one host has an @", "postgres://alice:synthetic@SYNTHETIC_SUFFIX@127.0.0.1:1,127.0.0.1:1/db",
			"ping @test: failed to connect to PostgreSQL",
		},
		{
			"slash in password", "postgres://alice.invalid:1/SYNTHETIC_SUFFIX@db.example/sakila",
			"ping @test: failed to connect to PostgreSQL",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			drvr := &driveri{log: lgt.New(t)}
			src := &source.Source{
				Handle: "@test", Location: location.ParseLiteral(drivertype.Pg, tc.loc),
			}

			err := drvr.Ping(t.Context(), src, driver.ModeReadOnly)
			require.ErrorContains(t, err, tc.want)
			_, openErr := drvr.Open(t.Context(), src, driver.ModeReadOnly)
			require.Error(t, openErr)

			for _, err := range []error{err, openErr} {
				require.NotContains(t, fmt.Sprintf("%+v", err), "SYNTHETIC_SUFFIX")
				for e := err; e != nil; e = errors.Unwrap(e) {
					require.NotContains(t, e.Error(), "SYNTHETIC_SUFFIX")
				}
			}
		})
	}
}

// TestPing_HidesSuspiciousValue checks that a connection error doesn't quote a
// value that has more in it than its name says, such as a login. In a keyword string,
// pgx reads all of "host;user=alice;password=hunter2" as the host.
func TestPing_HidesSuspiciousValue(t *testing.T) {
	for _, loc := range []string{
		"host=127.0.0.1;user=alice;password=hunter2",
		"host=127.0.0.1 port=1 user=alice;password=hunter2 sslmode=disable",
		"host=127.0.0.1 port=1 dbname=postgres://alice:hunter2@h/d",
		"host=127.0.0.1 port=1 user=alice:hunter2",
		"postgres://alice:x@127.0.0.1:1/d?dbname=postgres://bob:hunter2@h/d",
		"postgres://alice:x@127.0.0.1:1/d?user=bob%3Ahunter2%40h",
		"postgres://127.0.0.1:1/d?user=bob%3Ahunter2%40h",
		"postgres://127.0.0.1:1/d?user=bob:hunter2",
		"postgres://127.0.0.1:1/d?user=bob;password%3Dhunter2",
		"postgres://alice%3Ahunter2@127.0.0.1:1/d",
		"postgres://alice%3Ahunter2:@127.0.0.1:1/d",
		"postgres://127.0.0.1/hunter2@db?port=1",
	} {
		t.Run(tu.Name(loc), func(t *testing.T) {
			drvr := &driveri{log: lgt.New(t)}
			src := &source.Source{Handle: "@test", Location: location.ParseLiteral(drivertype.Pg, loc)}
			err := drvr.Ping(t.Context(), src, driver.ModeReadOnly)
			require.ErrorContains(t, err, "ping @test: failed to connect to PostgreSQL")
			require.NotContains(t, fmt.Sprintf("%+v", err), "hunter2")
			for ; err != nil; err = errors.Unwrap(err) {
				require.NotContains(t, err.Error(), "hunter2")
			}
		})
	}
}

// TestPing_ErrorNamesHost checks that the error still has its detail if the
// location isn't ambiguous.
func TestPing_ErrorNamesHost(t *testing.T) {
	for _, loc := range []string{
		"postgres://alice:synthetic@127.0.0.1:1/db",
		"postgres://IAM%3Aalice:synthetic@127.0.0.1:1/db",
		"host=127.0.0.1 port=1 dbname=db options='-c search_path=synthetic'",
		"host=127.0.0.1 port=1 dbname=db sslpassword=synthetic=",
	} {
		t.Run(tu.Name(loc), func(t *testing.T) {
			drvr := &driveri{log: lgt.New(t)}
			src := &source.Source{Handle: "@test", Location: location.Parse(drivertype.Pg, loc)}
			err := drvr.Ping(t.Context(), src, driver.ModeReadOnly)
			require.ErrorContains(t, err, "127.0.0.1:1")
			require.ErrorContains(t, err, "database=db")
			require.NotContains(t, err.Error(), "synthetic")
		})
	}
}

func TestRedactConnectError(t *testing.T) {
	const quoted = "SYNTHETIC_SUFFIX"
	require.NoError(t, redactConnectError(nil))

	// The code is kept, because sq retries if there are too many connections.
	err := redactConnectError(errz.Err(&pgconn.PgError{
		Severity: "FATAL", Code: errCodeTooManyConnections, Message: quoted, Detail: quoted, Where: quoted,
	}))
	require.True(t, isErrTooManyConnections(err))
	require.EqualError(t, err, "FATAL: failed to connect (SQLSTATE 53300)")
	require.NotContains(t, fmt.Sprintf("%+v %#v", err, err), quoted)

	for _, ctxErr := range []error{context.Canceled, context.DeadlineExceeded} {
		err = redactConnectError(fmt.Errorf("%s: %w", quoted, ctxErr))
		require.ErrorIs(t, err, ctxErr)
		require.EqualError(t, err, "failed to connect to PostgreSQL: "+ctxErr.Error())
	}

	err = redactConnectError(errors.Join(
		&net.DNSError{Err: "no such host", Name: quoted, IsNotFound: true},
		&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)},
	))
	require.EqualError(t, err, "failed to connect to PostgreSQL: no such host, connection refused")

	err = redactConnectError(fmt.Errorf("%s: %w", quoted,
		&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ENETUNREACH)}))
	require.EqualError(t, err, "failed to connect to PostgreSQL: "+syscall.ENETUNREACH.Error())

	require.EqualError(t, redactConnectError(errors.New(quoted)), "failed to connect to PostgreSQL")
}

// TestPing_RegistersLibraryPassword checks that a password that isn't in the
// location, but that pgx reads from elsewhere, is masked too.
func TestPing_RegistersLibraryPassword(t *testing.T) {
	tu.IsolatePostgres(t)
	t.Setenv("PGPASSWORD", "envSecret9")
	s := &secret.Scrubber{}
	drvr, err := (&Provider{Log: lgt.New(t), Scrubber: s}).DriverFor(drivertype.Pg)
	require.NoError(t, err)
	src := &source.Source{
		Handle:   "@pg",
		Location: location.ParseLiteral(drivertype.Pg, "postgres://alice@127.0.0.1:1/sakila"),
	}
	require.Error(t, drvr.Ping(t.Context(), src, driver.ModeReadOnly))
	require.Equal(t, "alice xxxxx", s.Scrub("alice envSecret9"))
}

func TestToolCmds_RegisterPassword(t *testing.T) {
	tu.IsolatePostgres(t)
	t.Setenv("PGPASSWORD", "envSecret9")
	src := &source.Source{
		Handle:   "@pg",
		Location: location.ParseLiteral(drivertype.Pg, "postgres://alice@127.0.0.1:1/d"),
	}

	for name, newCmd := range map[string]func(s *secret.Scrubber) (*execz.Cmd, error){
		"dump_catalog": func(s *secret.Scrubber) (*execz.Cmd, error) {
			return DumpCatalogCmd(src, &ToolParams{Scrubber: s})
		},
		"restore_catalog": func(s *secret.Scrubber) (*execz.Cmd, error) {
			return RestoreCatalogCmd(src, &ToolParams{Scrubber: s})
		},
		"dump_cluster": func(s *secret.Scrubber) (*execz.Cmd, error) {
			return DumpClusterCmd(src, &ToolParams{Scrubber: s})
		},
		"restore_cluster": func(s *secret.Scrubber) (*execz.Cmd, error) {
			return RestoreClusterCmd(src, &ToolParams{Scrubber: s})
		},
		"exec": func(s *secret.Scrubber) (*execz.Cmd, error) {
			return ExecCmd(src, &ExecToolParams{Scrubber: s})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := &secret.Scrubber{}
			_, err := newCmd(s)
			require.NoError(t, err)
			require.Equal(t, "alice xxxxx", s.Scrub("alice envSecret9"))
		})
	}
}

// TestRegisterPassword checks that a password isn't masked if it's the same as a
// name that errors have to be able to show.
func TestRegisterPassword(t *testing.T) {
	tu.IsolatePostgres(t)
	for _, tc := range []struct {
		password string
		want     string
	}{
		{"hunter2", "xxxxx"},
		{"alice", "alice"},
		{"sakila", "sakila"},
		{"db1.example", "db1.example"},
		{"db2.example", "db2.example"},
		{"postgres", "postgres"},
	} {
		t.Run(tc.password, func(t *testing.T) {
			cfg, err := pgconn.ParseConfig("postgres://alice@db1.example,db2.example/sakila?sslmode=disable")
			require.NoError(t, err)
			cfg.Password = tc.password

			s := &secret.Scrubber{}
			registerPassword(s, cfg)
			require.Equal(t, tc.want, s.Scrub(tc.password))
			registerPassword(nil, cfg)
		})
	}
}

func TestWithSchema_KeepsScrubber(t *testing.T) {
	d := &driveri{log: lgt.New(t), scrubber: &secret.Scrubber{}}
	require.Same(t, d.scrubber, d.withSchema("reports").scrubber)
}

func TestGetPoolConfig_InvalidSSLModeEnvar(t *testing.T) {
	t.Setenv("PGSSLMODE", "SYNTHETIC_SSL_MODE")
	_, err := getPoolConfig(&source.Source{
		Location: location.Parse(drivertype.None, "postgres://alice@localhost/db"),
	}, false)
	require.ErrorContains(t, err, "sslmode")
	require.NotContains(t, fmt.Sprintf("%+v", err), "SYNTHETIC_SSL_MODE")
	require.Nil(t, errors.Unwrap(err))
}

func TestPlaceholders(t *testing.T) {
	testCases := []struct {
		numCols int
		numRows int
		want    string
	}{
		{numCols: 0, numRows: 0, want: ""},
		{numCols: 1, numRows: 1, want: "($1)"},
		{numCols: 2, numRows: 1, want: "($1, $2)"},
		{numCols: 1, numRows: 2, want: "($1), ($2)"},
		{numCols: 2, numRows: 2, want: "($1, $2), ($3, $4)"},
	}

	for _, tc := range testCases {
		got := placeholders(tc.numCols, tc.numRows)
		require.Equal(t, tc.want, got)
	}
}

func TestReplacePlaceholders(t *testing.T) {
	testCases := map[string]string{
		"":                "",
		"hello":           "hello",
		"?":               "$1",
		"??":              "$1$2",
		" ? ":             " $1 ",
		"(?, ?)":          "($1, $2)",
		"(?, ?, ?)":       "($1, $2, $3)",
		" (?  , ? , ?)  ": " ($1  , $2 , $3)  ",
	}

	for input, want := range testCases {
		got := replacePlaceholders(input, 1)
		require.Equal(t, want, got)
	}

	require.Equal(t, "$3, $4", replacePlaceholders("?, ?", 3))
}

func Test_idSanitize(t *testing.T) {
	testCases := map[string]string{
		`tbl_name`: `"tbl_name"`,
	}

	for input, want := range testCases {
		got := idSanitize(input)
		require.Equal(t, want, got)
	}
}

func TestIsErrTooManyConnections(t *testing.T) {
	var err error

	err = &pgconn.PgError{Code: "53300"}
	require.True(t, isErrTooManyConnections(err))

	// Test with a wrapped error
	err = errw(err)
	require.True(t, isErrTooManyConnections(err))
}

// TestIsErrScanRetryable pins the retry predicate used by the bulk metadata
// loaders (loadWithRetry / doRetryVanished): too-many-connections, a relation
// that no longer exists, and the XX000 internal error raised when a relation
// is dropped between OID resolution and access are retryable; anything else
// is not. See issue #1025.
func TestIsErrScanRetryable(t *testing.T) {
	testCases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "relation_not_exist", err: &pgconn.PgError{Code: errCodeRelationNotExist}, want: true},
		{name: "too_many_connections", err: &pgconn.PgError{Code: errCodeTooManyConnections}, want: true},
		{name: "internal_error", err: &pgconn.PgError{Code: errCodeInternalError}, want: true},
		// The predicate sees errors that have already been wrapped via errw, so
		// each retryable code is also covered in wrapped form.
		{name: "wrapped_relation_not_exist", err: errw(&pgconn.PgError{Code: errCodeRelationNotExist}), want: true},
		{name: "wrapped_too_many_connections", err: errw(&pgconn.PgError{Code: errCodeTooManyConnections}), want: true},
		{name: "wrapped_internal_error", err: errw(&pgconn.PgError{Code: errCodeInternalError}), want: true},
		{name: "syntax_error", err: &pgconn.PgError{Code: "42601"}, want: false},
		{name: "non_pg_error", err: errors.New("boom"), want: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, isErrScanRetryable(tc.err))
		})
	}
}

// TestIsErrTableNotFound pins the predicate that getSourceMetadata uses to
// tolerate a table dropped mid-scan: it must match a 42P01 wrapped by errw AND
// the typed not-found error returned by the readTableMetadata /
// getMatviewMetadata existence gates, and nothing else. See issue #945.
func TestIsErrTableNotFound(t *testing.T) {
	t.Parallel()

	require.True(t, isErrTableNotFound(errw(&pgconn.PgError{Code: errCodeRelationNotExist})))
	require.True(t, isErrTableNotFound(driver.NewNotExistError(errz.Errorf("table {%s} not found", "tbl"), "tbl")))

	require.False(t, isErrTableNotFound(nil))
	// A raw 42P01 that has NOT passed through errw is not matched: every db
	// interaction in this package wraps via errw, so an unwrapped pg error
	// reaching the scan would be a bug worth surfacing.
	require.False(t, isErrTableNotFound(&pgconn.PgError{Code: errCodeRelationNotExist}))
	require.False(t, isErrTableNotFound(errw(&pgconn.PgError{Code: errCodeTooManyConnections})))
	require.False(t, isErrTableNotFound(errors.New("boom")))
}

// TestLoadWithRetry_VanishedRelation pins the retry behavior of the bulk
// metadata loaders: a transient vanished-relation error (a relation dropped
// mid-scan by concurrent DDL) is retried and resolves on the next attempt,
// while a non-retryable error surfaces immediately without a retry.
func TestLoadWithRetry_VanishedRelation(t *testing.T) {
	t.Parallel()

	t.Run("transient_vanished_relation", func(t *testing.T) {
		t.Parallel()
		var calls int
		got, err := loadWithRetry(context.Background(), func() (int, error) {
			calls++
			if calls == 1 {
				return 0, errw(&pgconn.PgError{
					Code:    errCodeInternalError,
					Message: "could not open relation with OID 12345",
				})
			}
			return 7, nil
		})
		require.NoError(t, err)
		require.Equal(t, 7, got)
		require.Equal(t, 2, calls, "should succeed on the first retry")
	})

	t.Run("non_retryable_error", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("boom")
		var calls int
		_, err := loadWithRetry(context.Background(), func() (int, error) {
			calls++
			return 0, wantErr
		})
		require.ErrorIs(t, err, wantErr)
		require.Equal(t, 1, calls, "a non-retryable error must not be retried")
	})
}

func TestParseSemver(t *testing.T) {
	testCases := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "16.1", want: "v16.1.0"},                             // PG 10+ is two-part; Canonical pads
		{raw: "16.1 (Ubuntu 16.1-1.pgdg22.04+1)", want: "v16.1.0"}, // distro parenthetical after token
		{raw: "9.6.24", want: "v9.6.24"},                           // pre-10 three-part
		{raw: "not-a-version", wantErr: true},
		{raw: "", wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := parseSemver(tc.raw)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
