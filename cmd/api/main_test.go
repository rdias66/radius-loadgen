package main

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rdias66/radius-loadgen/internal/engine"
	"github.com/rdias66/radius-loadgen/internal/nas"
	"github.com/rdias66/radius-loadgen/internal/pool"
	radiuspkg "github.com/rdias66/radius-loadgen/internal/radius"
	"github.com/rdias66/radius-loadgen/internal/testutil"
)

func TestStartRequestSessionSettings(t *testing.T) {
	tests := []struct {
		name            string
		body            string
		sessionDuration time.Duration
		maxInFlight     int
	}{
		{"omitted", `{}`, time.Minute, 0},
		{"zero means until shutdown", `{"session_duration":"0"}`, 0, 0},
		{"zero seconds", `{"session_duration":"0s"}`, 0, 0},
		{"set", `{"session_duration":"90s","max_in_flight":25}`, 90 * time.Second, 25},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var req startRequest
			if err := json.Unmarshal([]byte(tt.body), &req); err != nil {
				t.Fatal(err)
			}
			cfg, err := req.engineConfig()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.SessionDuration != tt.sessionDuration || cfg.MaxInFlight != tt.maxInFlight {
				t.Errorf("session duration %v, max in flight %d, want %v, %d",
					cfg.SessionDuration, cfg.MaxInFlight, tt.sessionDuration, tt.maxInFlight)
			}
		})
	}
}

type users struct{}

func (users) Next() pool.User { return pool.User{Username: "u", Password: "p"} }
func (users) Len() int        { return 1 }

type nases struct{}

func (nases) Next() net.IP { return net.IPv4(10, 0, 0, 1) }
func (nases) Len() int     { return 1 }

type rejectingSender struct{}

func (rejectingSender) SendAuth(context.Context, radiuspkg.AuthRequest) (radiuspkg.AuthResult, error) {
	return radiuspkg.AuthResult{Code: radiuspkg.AuthRejected}, nil
}

func (rejectingSender) SendAcct(context.Context, radiuspkg.AcctRequest) error { return nil }

func newTestServer() *server {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return &server{eng: engine.New(rejectingSender{}, users{}, nases{}, log), log: log}
}

func call(t *testing.T, srv *server, method, path, body string, wantStatus int) []byte {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	if rec.Code != wantStatus {
		t.Errorf("%s %s %s: status = %d, want %d, body %s", method, path, body, rec.Code, wantStatus, rec.Body)
	}
	return rec.Body.Bytes()
}

func startRun(t *testing.T, srv *server) {
	t.Helper()
	call(t, srv, http.MethodPost, "/api/simulation/start", `{"workers":1,"rps":1}`, http.StatusOK)
	t.Cleanup(func() { _ = srv.eng.Stop() })
}

func TestHealth(t *testing.T) {
	call(t, newTestServer(), http.MethodGet, "/health", "", http.StatusOK)
}

func TestStartStatusStop(t *testing.T) {
	srv := newTestServer()
	call(t, srv, http.MethodPost, "/api/simulation/stop", "", http.StatusConflict)
	startRun(t, srv)
	call(t, srv, http.MethodPost, "/api/simulation/start", `{}`, http.StatusConflict)

	var status map[string]any
	if err := json.Unmarshal(call(t, srv, http.MethodGet, "/api/simulation/status", "", http.StatusOK), &status); err != nil {
		t.Fatal(err)
	}
	if status["state"] != "running" || status["rps"] != 1.0 {
		t.Errorf("status = %v", status)
	}
	call(t, srv, http.MethodPost, "/api/simulation/stop", "", http.StatusOK)
	call(t, srv, http.MethodGet, "/api/simulation/status", "", http.StatusOK)
}

func TestUpdateConfigStatusCodes(t *testing.T) {
	srv := newTestServer()
	call(t, srv, http.MethodPut, "/api/simulation/config", `{"rps":5}`, http.StatusConflict)
	startRun(t, srv)
	for _, body := range []string{
		`{"rps":`,
		`{"rps":"fast"}`,
		`{"rps":0}`,
		`{"rps":7,"bad_auth_rate":2}`,
		`{"dup_mac_rate":-1}`,
		`{"interim_interval":"soon"}`,
		`{"interim_interval":"-1s"}`,
	} {
		call(t, srv, http.MethodPut, "/api/simulation/config", body, http.StatusBadRequest)
	}
	if got := srv.eng.Status(); got.RPS != 1 {
		t.Errorf("rps = %d after rejected updates, want 1", got.RPS)
	}

	var status map[string]any
	body := call(t, srv, http.MethodPut, "/api/simulation/config", `{"rps":5,"interim_interval":"2s"}`, http.StatusOK)
	if err := json.Unmarshal(body, &status); err != nil {
		t.Fatal(err)
	}
	if status["rps"] != 5.0 || status["interim_interval"] != "2s" {
		t.Errorf("status = %v", status)
	}
}

func TestScenarioEndpointIsGone(t *testing.T) {
	call(t, newTestServer(), http.MethodPost, "/api/simulation/scenario", `{}`, http.StatusNotFound)
}

