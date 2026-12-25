package logger_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/rdias66/radius-loadgen/internal/logger"
)

func TestNew_JSONFields(t *testing.T) {
	var buf bytes.Buffer

	log, err := logger.New(&buf, "info", "json")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	log.Info("auth result",
		logger.WorkerID, "w-01",
		logger.User, "loaduser0001",
		logger.NASIP, "10.0.0.1",
		logger.Result, "accepted",
		logger.LatencyMS, 1.5,
	)

	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("unmarshal JSON output: %v\nraw output: %s", err, buf.String())
	}

	required := []string{"msg", "time", "level", logger.WorkerID, logger.User, logger.NASIP, logger.Result, logger.LatencyMS}
	for _, key := range required {
		if _, ok := rec[key]; !ok {
			t.Errorf("field %q missing from JSON output\nfull record: %v", key, rec)
		}
	}
}

// TestNew_LevelFiltering verifies that records below the configured level are
// suppressed and records at or above it are emitted.
func TestNew_LevelFiltering(t *testing.T) {
	var buf bytes.Buffer

	log, err := logger.New(&buf, "warn", "json")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	log.Info("should be suppressed")
	if buf.Len() != 0 {
		t.Errorf("expected no output for info message at warn level, got: %s", buf.String())
	}

	log.Warn("should appear")
	if buf.Len() == 0 {
		t.Error("expected warn message to be emitted")
	}
}

// TestNew_UnknownLevel verifies that an unrecognised level string returns an error.
func TestNew_UnknownLevel(t *testing.T) {
	_, err := logger.New(io.Discard, "verbose", "json")
	if err == nil {
		t.Error("expected error for unknown level, got nil")
	}
}

// TestNew_UnknownFormat verifies that an unrecognised format string returns an error.
func TestNew_UnknownFormat(t *testing.T) {
	_, err := logger.New(io.Discard, "info", "yaml")
	if err == nil {
		t.Error("expected error for unknown format, got nil")
	}
}

// TestFromCtx_NoLogger verifies that FromCtx never returns nil when no logger
// has been stored in the context.
func TestFromCtx_NoLogger(t *testing.T) {
	log := logger.FromCtx(context.Background())
	if log == nil {
		t.Error("FromCtx should return slog.Default(), not nil")
	}
}

// TestFromCtx_RoundTrip verifies that a logger stored via WithCtx is returned
// unchanged by FromCtx.
func TestFromCtx_RoundTrip(t *testing.T) {
	var buf bytes.Buffer

	stored, err := logger.New(&buf, "debug", "json")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := logger.WithCtx(context.Background(), stored)
	got := logger.FromCtx(ctx)

	if got != stored {
		t.Error("FromCtx did not return the logger stored by WithCtx")
	}
}

// TestNew_AllLevels verifies that New accepts every documented level string.
func TestNew_AllLevels(t *testing.T) {
	for _, lvl := range []string{"debug", "info", "warn", "error"} {
		_, err := logger.New(io.Discard, lvl, "json")
		if err != nil {
			t.Errorf("New with level %q returned unexpected error: %v", lvl, err)
		}
	}
}

// TestNew_AllFormats verifies that New accepts every documented format string.
func TestNew_AllFormats(t *testing.T) {
	for _, fmt := range []string{"text", "json"} {
		_, err := logger.New(io.Discard, "info", fmt)
		if err != nil {
			t.Errorf("New with format %q returned unexpected error: %v", fmt, err)
		}
	}
}
