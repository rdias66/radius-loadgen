// Command seed bulk-inserts synthetic test subscribers into the PostgreSQL
// radcheck table used by FreeRADIUS. It is idempotent: re-running with the
// same flags is safe (duplicate rows are silently skipped).
//
// Usage:
//
//	seed --dsn "postgres://..." --count 1000
//	seed --dry-run --count 500 --prefix staging
//
// The SEED_DSN environment variable is used when --dsn is not supplied.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/lib/pq"

	"github.com/rdias66/radius-loadgen/internal/logger"
	"github.com/rdias66/radius-loadgen/internal/radiusflags"
)

// seedConfig holds the validated CLI flags for this command.
type seedConfig struct {
	dsn      string
	count    int
	prefix   string
	password string
	dryRun   bool
}

func main() {
	cfg := parseFlags()

	// Structured logs go to stderr; --dry-run SQL goes to stdout.
	log, err := logger.New(os.Stderr, "info", "text")
	if err != nil {
		fmt.Fprintf(os.Stderr, "init logger: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, cfg, log); err != nil {
		log.Error("seed failed", "error", err)
		os.Exit(1)
	}
}

func parseFlags() seedConfig {
	var cfg seedConfig

	radiusflags.RegisterSeedDSN(flag.CommandLine, "dsn", &cfg.dsn, os.Getenv)
	flag.IntVar(&cfg.count, "count", 100,
		"number of test subscribers to insert")
	flag.StringVar(&cfg.prefix, "prefix", "loaduser",
		"username prefix; rows are named <prefix>0001 … <prefix>N")
	flag.StringVar(&cfg.password, "password", "testpass",
		"Cleartext-Password value written for every seeded subscriber")
	flag.BoolVar(&cfg.dryRun, "dry-run", false,
		"print the SQL that would execute, then exit without writing")

	flag.Parse()
	return cfg
}

const insertSQL = `INSERT INTO radcheck (username, attribute, op, value)
SELECT
    $1 || lpad(i::text, greatest(4, length(i::text)), '0'),
    'Cleartext-Password',
    ':=',
    $2
FROM generate_series(1, $3::int) AS s(i)
WHERE NOT EXISTS (
    SELECT 1 FROM radcheck r
    WHERE r.username = $1 || lpad(i::text, greatest(4, length(i::text)), '0')
      AND r.attribute = 'Cleartext-Password'
)`

// run validates the config, optionally prints the SQL (dry-run), and executes
// the bulk INSERT. It is the testable core of the seed command.
func run(ctx context.Context, cfg seedConfig, log *slog.Logger) error {
	if err := validateConfig(cfg); err != nil {
		return err
	}

	if cfg.dryRun {
		fmt.Println("-- dry run: no rows will be written")
		fmt.Printf("-- prefix=%q  count=%d  password=%q\n",
			cfg.prefix, cfg.count, cfg.password)
		fmt.Printf("-- $1=%q  $2=%q  $3=%d\n\n",
			cfg.prefix, cfg.password, cfg.count)
		fmt.Println(insertSQL)
		return nil
	}

	log.Info("connecting to postgres", "host", dsnHost(cfg.dsn))

	db, err := sql.Open("postgres", cfg.dsn)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer db.Close() //nolint:errcheck // close error on a seed tool is not actionable

	// Fail fast if the DSN is wrong or the server is unreachable.
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		return fmt.Errorf("ping postgres: %w", err)
	}

	log.Info("seeding radcheck", "count", cfg.count, "prefix", cfg.prefix)

	start := time.Now()
	res, err := db.ExecContext(ctx, insertSQL, cfg.prefix, cfg.password, cfg.count)
	if err != nil {
		return fmt.Errorf("exec seed: %w", err)
	}

	inserted, _ := res.RowsAffected() //nolint:errcheck // lib/pq always returns nil here
	log.Info("seed complete",
		"inserted", inserted,
		"requested", cfg.count,
		"skipped", int64(cfg.count)-inserted,
		"elapsed_ms", time.Since(start).Milliseconds(),
	)
	return nil
}

// validateConfig returns a descriptive error if any required field is missing
// or invalid. Error strings are lowercase with no trailing punctuation.
// DSN is only required when not in dry-run mode.
func validateConfig(cfg seedConfig) error {
	switch {
	case !cfg.dryRun && cfg.dsn == "":
		return fmt.Errorf("config dsn: must not be empty (set --dsn or SEED_DSN)")
	case cfg.count <= 0:
		return fmt.Errorf("config count: must be positive")
	case cfg.prefix == "":
		return fmt.Errorf("config prefix: must not be empty")
	case cfg.password == "":
		return fmt.Errorf("config password: must not be empty")
	}
	return nil
}

// dsnHost returns the host portion of a postgres:// DSN for safe logging.
// It never includes credentials. Returns "<unknown>" if the DSN cannot be
// parsed as a URL (e.g., keyword-value format).
func dsnHost(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		return "<unknown>"
	}
	return u.Host
}
