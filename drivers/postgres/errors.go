package postgres

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// errw wraps any error from the db. It should be called at
// every interaction with the db. If err is nil, nil is returned.
// Certain errors will be wrapped in specific error types,
// e.g, errz.NotExistError.
func errw(err error) error {
	switch {
	case err == nil:
		return nil
	case hasErrCode(err, errCodeRelationNotExist):
		return driver.NewNotExistError(err, "")
	default:
		return errz.Err(err)
	}
}

// configParseError returns a fixed diagnostic without retaining the parser
// error. Even pgx's redacted message can show part of a password after an
// unescaped @, and a wrapped cause can include an option value (#1561).
func configParseError(err error) error {
	const fallback = "invalid PostgreSQL connection string"
	parseErr, ok := errors.AsType[*pgconn.ParseConfigError](err)
	if !ok {
		return errz.New(fallback)
	}

	// pgx keeps its reason private. Format a copy without the connection
	// string and match only known reasons. Never echo the parser's text.
	e := *parseErr
	e.ConnString = ""
	detail := strings.TrimPrefix(e.Error(), "cannot parse ``: ")
	reason, _, _ := strings.Cut(detail, " (")
	switch reason {
	case "invalid port":
		return errz.New("invalid PostgreSQL connection string: invalid port")
	case "failed to configure TLS":
		if detail == "failed to configure TLS (sslmode is invalid)" {
			return errz.New("invalid PostgreSQL sslmode")
		}
		return errz.New("failed to configure PostgreSQL TLS")
	case "failed to read service":
		return errz.New("failed to read PostgreSQL service configuration")
	case "pool_max_conns too small":
		return errz.New("PostgreSQL pool_max_conns is too small")
	}

	for _, key := range []string{
		"connect_timeout", "sslcertmode", "require_auth", "default_query_exec_mode",
		"statement_cache_capacity", "description_cache_capacity", "pool_max_conns",
		"pool_min_conns", "pool_min_idle_conns", "pool_max_conn_lifetime",
		"pool_max_conn_idle_time", "pool_health_check_period", "pool_max_conn_lifetime_jitter",
		"pool_ping_timeout",
	} {
		if reason == "cannot parse "+key || reason == "invalid "+key {
			return errz.Errorf("invalid PostgreSQL setting: %s", key)
		}
	}
	return errz.New(fallback)
}

const (
	errCodeRelationNotExist   = "42P01"
	errCodeTooManyConnections = "53300"
	// errCodeInternalError (XX000) is raised, among other cases, as "could not
	// open relation with OID ..." when a relation is dropped between OID
	// resolution and access, i.e. by concurrent DDL.
	errCodeInternalError = "XX000"
)

// isErrTooManyConnections returns true if err is a postgres error
// with code 53300 (too_many_connections).
//
// See: https://www.postgresql.org/docs/14/errcodes-appendix.html
func isErrTooManyConnections(err error) bool {
	return hasErrCode(err, errCodeTooManyConnections)
}

// isErrRelationNotExist  returns true if err is a postgres error
// with code 42P01 (undefined_table).
//
// See: https://www.postgresql.org/docs/14/errcodes-appendix.html
func isErrRelationNotExist(err error) bool {
	return hasErrCode(err, errCodeRelationNotExist)
}

// isErrTableNotFound reports whether err indicates a relation that does not
// exist, however it surfaced: a 42P01 (which errw wraps in
// driver.NotExistError), or the typed not-found error returned by the
// getTableMetadata / getMatviewMetadata existence gates (#945). The
// source-wide scan in getSourceMetadata uses this to tolerate a table dropped
// mid-scan by concurrent DDL.
func isErrTableNotFound(err error) bool {
	return errz.Has[*driver.NotExistError](err)
}

// isErrScanRetryable reports whether a bulk metadata-loader error is worth
// retrying during a source-wide scan of a live database: too-many-connections,
// or a relation that vanished mid-query. The latter surfaces either as 42P01,
// or as an XX000 internal error (e.g. "could not open relation with OID") when a
// relation is dropped between resolution and access. Matching XX000 by code
// (not message text) keeps this locale-independent, and retrying is safe: a
// persistent error still surfaces once the retry budget is exhausted.
func isErrScanRetryable(err error) bool {
	return isErrTooManyConnections(err) ||
		isErrRelationNotExist(err) ||
		hasErrCode(err, errCodeInternalError)
}

// hasErrCode returns true if err (or its cause error)
// is of type *pgconn.PgError and err.Number equals code.
// See: isErrTooManyConnections.
func hasErrCode(err error, code string) bool {
	if err == nil {
		return false
	}

	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		return pgErr.Code == code
	}

	return false
}
