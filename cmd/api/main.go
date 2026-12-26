// Command api is the NAS simulator REST API server. It wraps the loadgen engine
// and exposes HTTP endpoints to start, stop, reconfigure, and observe a RADIUS
// load simulation without restarting the process.
//
// Usage:
//
//	api --host freeradius --secret localtesting123 \
//	    --seed-dsn "postgres://..." --api-addr :8080
//
//	api --host radius.example.net --users-file users.csv --api-addr 127.0.0.1:8080
//
// Users come from a CSV file (--users-file) or from a PostgreSQL radcheck table.
// The SEED_DSN environment variable is used when neither --seed-dsn nor
// --users-file is supplied. Without a database, GET /api/logs is not available.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "github.com/lib/pq"

	"github.com/rdias66/radius-loadgen/internal/engine"
	"github.com/rdias66/radius-loadgen/internal/logger"
	"github.com/rdias66/radius-loadgen/internal/nas"
	"github.com/rdias66/radius-loadgen/internal/pool"
	radiuspkg "github.com/rdias66/radius-loadgen/internal/radius"
	"github.com/rdias66/radius-loadgen/internal/radiusflags"
)

const shutdownTimeout = 10 * time.Second

// apiConfig holds the validated CLI flags for this command.
type apiConfig struct {
	apiAddr  string
	host     string
	port     int
	acctPort int
	secret   string

	users   radiusflags.UserSource
	nasPool string // comma-separated IPs

	logLevel  string
	logFormat string
}

func main() {
	cfg := parseFlags()

	log, err := logger.New(os.Stderr, cfg.logLevel, cfg.logFormat)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init logger: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, cfg, log); err != nil {
		log.Error("api server failed", "error", err)
		os.Exit(1)
	}
}

func parseFlags() apiConfig {
	var cfg apiConfig

	flag.StringVar(&cfg.apiAddr, "api-addr", ":8080",
		"HTTP API listen address")
	radiusflags.Register(flag.CommandLine, &cfg.host, &cfg.secret, os.Getenv)
	flag.IntVar(&cfg.port, "port", 1812,
		"RADIUS authentication port")
	flag.IntVar(&cfg.acctPort, "acct-port", 1813,
		"RADIUS accounting port")

	cfg.users.Register(flag.CommandLine, os.Getenv)
	flag.StringVar(&cfg.nasPool, "nas-pool", "127.0.0.1",
		"comma-separated NAS IP addresses cycled across requests")

	flag.StringVar(&cfg.logLevel, "log-level", "info",
		"log level: debug|info|warn|error")
	flag.StringVar(&cfg.logFormat, "log-format", "text",
		"log format: text|json")

	flag.Parse()
	return cfg
}

