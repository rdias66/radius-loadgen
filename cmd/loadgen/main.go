// Command loadgen is the NAS simulator and RADIUS load generator entry point.
// It starts N worker goroutines each sending Access-Request packets to a
// FreeRADIUS server at a configurable target RPS with an optional ramp-up
// period, then prints a summary on SIGINT or after --duration expires.
//
// Usage:
//
//	loadgen --host freeradius --secret localtesting123 --seed-dsn "postgres://..." --workers 20 --rps 500
//	loadgen --host freeradius --duration 60s --ramp 10s --nas-pool "10.0.0.1,10.0.0.2"
//
//	loadgen --host radius.example.net --users-file users.csv --rps 50 --duration 60s
//
// Users come from a CSV file (--users-file) or from a PostgreSQL radcheck table.
// The SEED_DSN environment variable is used when neither --seed-dsn nor
// --users-file is supplied.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "github.com/lib/pq"

	"github.com/rdias66/radius-loadgen/internal/logger"
	"github.com/rdias66/radius-loadgen/internal/metrics"
	"github.com/rdias66/radius-loadgen/internal/nas"
	"github.com/rdias66/radius-loadgen/internal/pool"
	radiuspkg "github.com/rdias66/radius-loadgen/internal/radius"
	"github.com/rdias66/radius-loadgen/internal/radiusflags"
	"github.com/rdias66/radius-loadgen/internal/worker"
)

// loadgenConfig holds the validated CLI flags for this command.
type loadgenConfig struct {
	host     string
	port     int
	acctPort int
	secret   string

	workers         int
	rps             int
	duration        time.Duration
	ramp            time.Duration
	interimInterval time.Duration
	sessionDuration time.Duration
	maxInFlight     int

	users   radiusflags.UserSource
	nasPool string // comma-separated IPs, parsed in run()

	badAuthRate       float64
	dupMACRate        float64
	collisionPoolSize int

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

	// Optional hard deadline: cancel after --duration if non-zero.
	if cfg.duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cfg.duration)
		defer cancel()
	}

	if err := run(ctx, cfg, log); err != nil {
		log.Error("loadgen failed", "error", err)
		os.Exit(1)
	}
}

func parseFlags() loadgenConfig {
	var cfg loadgenConfig

	radiusflags.Register(flag.CommandLine, &cfg.host, &cfg.secret, os.Getenv)
	flag.IntVar(&cfg.port, "port", 1812,
		"RADIUS authentication port")
	flag.IntVar(&cfg.acctPort, "acct-port", 1813,
		"RADIUS accounting port")

	flag.IntVar(&cfg.workers, "workers", 10,
		"number of concurrent worker goroutines")
	flag.IntVar(&cfg.rps, "rps", 100,
		"target requests per second across all workers")
	flag.DurationVar(&cfg.duration, "duration", 0,
		"run duration; 0 means run until SIGINT")
	flag.DurationVar(&cfg.ramp, "ramp", 30*time.Second,
		"ramp-up period over which send rate increases from 5% to 100% of --rps")
	flag.DurationVar(&cfg.interimInterval, "interim-interval", 60*time.Second,
		"period between Accounting Interim-Update packets per session; 0 disables interim updates")

	flag.DurationVar(&cfg.sessionDuration, "session-duration", time.Minute,
		"how long each session stays open before Accounting Stop; 0 keeps it open until shutdown")
	flag.IntVar(&cfg.maxInFlight, "max-in-flight", worker.DefaultMaxInFlight,
		"maximum Access-Requests awaiting a reply; requests due above it are skipped; 0 means 1000")

	cfg.users.Register(flag.CommandLine, os.Getenv)
	flag.StringVar(&cfg.nasPool, "nas-pool", "127.0.0.1",
		"comma-separated NAS IP addresses cycled across requests to simulate many NAS devices")

	flag.Float64Var(&cfg.badAuthRate, "bad-auth-rate", 0.0,
		"fraction of Access-Requests sent with a wrong password (0.0–1.0); 0.05 = 5% reject rate")
	flag.Float64Var(&cfg.dupMACRate, "dup-mac-rate", 0.0,
		"fraction of Access-Requests that reuse a collision MAC (0.0–1.0); 0.05 = 5% duplicate-MAC rate")
	flag.IntVar(&cfg.collisionPoolSize, "collision-pool-size", worker.DefaultCollisionPoolSize,
		"number of shared MAC addresses in the collision pool used by --dup-mac-rate")

	flag.StringVar(&cfg.logLevel, "log-level", "info",
		"log level: debug|info|warn|error")
	flag.StringVar(&cfg.logFormat, "log-format", "text",
		"log format: text|json")

	flag.Parse()
	return cfg
}

