// Package engine manages the worker pool lifecycle and provides runtime control
// over a running RADIUS load simulation. It is the coordination layer between
// the REST API and the per-goroutine worker send loops.
package engine

import (
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"context"

	"github.com/rdias66/radius-loadgen/internal/metrics"
	"github.com/rdias66/radius-loadgen/internal/pool"
	radiuspkg "github.com/rdias66/radius-loadgen/internal/radius"
	"github.com/rdias66/radius-loadgen/internal/worker"
)

// Sentinel errors returned by Engine methods.
var (
	// ErrAlreadyRunning is returned by Start when the engine is not stopped.
	ErrAlreadyRunning = errors.New("simulation is already running")
	// ErrNotRunning is returned by Stop and UpdateConfig when the engine is stopped.
	ErrNotRunning = errors.New("simulation is not running")
)

// State represents the engine's current lifecycle phase.
type State int

const (
	// StateStopped means no workers are active.
	StateStopped State = iota
	// StateRunning means workers are active and sending requests.
	StateRunning
	// StateStopping means Stop has been called and workers are draining.
	StateStopping
)

// String returns a human-readable name for the state, used in JSON responses.
func (s State) String() string {
	switch s {
	case StateStopped:
		return "stopped"
	case StateRunning:
		return "running"
	case StateStopping:
		return "stopping"
	default:
		return "unknown"
	}
}

// MarshalText implements encoding.TextMarshaler so State serialises as a string
// in JSON output without requiring a custom marshaller on the containing struct.
func (s State) MarshalText() ([]byte, error) {
	return []byte(s.String()), nil
}

type Config struct {
	// Workers is the number of concurrent goroutines.
	Workers int
	// RPS is the total target requests per second across all workers.
	RPS int
	// Ramp is the duration over which send rate increases from 5% to 100%.
	// Zero disables ramping (workers start at full speed immediately).
	Ramp time.Duration
	// BadAuthRate is the fraction of requests sent with a wrong password (0–1).
	BadAuthRate float64
	// DupMACRate is the fraction of requests that reuse a collision MAC (0–1).
	DupMACRate        float64
	CollisionPoolSize int
	// InterimInterval is the period between Interim-Update packets per session.
	// Zero means no interim updates are sent (only Start and Stop).
	InterimInterval time.Duration
	// AccountingEnabled controls whether accounting sessions are simulated.
	AccountingEnabled bool
	SessionDuration   time.Duration
	MaxInFlight       int
}

// ConfigDelta carries a partial configuration update for Engine.UpdateConfig.
// Only non-nil fields are applied; nil fields leave the current value unchanged.
type ConfigDelta struct {
	// RPS, if non-nil, replaces the total target RPS.
	RPS *int
	// BadAuthRate, if non-nil, replaces the bad-auth fraction.
	BadAuthRate *float64
	// DupMACRate, if non-nil, replaces the duplicate-MAC fraction.
	DupMACRate *float64
	// InterimInterval, if non-nil, replaces the interim update interval.
	// Only affects sessions started after the update.
	InterimInterval *time.Duration
}

// Status is a point-in-time snapshot of the engine's state returned by
// Engine.Status. It is safe to read without holding any lock.
type Status struct {
	// State is the current lifecycle phase.
	State State `json:"state"`
	// Workers is the number of active worker goroutines (0 when stopped).
	Workers int `json:"workers"`
	// RPS is the current total target RPS (0 when stopped).
	RPS int `json:"rps"`
	// BadAuthRate is the current bad-auth fraction.
	BadAuthRate float64 `json:"bad_auth_rate"`
	// DupMACRate is the current duplicate-MAC fraction.
	DupMACRate float64 `json:"dup_mac_rate"`
	// InterimInterval is the current interim update interval as a duration string.
	InterimInterval string `json:"interim_interval"`
}

