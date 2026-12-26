package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rdias66/radius-loadgen/internal/radiusflags"
)

func TestRunStartsWithAUsersFileAndNoDatabase(t *testing.T) {
	file := filepath.Join(t.TempDir(), "users.csv")
	if err := os.WriteFile(file, []byte("alice,secret1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shutdown, cancel := context.WithCancel(context.Background())
	cancel()
	err := run(shutdown, apiConfig{
		apiAddr: "127.0.0.1:0", host: "127.0.0.1", secret: "s", nasPool: "127.0.0.1",
		users: radiusflags.UserSource{File: file},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Errorf("run with a users file: %v", err)
	}
}

func TestLogsWithoutADatabaseSaysSo(t *testing.T) {
	body := call(t, newTestServer(), http.MethodGet, "/api/logs", "", http.StatusNotImplemented)
	if !strings.Contains(string(body), "--users-file") {
		t.Errorf("body does not explain why: %s", body)
	}
}