// run is the testable core of the loadgen command. It validates config, loads
// the user pool, starts workers, and blocks until the context is cancelled.
func run(ctx context.Context, cfg loadgenConfig, log *slog.Logger) error {
	if err := validateConfig(cfg); err != nil {
		return err
	}

	// Parse NAS IP pool from the comma-separated flag value.
	rawIPs := strings.Split(cfg.nasPool, ",")
	for i, s := range rawIPs {
		rawIPs[i] = strings.TrimSpace(s)
	}
	nasPool, err := nas.NewPool(rawIPs)
	if err != nil {
		return fmt.Errorf("nas pool: %w", err)
	}

	users, err := loadUsers(ctx, cfg.users, log)
	if err != nil {
		return err
	}
	userPool, err := pool.NewRoundRobinUserPool(users)
	if err != nil {
		return fmt.Errorf("build user pool: %w", err)
	}
	log.Info("user pool ready", "count", userPool.Len(), "nas_ips", nasPool.Len())

	// Build the shared sender (one UDP client shared across all workers).
	sender := radiuspkg.NewClient(
		cfg.host, cfg.port, cfg.acctPort, cfg.secret,
		5*time.Second, // per-request timeout
	)

	// Generate collision pool once; passed read-only to all workers.
	var collisionMACs []string
	if cfg.dupMACRate > 0 {
		collisionMACs = worker.GenerateCollisionPool(cfg.collisionPoolSize)
		log.Info("collision pool ready", "size", len(collisionMACs))
	}

	recorder := metrics.NewAtomicRecorder(cfg.workers, cfg.rps)
	rpsPerWorker := float64(cfg.rps) / float64(cfg.workers)

	limits := worker.NewLimits(cfg.maxInFlight)

	// Start workers.
	var wg sync.WaitGroup
	for i := 0; i < cfg.workers; i++ {
		wg.Add(1)
		w := worker.New(worker.Config{
			ID:                i + 1,
			Sender:            sender,
			UserPool:          userPool,
			NASPool:           nasPool,
			Recorder:          recorder,
			RPSPerWorker:      rpsPerWorker,
			Ramp:              cfg.ramp,
			AccountingEnabled: true,
			InterimInterval:   cfg.interimInterval,
			BadAuthRate:       cfg.badAuthRate,
			DupMACRate:        cfg.dupMACRate,
			CollisionMACs:     collisionMACs,
			SessionDuration:   cfg.sessionDuration,
			Limits:            limits,
		}, log)
		go func() {
			defer wg.Done()
			w.Run(ctx)
		}()
	}

	log.Info("loadgen running",
		"workers", cfg.workers,
		"target_rps", cfg.rps,
		"ramp", cfg.ramp,
		"duration", cfg.duration,
	)

	// Block until SIGINT, SIGTERM, or --duration expires.
	<-ctx.Done()
	recorder.StopClock()
	log.Info("shutdown signal received, draining workers")

	wg.Wait()
	printReport(os.Stdout, recorder.Report())
	return nil
}