// Engine manages the worker pool lifecycle and exposes runtime control methods.
// Construct with New; the engine starts in StateStopped.
// All exported methods are safe to call from multiple goroutines concurrently.
type Engine struct {
	mu      sync.Mutex
	state   State
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	cfg     *Config // protected by mu; nil when stopped
	drained chan struct{}

	// hotCfg is the live config shared with all running workers via pointer.
	// Workers atomically load a fresh copy on every request cycle.
	hotCfg atomic.Pointer[worker.HotConfig]

	recorder atomic.Pointer[metrics.AtomicRecorder]

	// immutable after construction
	sender   radiuspkg.Sender
	userPool pool.UserPool
	nasPool  pool.NASPool
	log      *slog.Logger
}

// New returns an Engine wired to the given dependencies.
// The engine starts in StateStopped; call Start to begin a simulation.
func New(
	sender radiuspkg.Sender,
	userPool pool.UserPool,
	nasPool pool.NASPool,
	log *slog.Logger,
) *Engine {
	return &Engine{
		sender:   sender,
		userPool: userPool,
		nasPool:  nasPool,
		log:      log,
	}
}

func (e *Engine) Start(cfg Config) error {
	if err := validateConfig(cfg); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if e.state != StateStopped {
		return fmt.Errorf("start: %w", ErrAlreadyRunning)
	}

	ctx, cancel := context.WithCancel(context.Background())

	rec := metrics.NewAtomicRecorder(cfg.Workers, cfg.RPS)
	e.recorder.Store(rec)
	e.cfg = &cfg
	e.cancel = cancel
	e.state = StateRunning

	rpsPerWorker := float64(cfg.RPS) / float64(cfg.Workers)

	collisionMACs := worker.GenerateCollisionPool(cfg.CollisionPoolSize)

	e.hotCfg.Store(&worker.HotConfig{
		RPSPerWorker:    rpsPerWorker,
		BadAuthRate:     cfg.BadAuthRate,
		DupMACRate:      cfg.DupMACRate,
		CollisionMACs:   collisionMACs,
		InterimInterval: cfg.InterimInterval,
	})

	limits := worker.NewLimits(cfg.MaxInFlight)
	for i := 0; i < cfg.Workers; i++ {
		e.wg.Add(1)
		w := worker.New(worker.Config{
			ID:                i + 1,
			Sender:            e.sender,
			UserPool:          e.userPool,
			NASPool:           e.nasPool,
			Recorder:          rec,
			RPSPerWorker:      rpsPerWorker,
			Ramp:              cfg.Ramp,
			AccountingEnabled: cfg.AccountingEnabled,
			InterimInterval:   cfg.InterimInterval,
			BadAuthRate:       cfg.BadAuthRate,
			DupMACRate:        cfg.DupMACRate,
			CollisionMACs:     collisionMACs,
			HotCfg:            &e.hotCfg,
			SessionDuration:   cfg.SessionDuration,
			Limits:            limits,
		}, e.log)
		go func() {
			defer e.wg.Done()
			w.Run(ctx)
		}()
	}

	e.log.Info("engine started",
		"workers", cfg.Workers,
		"target_rps", cfg.RPS,
		"ramp", cfg.Ramp,
		"bad_auth_rate", cfg.BadAuthRate,
		"dup_mac_rate", cfg.DupMACRate,
	)
	return nil
}

func (e *Engine) Stop() error {
	e.mu.Lock()
	if e.state != StateRunning {
		e.mu.Unlock()
		return fmt.Errorf("stop: %w", ErrNotRunning)
	}
	// Transition to StateStopping to block concurrent Stop or Start calls
	// while workers are draining.
	e.state = StateStopping
	drained := make(chan struct{})
	e.drained = drained
	defer close(drained)
	cancel := e.cancel
	e.cancel = nil
	e.mu.Unlock()

	e.recorder.Load().StopClock()
	cancel()
	e.wg.Wait()

	e.mu.Lock()
	e.state = StateStopped
	e.cfg = nil
	e.mu.Unlock()

	e.log.Info("engine stopped")
	return nil
}

