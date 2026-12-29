package cassandra

import (
	"context"
	"log/slog"
	"sync"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
)

var _ gocql.StructuredLogger = (*gocqlLogger)(nil)

// gocqlLogger logs gocql's messages to log, until it's closed. A goroutine of
// gocql can outlive its session, and log after sq has closed the log.
type gocqlLogger struct {
	log    *slog.Logger
	mu     sync.RWMutex
	closed bool
}

// close stops l from logging. It waits for a message that's being logged.
func (l *gocqlLogger) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
}

// Error implements gocql.StructuredLogger. gocql logs an error that it recovers
// from, or that it also returns, so it's only a warning here.
func (l *gocqlLogger) Error(msg string, fields ...gocql.LogField) {
	l.write(slog.LevelWarn, msg, fields)
}

// Warning implements gocql.StructuredLogger.
func (l *gocqlLogger) Warning(msg string, fields ...gocql.LogField) {
	l.write(slog.LevelWarn, msg, fields)
}

// Info implements gocql.StructuredLogger.
func (l *gocqlLogger) Info(msg string, fields ...gocql.LogField) {
	l.write(slog.LevelDebug, msg, fields)
}

// Debug implements gocql.StructuredLogger.
func (l *gocqlLogger) Debug(msg string, fields ...gocql.LogField) {
	l.write(slog.LevelDebug, msg, fields)
}

func (l *gocqlLogger) write(level slog.Level, msg string, fields []gocql.LogField) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	ctx := context.Background()
	if l.closed || !l.log.Enabled(ctx, level) {
		return
	}
	attrs := make([]slog.Attr, len(fields))
	for i, f := range fields {
		attrs[i] = slog.Any(f.Name, f.Value.Any())
	}
	l.log.LogAttrs(ctx, level, "gocql: "+msg, attrs...)
}
