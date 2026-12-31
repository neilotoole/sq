package cassandra

import (
	"context"
	"database/sql"
	"net"
	"sync/atomic"
	"testing"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/shutdown"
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
	db := sql.OpenDB(newConnector(cfg, lgt.New(t), nil))
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db, &fail.attempts
}

// OpenCancelLimit returns a connection to the server at loc that waits for up to limit for the
// outcome of a write that's canceled. Arg grace can be nil.
func OpenCancelLimit(t *testing.T, loc string, limit time.Duration, grace *shutdown.Grace) *sql.DB {
	t.Helper()
	cfg, err := clusterConfig(loc, "")
	require.NoError(t, err)
	require.NoError(t, useOnlyHosts(t.Context(), nil, cfg, time.Minute))
	c := newConnector(cfg, lgt.New(t), grace)
	c.cancelLimit = limit
	db := sql.OpenDB(c)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db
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

// OpenRefreshing returns a connection to the server at loc, and the number of
// refreshes that noRefresh has prevented. Before each lookup of an address, gocql
// also looks it up as it does for a schema change on a cluster of several nodes.
func OpenRefreshing(t *testing.T, loc string) (*sql.DB, *atomic.Int32) {
	t.Helper()
	cfg, err := clusterConfig(loc, "")
	require.NoError(t, err)
	require.NoError(t, useOnlyHosts(t.Context(), nil, cfg, time.Minute))
	prevented := &atomic.Int32{}
	cfg.AddressTranslator = gocql.AddressTranslatorFunc(func(addr net.IP, port int) (net.IP, int) {
		schemaChange := make(chan net.IP)
		go func() { // It has its own goroutine, as a statement would.
			got, _ := noRefresh{}.Translate(addr, cfg.Port)
			schemaChange <- got
		}()
		if got := <-schemaChange; !got.Equal(addr) {
			t.Errorf("schema change: got address %v, want %v", got, addr)
		}
		got, gotPort := noRefresh{}.Translate(addr, port)
		if got == nil {
			prevented.Add(1)
		}
		return got, gotPort
	})
	db := sql.OpenDB(newConnector(cfg, lgt.New(t), nil))
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db, prevented
}
