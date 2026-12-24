package cli

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// errProvider is a driver.Provider that has no drivers.
type errProvider struct{}

func (errProvider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	return nil, errz.Errorf("no driver for type {%s}", typ)
}

// TestNewSource_LogOmitsSecrets verifies that newSource doesn't log
// secrets from the unvalidated location, including one under a query
// key that location.Redact doesn't recognize.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func TestNewSource_LogOmitsSecrets(t *testing.T) {
	const (
		secret1 = "s3cr3tONE"
		secret2 = "s3cr3tTWO"
	)
	loc := "postgres://alice:" + secret1 + "@host/db?clientSecrt=" + secret2

	for _, opts := range []options.Options{nil, {}} {
		buf := &bytes.Buffer{}
		log := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		ctx := lg.NewContext(context.Background(), log)

		_, err := newSource(ctx, errProvider{}, drivertype.Pg, "@pg", loc, opts)
		require.Error(t, err)

		got := buf.String()
		require.Contains(t, got, "handle=@pg")
		require.Contains(t, got, "scheme=postgres")
		require.NotContains(t, got, secret1)
		require.NotContains(t, got, secret2)
	}
}