func TestLogs(t *testing.T) {
	columns := []string{"event_time", "event", "username", "mac", "framed_ip",
		"session_id", "session_time_s", "input_octets", "output_octets", "terminate_cause"}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	t.Run("success", func(t *testing.T) {
		q := &testutil.FakeQuery{Columns: columns, Rows: [][]driver.Value{
			{at, "Session start", "u", "m", "100.64.0.1", "s1", int64(1), int64(2), int64(3), "User-Request"},
			{at, "Login OK", "u", "m", nil, nil, nil, nil, nil, nil},
		}}
		srv := newTestServer()
		srv.db = testutil.NewFakeDB(t, q)

		var events []logEvent
		body := call(t, srv, http.MethodGet, "/api/logs?limit=5000&username=u&event=Login+OK", "", http.StatusOK)
		if err := json.Unmarshal(body, &events); err != nil {
			t.Fatal(err)
		}
		if len(events) != 2 || events[0].FramedIP == nil || *events[0].FramedIP != "100.64.0.1" || events[1].FramedIP != nil {
			t.Errorf("events = %s", body)
		}
		if want := []driver.Value{"u", "Login OK", int64(1000)}; !slices.Equal(q.Args, want) {
			t.Errorf("query args = %v, want %v", q.Args, want)
		}
	})

	for name, q := range map[string]testutil.FakeQuery{
		"query fails":     {Columns: columns, QueryErr: errors.New("down")},
		"iteration fails": {Columns: columns, RowsErr: errors.New("reset")},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newTestServer()
			srv.db = testutil.NewFakeDB(t, &q)
			call(t, srv, http.MethodGet, "/api/logs", "", http.StatusInternalServerError)
		})
	}
}

func TestStartRejectsInvalidSessionSettings(t *testing.T) {
	for _, body := range []string{
		`{"session_duration":"-1s"}`,
		`{"session_duration":"soon"}`,
		`{"max_in_flight":-1}`,
		`{"ramp":"-1s"}`,
		`{"interim_interval":"-1s"}`,
		`{"collision_pool_size":-1}`,
		`{"bad_auth_rate":2}`,
		`{"ramp":"soon"}`,
		`{"interim_interval":"soon"}`,
		`{"workers":-1}`,
		`{`,
	} {
		t.Run(body, func(t *testing.T) {
			rec := httptest.NewRecorder()
			newTestServer().routes().ServeHTTP(rec,
				httptest.NewRequest(http.MethodPost, "/api/simulation/start", strings.NewReader(body)))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", rec.Code)
			}
		})
	}
}

type slowRejecter struct{ delay time.Duration }

func (s slowRejecter) SendAuth(context.Context, radiuspkg.AuthRequest) (radiuspkg.AuthResult, error) {
	time.Sleep(s.delay)
	return radiuspkg.AuthResult{Code: radiuspkg.AuthRejected}, nil
}

func (slowRejecter) SendAcct(context.Context, radiuspkg.AcctRequest) error { return nil }

func serve(t *testing.T, srv *server, method, path, body string) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMetricsSnapshotOfARunningSimulation(t *testing.T) {
	users, err := pool.NewRoundRobinUserPool([]pool.User{{Username: "u", Password: "p"}})
	if err != nil {
		t.Fatal(err)
	}
	nases, err := nas.NewPool([]string{"10.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		log := slog.New(slog.NewTextHandler(io.Discard, nil))
		eng := engine.New(slowRejecter{delay: 20 * time.Millisecond}, users, nases, log)
		srv := &server{eng: eng, log: log}

		serve(t, srv, http.MethodPost, "/api/simulation/start", `{"workers":1,"rps":10,"ramp":"0s"}`)
		time.Sleep(time.Second)
		serve(t, srv, http.MethodPut, "/api/simulation/config", `{"rps":50}`)
		time.Sleep(time.Second)
		serve(t, srv, http.MethodPost, "/api/simulation/stop", "")
		snapshot := serve(t, srv, http.MethodGet, "/api/metrics/snapshot", "")

		if snapshot["target_rps"] != 50.0 {
			t.Errorf("target_rps after updating to 50 = %v", snapshot["target_rps"])
		}
		for _, key := range []string{"latency_p50_ms", "latency_p95_ms", "latency_p99_ms", "latency_max_ms", "latency_mean_ms"} {
			got, ok := snapshot[key].(float64)
			if !ok || math.Abs(got-20) > 20.0/64 {
				t.Errorf("%s = %v, want 20", key, snapshot[key])
			}
		}
	})
}

func TestMetricsSnapshotReportsSkipped(t *testing.T) {
	rec := httptest.NewRecorder()
	newTestServer().routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/metrics/snapshot", nil))

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["skipped"]; !ok {
		t.Errorf("snapshot %s has no skipped field", rec.Body)
	}
}

type slowStopper struct {
	stopDelay time.Duration
	started   chan struct{}
	stops     *atomic.Int64
}

