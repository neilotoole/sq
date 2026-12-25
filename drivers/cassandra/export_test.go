package cassandra

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg/lgt"
)

// Error codes for OpenFailing.
const (
	ErrCodeOverloaded  = gocql.ErrCodeOverloaded
	ErrCodeReadTimeout = gocql.ErrCodeReadTimeout
)

// OpenFailing returns a connection to the server at loc on which every attempt
// to execute a statement fails, as if the server had responded with an error of
// that code. It also returns the number of attempts.
func OpenFailing(t *testing.T, loc string, code int) (*sql.DB, *atomic.Int32) {
	t.Helper()
	cfg, err := clusterConfig(loc, "")
	require.NoError(t, err)
	require.NoError(t, useOnlyHosts(t.Context(), nil, cfg, time.Minute))
	fail := &failAttempts{err: serverError{code: code, msg: "failed by the test"}}
	cfg.RequestInterceptor = fail
	db := sql.OpenDB(newConnector(cfg, lgt.New(t)))
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db, &fail.attempts
}

// failAttempts is a gocql.RequestInterceptor that fails every attempt with err.
type failAttempts struct {
	err      error
	attempts atomic.Int32
}

// InterceptPreAttempt implements gocql.RequestInterceptor.
func (f *failAttempts) InterceptPreAttempt(context.Context, gocql.RequestAttempt) (gocql.InterceptResult, error) {
	f.attempts.Add(1)
	return gocql.InterceptResult{}, f.err
}

// InterceptPostAttempt implements gocql.RequestInterceptor.
func (f *failAttempts) InterceptPostAttempt(gocql.InterceptResult, error) {}