// run is the testable core of the api command.
func run(ctx context.Context, cfg apiConfig, log *slog.Logger) error {
	if cfg.host == "" {
		return fmt.Errorf("config: host must not be empty")
	}
	if cfg.secret == "" {
		return fmt.Errorf("config: secret must not be empty")
	}
	if err := cfg.users.Validate(); err != nil {
		return fmt.Errorf("config: %w", err)
	}

	// Parse NAS pool.
	rawIPs := strings.Split(cfg.nasPool, ",")
	for i, s := range rawIPs {
		rawIPs[i] = strings.TrimSpace(s)
	}
	nasPool, err := nas.NewPool(rawIPs)
	if err != nil {
		return fmt.Errorf("nas pool: %w", err)
	}

	// Load the users once at startup; they are reused across Start/Stop cycles.
	var db *sql.DB
	var users []pool.User
	if cfg.users.File != "" {
		log.Info("reading users; event logs are off without a database", "file", cfg.users.File)
		users, err = pool.LoadUsersFromFile(cfg.users.File)
	} else {
		// The database stays open for the lifetime of the server so that
		// /api/logs can query v_connection_log at any time.
		log.Info("connecting to postgres", "host", dsnHost(cfg.users.DSN))
		db, err = sql.Open("postgres", cfg.users.DSN)
		if err != nil {
			return fmt.Errorf("open db: %w", err)
		}
		defer db.Close() //nolint:errcheck

		pingCtx, pingCancel := context.WithTimeout(ctx, 5*time.Second)
		defer pingCancel()
		if err := db.PingContext(pingCtx); err != nil {
			return fmt.Errorf("ping postgres: %w", err)
		}

		loadCtx, loadCancel := context.WithTimeout(ctx, 30*time.Second)
		defer loadCancel()
		users, err = pool.LoadUsersFromDB(loadCtx, db)
	}
	if err != nil {
		return fmt.Errorf("load users: %w", err)
	}
	userPool, err := pool.NewRoundRobinUserPool(users)
	if err != nil {
		return fmt.Errorf("build user pool: %w", err)
	}
	log.Info("user pool ready", "count", userPool.Len(), "nas_ips", nasPool.Len())

	sender := radiuspkg.NewClient(
		cfg.host, cfg.port, cfg.acctPort, cfg.secret,
		5*time.Second,
	)

	eng := engine.New(sender, userPool, nasPool, log)

	srv := &server{eng: eng, db: db, log: log}

	httpSrv := &http.Server{
		Addr:         cfg.apiAddr,
		Handler:      srv.routes(),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	ln, err := net.Listen("tcp", cfg.apiAddr)
	if err != nil {
		return fmt.Errorf("http server: %w", err)
	}
	return srv.serve(ctx, httpSrv, ln, shutdownTimeout)
}

func (s *server) serve(ctx context.Context, httpSrv *http.Server, ln net.Listener, shutdownTimeout time.Duration) error {
	httpErrCh := make(chan error, 1)
	go func() {
		s.log.Info("API server listening", "addr", ln.Addr().String())
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			httpErrCh <- err
		}
		close(httpErrCh)
	}()

	select {
	case <-ctx.Done():
	case err := <-httpErrCh:
		if err != nil {
			return fmt.Errorf("http server: %w", err)
		}
		return nil
	}

	s.log.Info("shutdown signal received")

	if stopErr := s.eng.Stop(); stopErr != nil && !errors.Is(stopErr, engine.ErrNotRunning) {
		s.log.Error("engine stop during shutdown", "error", stopErr)
	}
	s.eng.AwaitDrain()

	shutCtx, shutCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer shutCancel()
	if err := httpSrv.Shutdown(shutCtx); err != nil {
		return fmt.Errorf("http shutdown: %w", err)
	}

	return nil
}

// server holds the shared dependencies for all HTTP handlers.
type server struct {
	eng *engine.Engine
	db  *sql.DB // nil when the users come from a file
	log *slog.Logger
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("POST /api/simulation/start", s.handleStart)
	mux.HandleFunc("POST /api/simulation/stop", s.handleStop)
	mux.HandleFunc("GET /api/simulation/status", s.handleStatus)
	mux.HandleFunc("PUT /api/simulation/config", s.handleUpdateConfig)
	mux.HandleFunc("GET /api/metrics/snapshot", s.handleMetricsSnapshot)
	mux.HandleFunc("GET /api/logs", s.handleLogs)
	return jsonUnmatched(mux)
}

