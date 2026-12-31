package postgres

import (
	"context"
	sqldriver "database/sql/driver"
	"errors"
	"net"
	"strings"
	"syscall"

	pgx "github.com/jackc/pgx/v5"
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

// checkHosts returns an error if every host in cfg has an '@'. Such a host can't
// be resolved, and it means that the password has an unescaped '@': pgx ends
// the password at the first one, so the rest of it becomes part of the host.
// Connecting would fail with an error that quotes the host. The path of a Unix
// domain socket can have an '@'.
//
// If only some hosts have one, pgx can still connect to another, so that isn't
// an error. See redactingConnector.
func checkHosts(cfg *pgx.ConnConfig) error {
	if n, total := countHostsWithAt(cfg); n < total {
		return nil
	}
	return errz.New("invalid PostgreSQL connection string: host has an '@' in it")
}

// countHostsWithAt returns the number of hosts in cfg that have an '@', other
// than socket paths, and the total number of hosts.
func countHostsWithAt(cfg *pgx.ConnConfig) (n, total int) {
	hosts := []string{cfg.Host}
	for _, fallback := range cfg.Fallbacks {
		hosts = append(hosts, fallback.Host)
	}
	for _, host := range hosts {
		network, _ := pgconn.NetworkAddress(host, cfg.Port)
		if network != "unix" && strings.Contains(host, "@") {
			n++
		}
	}
	return n, len(hosts)
}

// redactingConnector is a connector for a location in which a host, port or
// database could be part of the password. pgx quotes those when it fails to
// connect, and so can the server. See redactConnectError.
type redactingConnector struct {
	sqldriver.Connector
}

// Connect implements [sqldriver.Connector].
func (c redactingConnector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, redactConnectError(err)
	}
	return conn, nil
}

// redactConnectError returns an error for err, a failure to connect, that has
// none of err's text, and doesn't wrap err. It keeps what callers check for:
// the code of a server error, and whether ctx ended. If the cause is an error
// from the operating system, it has the text for that error's number, which is
// always the same.
func redactConnectError(err error) error {
	const msg = "failed to connect to PostgreSQL"
	if err == nil {
		return nil
	}

	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		return errz.Err(&pgconn.PgError{
			Severity:            pgErr.Severity,
			SeverityUnlocalized: pgErr.SeverityUnlocalized,
			Code:                pgErr.Code,
			Message:             "failed to connect",
		})
	}
	for _, ctxErr := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, ctxErr) {
			return errz.Wrap(ctxErr, msg)
		}
	}

	// There can be several hosts, each with its own error.
	var reasons []string
	if dnsErr, ok := errors.AsType[*net.DNSError](err); ok && dnsErr.IsNotFound {
		reasons = append(reasons, "no such host")
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		reasons = append(reasons, "connection refused")
	}
	if len(reasons) == 0 {
		errno, ok := errors.AsType[syscall.Errno](err)
		if !ok {
			return errz.New(msg)
		}
		reasons = append(reasons, errno.Error())
	}
	return errz.Errorf("%s: %s", msg, strings.Join(reasons, ", "))
}

const (
	errCodeRelationNotExist   = "42P01"
	errCodeTooManyConnections = "53300"
	errCodeQueryCanceled      = "57014"
	// errCodeInternalError (XX000) is raised, among other cases, as "could not
	// open relation with OID ..." when a relation is dropped between OID
	// resolution and access, i.e. by concurrent DDL.
	errCodeInternalError = "XX000"
	// errCodeNotInPrerequisiteState is raised by a query that can't run in the
	// database's or session's current state. Examples are a query of a
	// materialized view that isn't filled, because it was created or refreshed
	// WITH NO DATA, or of a view that reads one, or that calls currval() for a
	// sequence that the session hasn't used.
	errCodeNotInPrerequisiteState = "55000"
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

// isErrNotInPrerequisiteState returns true if err is a postgres error
// with code 55000 (object_not_in_prerequisite_state).
//
// See: https://www.postgresql.org/docs/14/errcodes-appendix.html
func isErrNotInPrerequisiteState(err error) bool {
	return hasErrCode(err, errCodeNotInPrerequisiteState)
}

// isErrTableNotFound reports whether err indicates a relation that does not
// exist, however it surfaced: a 42P01 (which errw wraps in
// driver.NotExistError), or the typed not-found error returned by the
// readTableMetadata / getMatviewMetadata existence gates (#945), or by
// checkRelationExists. The
// source-wide scan in getSourceMetadata uses this to tolerate a table dropped
// mid-scan by concurrent DDL.
func isErrTableNotFound(err error) bool {
	return errz.Has[*driver.NotExistError](err)
}

// isErrScanRetryable reports whether a metadata-loader error is worth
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