func (e *Engine) AwaitDrain() {
	e.mu.Lock()
	drained := e.drained
	e.mu.Unlock()
	if drained != nil {
		<-drained
	}
}

func (e *Engine) UpdateConfig(delta ConfigDelta) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.state != StateRunning {
		return fmt.Errorf("update config: %w", ErrNotRunning)
	}

	next := delta.applyTo(*e.cfg)
	if err := validateConfig(next); err != nil {
		return fmt.Errorf("update config: %w", err)
	}

	hot := *e.hotCfg.Load()
	hot.RPSPerWorker = float64(next.RPS) / float64(next.Workers)
	hot.BadAuthRate = next.BadAuthRate
	hot.DupMACRate = next.DupMACRate
	hot.InterimInterval = next.InterimInterval

	e.cfg = &next
	e.recorder.Load().SetTargetRPS(next.RPS)
	e.hotCfg.Store(&hot)

	e.log.Info("config updated",
		"rps", next.RPS,
		"bad_auth_rate", next.BadAuthRate,
		"dup_mac_rate", next.DupMACRate,
		"interim_interval", next.InterimInterval,
	)
	return nil
}

func (d ConfigDelta) applyTo(cfg Config) Config {
	if d.RPS != nil {
		cfg.RPS = *d.RPS
	}
	if d.BadAuthRate != nil {
		cfg.BadAuthRate = *d.BadAuthRate
	}
	if d.DupMACRate != nil {
		cfg.DupMACRate = *d.DupMACRate
	}
	if d.InterimInterval != nil {
		cfg.InterimInterval = *d.InterimInterval
	}
	return cfg
}

func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()

	s := Status{State: e.state, InterimInterval: time.Duration(0).String()}
	if e.cfg != nil {
		s.Workers = e.cfg.Workers
		s.RPS = e.cfg.RPS
		s.BadAuthRate = e.cfg.BadAuthRate
		s.DupMACRate = e.cfg.DupMACRate
		s.InterimInterval = e.cfg.InterimInterval.String()
	}
	return s
}

// Report returns a live metrics snapshot from the active recorder.
// Returns a zero Report if the engine has never been started.
func (e *Engine) Report() metrics.Report {
	if rec := e.recorder.Load(); rec != nil {
		return rec.Report()
	}
	return metrics.Report{}
}

func validateConfig(cfg Config) error {
	switch {
	case cfg.Workers <= 0:
		return fmt.Errorf("engine config: workers must be positive, got %d", cfg.Workers)
	case cfg.RPS <= 0:
		return fmt.Errorf("engine config: rps must be positive, got %d", cfg.RPS)
	case cfg.Ramp < 0:
		return fmt.Errorf("engine config: ramp must not be negative, got %v", cfg.Ramp)
	case !(cfg.BadAuthRate >= 0 && cfg.BadAuthRate <= 1):
		return fmt.Errorf("engine config: bad_auth_rate must be in [0,1], got %v", cfg.BadAuthRate)
	case !(cfg.DupMACRate >= 0 && cfg.DupMACRate <= 1):
		return fmt.Errorf("engine config: dup_mac_rate must be in [0,1], got %v", cfg.DupMACRate)
	case cfg.CollisionPoolSize < 0 || cfg.CollisionPoolSize > worker.MaxCollisionPoolSize:
		return fmt.Errorf("engine config: collision_pool_size must be in [0,%d], got %d",
			worker.MaxCollisionPoolSize, cfg.CollisionPoolSize)
	case cfg.InterimInterval < 0:
		return fmt.Errorf("engine config: interim_interval must not be negative, got %v", cfg.InterimInterval)
	case cfg.SessionDuration < 0:
		return fmt.Errorf("engine config: session_duration must not be negative, got %v", cfg.SessionDuration)
	case cfg.MaxInFlight < 0:
		return fmt.Errorf("engine config: max_in_flight must not be negative, got %d", cfg.MaxInFlight)
	}
	return nil
}
