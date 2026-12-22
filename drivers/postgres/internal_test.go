package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// Export for testing.
var (
	GetSourceMetadata     = getSourceMetadata
	GetTableColumnNames   = getTableColumnNames
	IsErrRelationNotExist = isErrRelationNotExist
	StableReadSetting     = stableReadSetting
	WithEmptySearchPath   = withEmptySearchPath
)

func TestLogSearchPathChange_RedactsLiteralPassword(t *testing.T) {
	const password = "${env:SYNTHETIC_PG_PASSWORD}"
	src := &source.Source{
		Location:        "postgres://alice@localhost/db?password=" + password,
		Schema:          "reports",
		SecretsResolved: true,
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
			src := &source.Source{Handle: "@test", Location: tc.loc, SecretsResolved: true}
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

func TestGetPoolConfig_InvalidSSLModeEnvar(t *testing.T) {
	t.Setenv("PGSSLMODE", "SYNTHETIC_SSL_MODE")
	_, err := getPoolConfig(&source.Source{Location: "postgres://alice@localhost/db"}, false)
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
		got := replacePlaceholders(input)
		require.Equal(t, want, got)
	}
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
// the typed not-found error returned by the getTableMetadata /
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
