// Package logger initialises a structured slog.Logger and provides
// context helpers for attaching and retrieving the logger from a
// context.Context. All packages MUST obtain their logger via FromCtx —
// never via slog.Default() directly.
package logger

import (
	"context"
	"fmt"
	"io"
	"log/slog"
)

// Project-wide log field keys.
// Every package MUST use these constants instead of bare string literals
// so field names stay consistent across all structured log output.
const (
	// WorkerID identifies the worker goroutine that produced the log record.
	WorkerID = "worker_id"
	// User is the subscriber username being authenticated.
	User = "user"
	// NASIP is the NAS-IP-Address attribute sent in the RADIUS packet.
	NASIP = "nas_ip"
	// Result is the outcome of a RADIUS exchange (accepted/rejected/timeout/error).
	Result = "result"
	// LatencyMS is the round-trip time of a RADIUS exchange in milliseconds.
	LatencyMS = "latency_ms"
	// MAC is the Calling-Station-Id (subscriber MAC address).
	MAC = "mac"
	// SessionID is the RADIUS accounting session identifier.
	SessionID = "session_id"
	// FramedIP is the IP address assigned to the subscriber by rlm_sqlippool.
	FramedIP = "framed_ip"
)

// contextKey is an unexported type used as the context key for the logger.
// Using a private type prevents collisions with keys from other packages.
type contextKey struct{}

// New creates a *slog.Logger that writes to w.
//
// level must be one of: debug, info, warn, error.
// format must be one of: text (human-readable), json (machine-readable).
//
// JSON format SHOULD be used in production; text format for development.
// Returns an error if either argument is unrecognised.
func New(w io.Writer, level, format string) (*slog.Logger, error) {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "info":
		lvl = slog.LevelInfo
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		return nil, fmt.Errorf("unknown log level %q: must be debug, info, warn, or error", level)
	}

	opts := &slog.HandlerOptions{Level: lvl}

	var h slog.Handler
	switch format {
	case "text":
		h = slog.NewTextHandler(w, opts)
	case "json":
		h = slog.NewJSONHandler(w, opts)
	default:
		return nil, fmt.Errorf("unknown log format %q: must be text or json", format)
	}

	return slog.New(h), nil
}

// WithCtx returns a copy of ctx with log stored inside it.
// Retrieve it later with FromCtx.
func WithCtx(ctx context.Context, log *slog.Logger) context.Context {
	return context.WithValue(ctx, contextKey{}, log)
}

// FromCtx returns the *slog.Logger stored in ctx by WithCtx.
// If no logger is present it returns slog.Default(), so callers never
// need to nil-check the result.
func FromCtx(ctx context.Context) *slog.Logger {
	if log, ok := ctx.Value(contextKey{}).(*slog.Logger); ok && log != nil {
		return log
	}
	return slog.Default()
}