func jsonUnmatched(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if refusal, pattern := mux.Handler(r); pattern == "" {
			refusal.ServeHTTP(&jsonErrorWriter{ResponseWriter: w}, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

type jsonErrorWriter struct {
	http.ResponseWriter
	replaced bool
}

func (w *jsonErrorWriter) WriteHeader(status int) {
	if status < http.StatusBadRequest {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	w.replaced = true
	writeError(w.ResponseWriter, status, strings.ToLower(http.StatusText(status)))
}

func (w *jsonErrorWriter) Write(body []byte) (int, error) {
	if w.replaced {
		return len(body), nil
	}
	return w.ResponseWriter.Write(body)
}

// ── JSON helpers ────────────────────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// ── Request / response types ────────────────────────────────────────────────

type startRequest struct {
	Workers           int     `json:"workers"`
	RPS               int     `json:"rps"`
	Ramp              string  `json:"ramp"` // Go duration string e.g. "30s"
	BadAuthRate       float64 `json:"bad_auth_rate"`
	DupMACRate        float64 `json:"dup_mac_rate"`
	CollisionPoolSize int     `json:"collision_pool_size"`
	InterimInterval   string  `json:"interim_interval"` // Go duration string
	AccountingEnabled bool    `json:"accounting_enabled"`
	SessionDuration   string  `json:"session_duration"`
	MaxInFlight       int     `json:"max_in_flight"`
}

// configUpdateRequest is the JSON body for PUT /api/simulation/config.
// All fields are optional; omitted fields are left unchanged.
type configUpdateRequest struct {
	RPS             *int     `json:"rps"`
	BadAuthRate     *float64 `json:"bad_auth_rate"`
	DupMACRate      *float64 `json:"dup_mac_rate"`
	InterimInterval *string  `json:"interim_interval"` // duration string
}

type metricsResponse struct {
	DurationSeconds float64 `json:"duration_seconds"`
	Workers         int     `json:"workers"`
	TargetRPS       int     `json:"target_rps"`
	ActualRPS       float64 `json:"actual_rps"`
	Sent            int64   `json:"sent"`
	Accepted        int64   `json:"accepted"`
	Rejected        int64   `json:"rejected"`
	Timeout         int64   `json:"timeout"`
	Error           int64   `json:"error"`
	Skipped         int64   `json:"skipped"`
	LatencyP50MS    float64 `json:"latency_p50_ms"`
	LatencyP95MS    float64 `json:"latency_p95_ms"`
	LatencyP99MS    float64 `json:"latency_p99_ms"`
	LatencyMaxMS    float64 `json:"latency_max_ms"`
	LatencyMeanMS   float64 `json:"latency_mean_ms"`
}

// logEvent is a single row from v_connection_log returned by GET /api/logs.
type logEvent struct {
	EventTime      time.Time `json:"event_time"`
	Event          string    `json:"event"`
	Username       string    `json:"username"`
	MAC            string    `json:"mac"`
	FramedIP       *string   `json:"framed_ip,omitempty"`
	SessionID      *string   `json:"session_id,omitempty"`
	SessionTimeSec *int64    `json:"session_time_s,omitempty"`
	InputOctets    *int64    `json:"input_octets,omitempty"`
	OutputOctets   *int64    `json:"output_octets,omitempty"`
	TerminateCause *string   `json:"terminate_cause,omitempty"`
}

// ── Handlers ────────────────────────────────────────────────────────────────

// handleHealth handles GET /health — liveness probe for orchestrators.
func (s *server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (req startRequest) engineConfig() (engine.Config, error) {
	if req.Workers == 0 {
		req.Workers = 10
	}
	if req.RPS == 0 {
		req.RPS = 100
	}
	if req.Ramp == "" {
		req.Ramp = "30s"
	}
	if req.InterimInterval == "" {
		req.InterimInterval = "60s"
	}
	if req.SessionDuration == "" {
		req.SessionDuration = "60s"
	}

	ramp, err := time.ParseDuration(req.Ramp)
	if err != nil {
		return engine.Config{}, fmt.Errorf("invalid ramp: %w", err)
	}
	interim, err := time.ParseDuration(req.InterimInterval)
	if err != nil {
		return engine.Config{}, fmt.Errorf("invalid interim_interval: %w", err)
	}

	session, err := time.ParseDuration(req.SessionDuration)
	if err != nil {
		return engine.Config{}, fmt.Errorf("invalid session_duration: %w", err)
	}

	return engine.Config{
		Workers:           req.Workers,
		RPS:               req.RPS,
		Ramp:              ramp,
		BadAuthRate:       req.BadAuthRate,
		DupMACRate:        req.DupMACRate,
		CollisionPoolSize: req.CollisionPoolSize,
		InterimInterval:   interim,
		AccountingEnabled: req.AccountingEnabled,
		SessionDuration:   session,
		MaxInFlight:       req.MaxInFlight,
	}, nil
}

func (s *server) handleStart(w http.ResponseWriter, r *http.Request) {
	var req startRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}

	engCfg, err := req.engineConfig()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := s.eng.Start(engCfg); err != nil {
		if errors.Is(err, engine.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "started"})
}

func (s *server) handleStop(w http.ResponseWriter, _ *http.Request) {
	if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		s.log.Warn("stop response may be cut by the write timeout", "error", fmt.Errorf("lifting write deadline: %w", err))
	}
	if err := s.eng.Stop(); err != nil {
		if errors.Is(err, engine.ErrNotRunning) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
}

// handleStatus handles GET /api/simulation/status.
func (s *server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.eng.Status())
}

// handleUpdateConfig handles PUT /api/simulation/config.
func (s *server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	var req configUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}

	delta := engine.ConfigDelta{
		RPS:         req.RPS,
		BadAuthRate: req.BadAuthRate,
		DupMACRate:  req.DupMACRate,
	}

	if req.InterimInterval != nil {
		d, err := time.ParseDuration(*req.InterimInterval)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid interim_interval: "+err.Error())
			return
		}
		delta.InterimInterval = &d
	}

	if err := s.eng.UpdateConfig(delta); err != nil {
		if errors.Is(err, engine.ErrNotRunning) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, s.eng.Status())
}

func (s *server) handleMetricsSnapshot(w http.ResponseWriter, _ *http.Request) {
	rep := s.eng.Report()
	writeJSON(w, http.StatusOK, metricsResponse{
		DurationSeconds: rep.Duration.Seconds(),
		Workers:         rep.Workers,
		TargetRPS:       rep.TargetRPS,
		ActualRPS:       rep.ActualRPS,
		Sent:            rep.Sent,
		Accepted:        rep.Accepted,
		Rejected:        rep.Rejected,
		Timeout:         rep.Timeout,
		Error:           rep.Error,
		Skipped:         rep.Skipped,
		LatencyP50MS:    rep.LatencyP50MS,
		LatencyP95MS:    rep.LatencyP95MS,
		LatencyP99MS:    rep.LatencyP99MS,
		LatencyMaxMS:    rep.LatencyMaxMS,
		LatencyMeanMS:   rep.LatencyMeanMS,
	})
}

// handleLogs handles GET /api/logs — queries v_connection_log and returns a
// JSON array of subscriber events (Login OK, Login incorrect, Session start,
// IP released), newest first.
//
// Query parameters:
//
//	limit    — max rows to return (default 50, max 1000)
//	username — filter by exact username
//	event    — filter by event type ("Login OK", "Login incorrect", etc.)
//
// Without a database it answers 501.
func (s *server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeError(w, http.StatusNotImplemented, "event logs need a database; the server was started with --users-file")
		return
	}

	q := r.URL.Query()

	limit := 50
	if l := q.Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 {
			limit = min(n, 1000)
		}
	}

	username := q.Get("username")
	event := q.Get("event")

	// CAST(framed_ip AS TEXT) avoids inet→Go scan issues with the pq driver.
	const query = `
		SELECT
			event_time,
			event,
			username,
			mac,
			CAST(framed_ip AS TEXT)  AS framed_ip,
			session_id,
			session_time_s,
			input_octets,
			output_octets,
			terminate_cause
		FROM v_connection_log
		WHERE ($1 = '' OR username = $1)
		  AND ($2 = '' OR event    = $2)
		ORDER BY event_time DESC
		LIMIT $3`

	rows, err := s.db.QueryContext(r.Context(), query, username, event, limit)
	if err != nil {
		s.log.Error("log query failed", "error", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	defer rows.Close() //nolint:errcheck

	events := make([]logEvent, 0, limit)
	for rows.Next() {
		var ev logEvent
		var framedIP, sessionID, terminateCause sql.NullString
		var sessionTimeSec, inputOctets, outputOctets sql.NullInt64

		if err := rows.Scan(
			&ev.EventTime,
			&ev.Event,
			&ev.Username,
			&ev.MAC,
			&framedIP,
			&sessionID,
			&sessionTimeSec,
			&inputOctets,
			&outputOctets,
			&terminateCause,
		); err != nil {
			s.log.Error("scan log row", "error", err)
			continue
		}

		if framedIP.Valid {
			ev.FramedIP = &framedIP.String
		}
		if sessionID.Valid {
			ev.SessionID = &sessionID.String
		}
		if sessionTimeSec.Valid {
			ev.SessionTimeSec = &sessionTimeSec.Int64
		}
		if inputOctets.Valid {
			ev.InputOctets = &inputOctets.Int64
		}
		if outputOctets.Valid {
			ev.OutputOctets = &outputOctets.Int64
		}
		if terminateCause.Valid {
			ev.TerminateCause = &terminateCause.String
		}

		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		s.log.Error("log row iteration", "error", err)
		writeError(w, http.StatusInternalServerError, "row iteration failed")
		return
	}

	writeJSON(w, http.StatusOK, events)
}

// dsnHost returns the host portion of a postgres:// DSN for safe logging.
func dsnHost(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		return "<unknown>"
	}
	return u.Host
}
