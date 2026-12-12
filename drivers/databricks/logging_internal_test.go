package databricks

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	dbxlogger "github.com/databricks/databricks-sql-go/v2/logger"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

func TestForwarder_Allowlist(t *testing.T) {
	buf := &bytes.Buffer{}
	SetLogger(slog.New(slog.NewJSONHandler(buf, nil)))
	t.Cleanup(func() { SetLogger(nil) })

	line := `{"level":"warn","connId":"c1","queryId":"q1","message":"SELECT dapiSECRET","error":"boom dapiSECRET"}`
	_, err := forwarder{}.WriteLevel(zerolog.WarnLevel, []byte(line))
	require.NoError(t, err)

	require.Equal(t, 1, bytes.Count(buf.Bytes(), []byte("\n")))
	require.False(t, strings.Contains(buf.String(), "dapi"), "log contains a token")
	require.False(t, strings.Contains(buf.String(), "SELECT"), "log contains the statement")

	var rec map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &rec))
	require.Equal(t, "databricks-sql-go", rec["msg"])
	require.Equal(t, "WARN", rec["level"])
	require.Equal(t, "c1", rec["connId"])
	require.Equal(t, "q1", rec["queryId"])
	// time, level, msg, connId, queryId: nothing else.
	require.Len(t, rec, 5)
}

func TestForwarder_ErrorLevel(t *testing.T) {
	buf := &bytes.Buffer{}
	SetLogger(slog.New(slog.NewJSONHandler(buf, nil)))
	t.Cleanup(func() { SetLogger(nil) })

	_, err := forwarder{}.WriteLevel(zerolog.ErrorLevel, []byte(`{"level":"error","corrId":"x","message":"m"}`))
	require.NoError(t, err)
	require.Contains(t, buf.String(), `"level":"ERROR"`)
	require.Contains(t, buf.String(), `"corrId":"x"`)
}

func TestForwarder_DefaultDiscard(t *testing.T) {
	SetLogger(nil)
	require.NotPanics(t, func() {
		_, err := forwarder{}.WriteLevel(zerolog.WarnLevel, []byte(`{"level":"warn","connId":"c1","message":"m"}`))
		require.NoError(t, err)
		_, err = forwarder{}.Write([]byte("not json"))
		require.NoError(t, err)
	})
}

func TestForwarder_ThroughDriverLogger(t *testing.T) {
	buf := &bytes.Buffer{}
	SetLogger(slog.New(slog.NewJSONHandler(buf, nil)))
	t.Cleanup(func() { SetLogger(nil) })

	log := dbxlogger.WithContext("conn-1", "corr-1", "query-1")
	log.Info().Msg("below warn, dropped")
	log.Warn().Msg("SELECT dapiSECRET")
	require.Equal(t, 1, bytes.Count(buf.Bytes(), []byte("\n")))
	require.Contains(t, buf.String(), `"connId":"conn-1"`)
	require.Contains(t, buf.String(), `"queryId":"query-1"`)
	require.False(t, strings.Contains(buf.String(), "dapi"), "log contains a token")
}

func TestLoggerLevel(t *testing.T) {
	require.Equal(t, "warn", dbxlogger.Logger.GetLevel().String())
}
