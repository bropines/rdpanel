package app

import (
	"io"
	"log/slog"

	"github.com/bropines/rdpanel/internal/config"
)

// logLevel is the process log level. NewLogger sets it from the
// configuration; the panel setting log.level changes it at runtime
// (SetLogLevel).
var logLevel = new(slog.LevelVar)

func parseLogLevel(s string) slog.Level {
	switch s {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	return slog.LevelInfo
}

// SetLogLevel changes the level of loggers built by NewLogger.
func SetLogLevel(level string) { logLevel.Set(parseLogLevel(level)) }

// NewLogger builds the process logger from configuration.
func NewLogger(cfg config.LogConfig, w io.Writer) *slog.Logger {
	SetLogLevel(cfg.Level)
	opts := &slog.HandlerOptions{Level: logLevel}
	if cfg.Format == "text" {
		return slog.New(slog.NewTextHandler(w, opts))
	}
	return slog.New(slog.NewJSONHandler(w, opts))
}
