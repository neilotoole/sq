package databricks

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sync/atomic"

	dbxlogger "github.com/databricks/databricks-sql-go/v2/logger"
	"github.com/rs/zerolog"
)

// logMsg is the fixed message of every forwarded driver log record. The
// driver's own message is never forwarded, because it can carry SQL text or
// error text.
const logMsg = "databricks-sql-go"

// logAllowlist is the set of zerolog fields that are forwarded: the
// connection, query and correlation IDs that databricks-sql-go attaches
// to its log lines. The driver doesn't emit SQLSTATE or error class as
// fields, only inside message text, which isn't forwarded.
var logAllowlist = []string{"connId", "queryId", "corrId"}

// logTarget is the logger that driver log lines are forwarded to. A nil
// value means discard.
var logTarget atomic.Pointer[slog.Logger]

// SetLogger sets the logger that databricks-sql-go's log lines are forwarded
// to. Only warn-level and above lines are forwarded, as a fixed message
// plus the allowlisted ID fields. A nil log discards them, which is the
// default.
func SetLogger(log *slog.Logger) {
	logTarget.Store(log)
}

func init() { //nolint:gochecknoinits
	// databricks-sql-go logs zerolog JSON to stderr by default. Route it to
	// the forwarder instead, so nothing reaches stderr.
	dbxlogger.SetLogOutput(forwarder{})
	_ = dbxlogger.SetLogLevel("warn")
}

// forwarder is a zerolog.LevelWriter that forwards each driver log line to
// the logger set via SetLogger.
type forwarder struct{}

var _ zerolog.LevelWriter = forwarder{}

// Write implements io.Writer. It's only reached for lines without a level.
func (f forwarder) Write(p []byte) (int, error) {
	f.forward(zerolog.NoLevel, p)
	return len(p), nil
}

// WriteLevel implements zerolog.LevelWriter.
func (f forwarder) WriteLevel(l zerolog.Level, p []byte) (int, error) {
	f.forward(l, p)
	return len(p), nil
}

func (forwarder) forward(l zerolog.Level, p []byte) {
	log := logTarget.Load()
	if log == nil {
		return
	}

	var fields map[string]json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(p)).Decode(&fields); err != nil {
		return
	}

	// Prefer the level in the line, which is what zerolog wrote.
	if raw, ok := fields[zerolog.LevelFieldName]; ok {
		var name string
		if json.Unmarshal(raw, &name) == nil {
			if parsed, err := zerolog.ParseLevel(name); err == nil {
				l = parsed
			}
		}
	}

	var lvl slog.Level
	switch {
	case l >= zerolog.ErrorLevel:
		lvl = slog.LevelError
	case l == zerolog.WarnLevel:
		lvl = slog.LevelWarn
	default:
		// Below warn: the driver level is warn, so this shouldn't happen.
		return
	}

	attrs := make([]any, 0, len(logAllowlist))
	for _, name := range logAllowlist {
		raw, ok := fields[name]
		if !ok {
			continue
		}
		var val string
		if json.Unmarshal(raw, &val) != nil || val == "" {
			continue
		}
		attrs = append(attrs, slog.String(name, val))
	}

	log.Log(context.Background(), lvl, logMsg, attrs...)
}
