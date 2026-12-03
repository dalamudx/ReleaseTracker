// Package diagnostic configures process-owned, structured event logs.
package diagnostic

import (
	"context"
	"io"
	"log/slog"
	"strings"
)

// New leaves level changes live on existing loggers, including request and task children.
func New(out io.Writer, level *slog.LevelVar) *slog.Logger {
	return slog.New(slog.NewJSONHandler(out, &slog.HandlerOptions{Level: level, ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && a.Key == slog.LevelKey && a.Value.Any() == slog.LevelWarn {
			return slog.String(slog.LevelKey, "WARNING")
		}
		return a
	}}))
}

// Level follows the original setting's normalization and fallback.
func Level(value string) slog.Level {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "DEBUG":
		return slog.LevelDebug
	case "WARNING":
		return slog.LevelWarn
	case "ERROR":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

type loggerKey struct{}

func WithLogger(ctx context.Context, logger *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey{}, logger)
}
func Logger(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(loggerKey{}).(*slog.Logger); ok {
		return l
	}
	return slog.Default()
}

// TaskAttempt correlates durable numeric IDs with the originating logger, not the private task payload.
func TaskAttempt(ctx context.Context, taskID, attemptID int64) *slog.Logger {
	return Logger(ctx).With("task_id", taskID, "attempt_id", attemptID)
}