func loadUsers(ctx context.Context, source radiusflags.UserSource, log *slog.Logger) ([]pool.User, error) {
	if source.File != "" {
		log.Info("reading users", "file", source.File)
		users, err := pool.LoadUsersFromFile(source.File)
		if err != nil {
			return nil, fmt.Errorf("load users: %w", err)
		}
		return users, nil
	}

	log.Info("connecting to postgres", "host", dsnHost(source.DSN))
	db, err := sql.Open("postgres", source.DSN)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	defer db.Close() //nolint:errcheck

	pingCtx, pingCancel := context.WithTimeout(ctx, 5*time.Second)
	defer pingCancel()
	if err := db.PingContext(pingCtx); err != nil {
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	loadCtx, loadCancel := context.WithTimeout(ctx, 30*time.Second)
	defer loadCancel()
	users, err := pool.LoadUsersFromDB(loadCtx, db)
	if err != nil {
		return nil, fmt.Errorf("load users: %w", err)
	}
	return users, nil
}

func validateConfig(cfg loadgenConfig) error {
	switch {
	case cfg.host == "":
		return fmt.Errorf("config host: must not be empty")
	case cfg.secret == "":
		return fmt.Errorf("config secret: must not be empty")
	case cfg.workers <= 0:
		return fmt.Errorf("config workers: must be positive")
	case cfg.rps <= 0:
		return fmt.Errorf("config rps: must be positive")
	case cfg.duration < 0:
		return fmt.Errorf("config duration: must not be negative")
	case cfg.ramp < 0:
		return fmt.Errorf("config ramp: must not be negative")
	case cfg.interimInterval < 0:
		return fmt.Errorf("config interim-interval: must not be negative")
	case !(cfg.badAuthRate >= 0 && cfg.badAuthRate <= 1):
		return fmt.Errorf("config bad-auth-rate: must be in [0,1]")
	case !(cfg.dupMACRate >= 0 && cfg.dupMACRate <= 1):
		return fmt.Errorf("config dup-mac-rate: must be in [0,1]")
	case cfg.collisionPoolSize < 0 || cfg.collisionPoolSize > worker.MaxCollisionPoolSize:
		return fmt.Errorf("config collision-pool-size: must be in [0,%d]", worker.MaxCollisionPoolSize)
	case cfg.sessionDuration < 0:
		return fmt.Errorf("config session-duration: must not be negative")
	case cfg.maxInFlight < 0:
		return fmt.Errorf("config max-in-flight: must not be negative")
	}
	if err := cfg.users.Validate(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return nil
}

func printReport(out io.Writer, r metrics.Report) {
	pct := func(n, total int64) string {
		if total == 0 {
			return "0.0%"
		}
		return fmt.Sprintf("%.1f%%", float64(n)/float64(total)*100)
	}

	fmt.Fprintln(out)
	fmt.Fprintln(out, "=== radius-loadgen results ===")
	fmt.Fprintf(out, "duration:     %.1fs\n", r.Duration.Seconds())
	fmt.Fprintf(out, "workers:      %d\n", r.Workers)
	fmt.Fprintf(out, "target RPS:   %d\n", r.TargetRPS)
	fmt.Fprintf(out, "actual RPS:   %.1f\n", r.ActualRPS)
	fmt.Fprintln(out)
	fmt.Fprintf(out, "sent:         %d\n", r.Sent)
	fmt.Fprintf(out, "accepted:     %d  (%s)\n", r.Accepted, pct(r.Accepted, r.Sent))
	fmt.Fprintf(out, "rejected:     %d  (%s)\n", r.Rejected, pct(r.Rejected, r.Sent))
	fmt.Fprintf(out, "timeout:      %d  (%s)\n", r.Timeout, pct(r.Timeout, r.Sent))
	fmt.Fprintf(out, "error:        %d  (%s)\n", r.Error, pct(r.Error, r.Sent))
	fmt.Fprintf(out, "skipped:      %d  (in-flight cap)\n", r.Skipped)
	fmt.Fprintln(out)
	fmt.Fprintln(out, "latency (ms), accepted and rejected only; timeouts and errors are not measured:")
	fmt.Fprintf(out, "  p50:        %.2f\n", r.LatencyP50MS)
	fmt.Fprintf(out, "  p95:        %.2f\n", r.LatencyP95MS)
	fmt.Fprintf(out, "  p99:        %.2f\n", r.LatencyP99MS)
	fmt.Fprintf(out, "  max:        %.2f\n", r.LatencyMaxMS)
	fmt.Fprintf(out, "  mean:       %.2f\n", r.LatencyMeanMS)
}

// dsnHost returns the host portion of a postgres:// DSN for safe logging.
// Returns "<unknown>" if the DSN cannot be parsed.
func dsnHost(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		return "<unknown>"
	}
	return u.Host
}
