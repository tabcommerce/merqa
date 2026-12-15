package observability

import (
	"io"
	"log/slog"
	"os"
	"strings"
)

// NewLogger builds the process-wide JSON logger. Unknown levels fall back to
// info with a warning; no level can silence errors.
func NewLogger(service string, level string, output io.Writer) *slog.Logger {
	if output == nil {
		output = os.Stdout
	}
	parsed, known := parseLevel(level)
	logger := slog.New(slog.NewJSONHandler(output, &slog.HandlerOptions{Level: parsed})).
		With(slog.String("service", service))
	if !known {
		logger.Warn("unknown log level, falling back to info", "configured_level", level)
	}
	return logger
}

func parseLevel(level string) (slog.Level, bool) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return slog.LevelDebug, true
	case "", "info":
		return slog.LevelInfo, true
	case "warn", "warning":
		return slog.LevelWarn, true
	case "error":
		return slog.LevelError, true
	default:
		return slog.LevelInfo, false
	}
}