func newSlowStopper(stopDelay time.Duration) slowStopper {
	return slowStopper{stopDelay: stopDelay, started: make(chan struct{}, 1), stops: new(atomic.Int64)}
}

func (slowStopper) SendAuth(context.Context, radiuspkg.AuthRequest) (radiuspkg.AuthResult, error) {
	return radiuspkg.AuthResult{Code: radiuspkg.AuthAccepted, FramedIP: net.IPv4(100, 64, 0, 1)}, nil
}

func (s slowStopper) SendAcct(_ context.Context, req radiuspkg.AcctRequest) error {
	switch req.StatusType {
	case radiuspkg.AcctStart:
		select {
		case s.started <- struct{}{}:
		default:
		}
	case radiuspkg.AcctStop:
		time.Sleep(s.stopDelay)
		s.stops.Add(1)
	}
	return nil
}

const openEndedRun = `{"workers":1,"rps":100,"ramp":"0s","accounting_enabled":true,"session_duration":"0s"}`

func post(url, body string) (string, error) {
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck
	out, err := io.ReadAll(resp.Body)
	return fmt.Sprintf("%d %s", resp.StatusCode, strings.TrimSpace(string(out))), err
}

func TestStopOutlivesTheWriteTimeout(t *testing.T) {
	sender := newSlowStopper(400 * time.Millisecond)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := &server{eng: engine.New(sender, users{}, nases{}, log), log: log}
	ts := httptest.NewUnstartedServer(srv.routes())
	ts.Config.WriteTimeout = 100 * time.Millisecond
	ts.Start()
	defer ts.Close()

	if got, err := post(ts.URL+"/api/simulation/start", openEndedRun); err != nil || !strings.HasPrefix(got, "200 ") {
		t.Fatalf("start = %q, %v", got, err)
	}
	t.Cleanup(func() { _ = srv.eng.Stop() })
	<-sender.started

	got, err := post(ts.URL+"/api/simulation/stop", "")
	if want := `200 {"status":"stopped"}`; err != nil || got != want {
		t.Errorf("stop slower than the write timeout = %q, %v, want %q", got, err, want)
	}
}

func TestShutdownDrainsTheSimulation(t *testing.T) {
	for _, stopRequestInFlight := range []bool{false, true} {
		t.Run(fmt.Sprintf("stop request in flight %v", stopRequestInFlight), func(t *testing.T) {
			sender := newSlowStopper(400 * time.Millisecond)
			log := slog.New(slog.NewTextHandler(io.Discard, nil))
			srv := &server{eng: engine.New(sender, users{}, nases{}, log), log: log}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			url := "http://" + ln.Addr().String()
			ctx, sigterm := context.WithCancel(context.Background())
			defer sigterm()
			served := make(chan error, 1)
			go func() {
				served <- srv.serve(ctx, &http.Server{Handler: srv.routes()}, ln, 50*time.Millisecond)
			}()

			if got, err := post(url+"/api/simulation/start", openEndedRun); err != nil || !strings.HasPrefix(got, "200 ") {
				t.Fatalf("start = %q, %v", got, err)
			}
			t.Cleanup(func() { _ = srv.eng.Stop() })
			<-sender.started

			stopped := make(chan string, 1)
			if stopRequestInFlight {
				go func() {
					got, err := post(url+"/api/simulation/stop", "")
					stopped <- fmt.Sprint(got, err)
				}()
				for srv.eng.Status().State == engine.StateRunning {
					time.Sleep(time.Millisecond)
				}
			}
			sigterm()

			if err := <-served; err != nil {
				t.Errorf("serve = %v", err)
			}
			if got := sender.stops.Load(); got == 0 || srv.eng.Status().State != engine.StateStopped {
				t.Errorf("serve returned with %d Stops sent and the engine %v", got, srv.eng.Status().State)
			}
			if stopRequestInFlight {
				if got, want := <-stopped, `200 {"status":"stopped"}<nil>`; got != want {
					t.Errorf("stop request = %q, want %q", got, want)
				}
			}
		})
	}
}

func TestUnmatchedRequestsAreAnsweredInJSON(t *testing.T) {
	tests := []struct {
		method, path string
		status       int
		allow, body  string
	}{
		{http.MethodGet, "/nope", http.StatusNotFound, "", `{"error":"not found"}`},
		{http.MethodGet, "/api/simulation/start", http.StatusMethodNotAllowed, "POST", `{"error":"method not allowed"}`},
		{http.MethodPost, "/health", http.StatusMethodNotAllowed, "GET, HEAD", `{"error":"method not allowed"}`},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			newTestServer().routes().ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))

			got := strings.TrimSpace(rec.Body.String())
			if rec.Code != tt.status || got != tt.body {
				t.Errorf("response = %d %q, want %d %q", rec.Code, got, tt.status, tt.body)
			}
			if contentType := rec.Header().Get("Content-Type"); contentType != "application/json" {
				t.Errorf("Content-Type = %q", contentType)
			}
			if allow := rec.Header().Get("Allow"); allow != tt.allow {
				t.Errorf("Allow = %q, want %q", allow, tt.allow)
			}
		})
	}
}
