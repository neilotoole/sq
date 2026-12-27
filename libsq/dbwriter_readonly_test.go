package libsq_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
)

// roSQLDriver is a driver.SQLDriver that reports itself as read-only, with
// the test-only type testh.ReadOnlyType. Every other method panics, via the
// nil embedded interface.
type roSQLDriver struct {
	driver.SQLDriver
}

func (roSQLDriver) DriverMetadata() driver.Metadata {
	return driver.Metadata{Type: testh.ReadOnlyType, IsSQL: true, ReadOnly: true}
}

// roGrip is a driver.Grip whose DB method fails the test: a DBWriter must
// refuse a read-only destination before it touches the DB.
type roGrip struct {
	driver.Grip
	t   *testing.T
	src *source.Source
}

func (g roGrip) SQLDriver() driver.SQLDriver { return roSQLDriver{} }

func (g roGrip) Source() *source.Source { return g.src }

func (g roGrip) DB(context.Context) (*sql.DB, error) {
	g.t.Fatal("DB must not be called on a read-only destination")
	return nil, errors.New("unreachable")
}

// TestDBWriter_ReadOnlyDest verifies that DBWriter.Open returns an
// ErrUnsupported error for a read-only destination, before it touches the DB
// or runs any pre-write hook.
func TestDBWriter_ReadOnlyDest(t *testing.T) {
	hookRan := false
	hook := func(context.Context, record.Meta, driver.Grip, sqlz.DB) (bool, error) {
		hookRan = true
		return false, nil
	}

	grip := roGrip{t: t, src: &source.Source{
		Handle: "@ro", Type: testh.ReadOnlyType, Location: location.Parse(testh.ReadOnlyType, ""),
	}}
	w := libsq.NewDBWriter("msg", grip, "tbl", 1, libsq.DBWriterPreWriteHook{Write: hook})

	ctx, cancelFn := context.WithCancel(context.Background())
	defer cancelFn()

	_, _, err := w.Open(ctx, cancelFn, nil)
	require.ErrorIs(t, err, errors.ErrUnsupported)
	var fe *driver.FeatureUnavailableError
	require.ErrorAs(t, err, &fe)
	require.Equal(t, driver.ReasonDriver, fe.Reason)
	require.Equal(t, testh.ReadOnlyType, fe.Driver)
	require.Equal(t, "@ro", fe.Handle)
	require.Equal(t, "writes", fe.Feature)
	require.False(t, hookRan)
}

// TestLazyDBWriter_ReadOnlyDest verifies that a lazy DBWriter refuses a
// read-only destination before it calls openDest, so nothing connects to
// the destination.
func TestLazyDBWriter_ReadOnlyDest(t *testing.T) {
	var opens int
	openDest := func(context.Context) (driver.Grip, error) {
		opens++
		return nil, errors.New("openDest must not be called")
	}

	destSrc := &source.Source{Handle: "@ro", Type: testh.ReadOnlyType, Location: location.Parse(testh.ReadOnlyType, "")}
	w := libsq.NewLazyDBWriter("msg", destSrc, roSQLDriver{}, openDest, "tbl", 1)

	ctx, cancelFn := context.WithCancel(context.Background())
	defer cancelFn()

	_, _, err := w.Open(ctx, cancelFn, nil)
	require.ErrorIs(t, err, errors.ErrUnsupported)
	var fe *driver.FeatureUnavailableError
	require.ErrorAs(t, err, &fe)
	require.Equal(t, driver.ReasonDriver, fe.Reason)
	require.Equal(t, testh.ReadOnlyType, fe.Driver)
	require.Equal(t, "@ro", fe.Handle)
	require.Equal(t, "writes", fe.Feature)
	require.Zero(t, opens, "openDest must not be called for a read-only destination")
}
