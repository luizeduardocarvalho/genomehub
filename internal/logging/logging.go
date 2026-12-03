package logging

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

var jsonMode atomic.Bool

// ParseLevel maps a case-insensitive log level name to a slog.Level.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid log level %q (expected debug, info, warn, or error)", s)
	}
}

// Configure sets the global slog default logger writing to w (defaults to
// os.Stderr) using either JSON or human text format at the requested level.
func Configure(w io.Writer, jsonFormat bool, level string) (*slog.Logger, error) {
	if w == nil {
		w = os.Stderr
	}
	lvl, err := ParseLevel(level)
	if err != nil {
		return nil, err
	}
	opts := &slog.HandlerOptions{Level: lvl}
	var h slog.Handler
	if jsonFormat {
		h = slog.NewJSONHandler(w, opts)
	} else {
		h = slog.NewTextHandler(w, opts)
	}
	logger := slog.New(h)
	slog.SetDefault(logger)
	jsonMode.Store(jsonFormat)
	return logger, nil
}

// IsJSON reports whether structured JSON logging is currently enabled.
func IsJSON() bool {
	return jsonMode.Load()
}

// LogHTTPRequest emits a structured slog JSON entry when --log-json is active,
// or preserves the concise single-line access log format otherwise.
func LogHTTPRequest(method, path string, status, bytes int, humanSize string, dur time.Duration) {
	if IsJSON() {
		slog.Info("http_request",
			"method", method,
			"path", path,
			"status", status,
			"bytes", bytes,
			"duration_ms", dur.Milliseconds(),
		)
		return
	}
	fmt.Printf("%s %s -> %d  %s  %s\n", method, path, status, humanSize, dur.Round(time.Millisecond))
}
