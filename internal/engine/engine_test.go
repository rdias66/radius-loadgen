package engine_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rdias66/radius-loadgen/internal/engine"
	"github.com/rdias66/radius-loadgen/internal/pool"
	radiuspkg "github.com/rdias66/radius-loadgen/internal/radius"
)

type users struct{}

func (users) Next() pool.User { return pool.User{Username: "u", Password: "p"} }
func (users) Len() int        { return 1 }

type nases struct{}

func (nases) Next() net.IP { return net.IPv4(10, 0, 0, 1) }
func (nases) Len() int     { return 1 }

type slowSender struct {
	mu            sync.Mutex
	inFlight, max int
	stops         int
}

func (s *slowSender) SendAuth(context.Context, radiuspkg.AuthRequest) (radiuspkg.AuthResult, error) {
	s.mu.Lock()
	s.inFlight++
	s.max = max(s.max, s.inFlight)
	s.mu.Unlock()
	time.Sleep(time.Second)
	s.mu.Lock()
	s.inFlight--
	s.mu.Unlock()
	return radiuspkg.AuthResult{Code: radiuspkg.AuthAccepted, FramedIP: net.IPv4(100, 64, 0, 1)}, nil
}

func (s *slowSender) SendAcct(_ context.Context, req radiuspkg.AcctRequest) error {
	if req.StatusType == radiuspkg.AcctStop {
		s.mu.Lock()
		s.stops++
		s.mu.Unlock()
	}
	return nil
}

func (s *slowSender) stopCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stops
}

func newEngine(s radiuspkg.Sender) *engine.Engine {
	return engine.New(s, users{}, nases{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestRunSettingsReachTheWorkers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &slowSender{}
		e := newEngine(s)
		err := e.Start(engine.Config{
			Workers:           4,
			RPS:               40,
			MaxInFlight:       2,
			SessionDuration:   5 * time.Second,
			AccountingEnabled: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)

		if s.stopCount() == 0 {
			t.Error("no session expired while running")
		}
		if err := e.Stop(); err != nil {
			t.Fatal(err)
		}
		if s.max != 2 {
			t.Errorf("max in flight across workers = %d, want 2", s.max)
		}
		if e.Report().Skipped == 0 {
			t.Error("skipped = 0, want requests skipped by the cap")
		}
	})
}

func TestReportExcludesDrainTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEngine(&slowSender{})
		if err := e.Start(engine.Config{Workers: 1, RPS: 10}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10*time.Second + time.Millisecond)
		if err := e.Stop(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)

		r := e.Report()
		if r.Duration != 10*time.Second+time.Millisecond {
			t.Errorf("duration = %v, want 10.001s", r.Duration)
		}
		if r.Sent != 100 {
			t.Errorf("sent = %d, want 100", r.Sent)
		}
	})
}

type authLog struct {
	mu       sync.Mutex
	requests []radiuspkg.AuthRequest
}

func (a *authLog) SendAuth(_ context.Context, req radiuspkg.AuthRequest) (radiuspkg.AuthResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requests = append(a.requests, req)
	return radiuspkg.AuthResult{Code: radiuspkg.AuthRejected}, nil
}

func (a *authLog) SendAcct(context.Context, radiuspkg.AcctRequest) error { return nil }

func (a *authLog) take() []radiuspkg.AuthRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	got := a.requests
	a.requests = nil
	return got
}

func distinctMACs(requests []radiuspkg.AuthRequest) int {
	macs := map[string]bool{}
	for _, r := range requests {
		macs[r.CallingStationID] = true
	}
	return len(macs)
}

func validConfig() engine.Config {
	return engine.Config{Workers: 1, RPS: 10, InterimInterval: time.Minute}
}

func ptr[T any](v T) *T { return &v }

func TestStartRejectsInvalidSettings(t *testing.T) {
	tests := []struct {
		name   string
		change func(*engine.Config)
	}{
		{"workers", func(c *engine.Config) { c.Workers = 0 }},
		{"rps", func(c *engine.Config) { c.RPS = 0 }},
		{"ramp", func(c *engine.Config) { c.Ramp = -time.Second }},
		{"interim interval", func(c *engine.Config) { c.InterimInterval = -time.Second }},
		{"session duration", func(c *engine.Config) { c.SessionDuration = -time.Second }},
		{"max in flight", func(c *engine.Config) { c.MaxInFlight = -1 }},
		{"bad auth rate above one", func(c *engine.Config) { c.BadAuthRate = 1.1 }},
		{"bad auth rate not a number", func(c *engine.Config) { c.BadAuthRate = math.NaN() }},
		{"dup mac rate below zero", func(c *engine.Config) { c.DupMACRate = -0.1 }},
		{"dup mac rate not a number", func(c *engine.Config) { c.DupMACRate = math.NaN() }},
		{"negative collision pool", func(c *engine.Config) { c.CollisionPoolSize = -1 }},
		{"huge collision pool", func(c *engine.Config) { c.CollisionPoolSize = 1 << 40 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEngine(&authLog{})
			cfg := validConfig()
			tt.change(&cfg)
			if err := e.Start(cfg); err == nil {
				t.Error("start accepted an invalid value")
				_ = e.Stop()
			}
			if got := e.Status().State; got != engine.StateStopped {
				t.Errorf("state = %v, want stopped", got)
			}
		})
	}
}

func TestLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &authLog{}
		e := newEngine(s)
		stopped := engine.Status{State: engine.StateStopped, InterimInterval: "0s"}

		if got := e.Status(); got != stopped {
			t.Errorf("status before start = %+v", got)
		}
		if err := e.Stop(); !errors.Is(err, engine.ErrNotRunning) {
			t.Errorf("stop before start = %v, want ErrNotRunning", err)
		}
		if err := e.UpdateConfig(engine.ConfigDelta{}); !errors.Is(err, engine.ErrNotRunning) {
			t.Errorf("update before start = %v, want ErrNotRunning", err)
		}

		if err := e.Start(validConfig()); err != nil {
			t.Fatal(err)
		}
		if err := e.Start(validConfig()); !errors.Is(err, engine.ErrAlreadyRunning) {
			t.Errorf("second start = %v, want ErrAlreadyRunning", err)
		}
		time.Sleep(time.Second + time.Millisecond)
		if err := e.Stop(); err != nil {
			t.Fatal(err)
		}
		if got := e.Status(); got != stopped {
			t.Errorf("status after stop = %+v", got)
		}
		s.take()
		time.Sleep(time.Second)
		if n := len(s.take()); n != 0 {
			t.Errorf("%d requests sent after stop", n)
		}

		if err := e.Start(engine.Config{Workers: 2, RPS: 20}); err != nil {
			t.Fatalf("restart: %v", err)
		}
		if got := e.Status(); got.State != engine.StateRunning || got.Workers != 2 || got.RPS != 20 {
			t.Errorf("status after restart = %+v", got)
		}
		time.Sleep(time.Second + time.Millisecond)
		if err := e.Stop(); err != nil {
			t.Fatal(err)
		}
		if sent := e.Report().Sent; sent != int64(len(s.take())) || sent < 19 || sent > 21 {
			t.Errorf("sent after restart = %d, want the second run only", sent)
		}
	})
}

func TestUpdateReachesStatusWorkersAndReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &authLog{}
		e := newEngine(s)
		if err := e.Start(validConfig()); err != nil {
			t.Fatal(err)
		}
		err := e.UpdateConfig(engine.ConfigDelta{
			RPS:             ptr(100),
			BadAuthRate:     ptr(1.0),
			InterimInterval: ptr(time.Duration(0)),
		})
		if err != nil {
			t.Fatal(err)
		}
		want := engine.Status{State: engine.StateRunning, Workers: 1, RPS: 100, BadAuthRate: 1, InterimInterval: "0s"}
		if got := e.Status(); got != want {
			t.Errorf("status = %+v, want %+v", got, want)
		}
		time.Sleep(time.Second)
		s.take()
		time.Sleep(time.Second)
		requests := s.take()
		if n := len(requests); n < 99 || n > 101 {
			t.Errorf("%d requests in one second, want 100", n)
		}
		for _, r := range requests {
			if r.Password == "p" {
				t.Fatal("request sent with the good password at bad_auth_rate 1")
			}
		}
		if err := e.Stop(); err != nil {
			t.Fatal(err)
		}
		if got := e.Report().TargetRPS; got != 100 {
			t.Errorf("target rps = %d, want 100", got)
		}
	})
}

func TestRejectedUpdateChangesNothing(t *testing.T) {
	tests := []struct {
		name  string
		delta engine.ConfigDelta
	}{
		{"bad rps", engine.ConfigDelta{BadAuthRate: ptr(1.0), RPS: ptr(0)}},
		{"bad auth rate", engine.ConfigDelta{RPS: ptr(100), BadAuthRate: ptr(2.0)}},
		{"bad dup rate", engine.ConfigDelta{RPS: ptr(100), BadAuthRate: ptr(1.0), DupMACRate: ptr(-1.0)}},
		{"not a number", engine.ConfigDelta{RPS: ptr(100), DupMACRate: ptr(math.NaN())}},
		{"negative interim", engine.ConfigDelta{RPS: ptr(100), BadAuthRate: ptr(1.0), InterimInterval: ptr(-time.Second)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &authLog{}
				e := newEngine(s)
				if err := e.Start(validConfig()); err != nil {
					t.Fatal(err)
				}
				before := e.Status()
				err := e.UpdateConfig(tt.delta)
				if err == nil || errors.Is(err, engine.ErrNotRunning) {
					t.Errorf("update error = %v, want a validation error", err)
				}
				if got := e.Status(); got != before {
					t.Errorf("status = %+v, want %+v", got, before)
				}
				time.Sleep(2*time.Second + time.Millisecond)
				requests := s.take()
				if n := len(requests); n < 19 || n > 21 {
					t.Errorf("%d requests in two seconds, want 20", n)
				}
				for _, r := range requests {
					if r.Password != "p" {
						t.Fatal("request sent with a wrong password")
					}
				}
				if err := e.Stop(); err != nil {
					t.Fatal(err)
				}
				if got := e.Report().TargetRPS; got != 10 {
					t.Errorf("target rps = %d, want 10", got)
				}
			})
		})
	}
}

func TestDupMACRateTurnedOnMidRun(t *testing.T) {
	for _, tt := range []struct{ configured, pool int }{{0, 20}, {3, 3}} {
		t.Run(fmt.Sprint("collision pool size ", tt.configured), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &authLog{}
				e := newEngine(s)
				if err := e.Start(engine.Config{Workers: 1, RPS: 100, CollisionPoolSize: tt.configured}); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Second + time.Millisecond)
				if requests := s.take(); distinctMACs(requests) != len(requests) {
					t.Fatal("repeated MACs at dup_mac_rate 0")
				}
				if err := e.UpdateConfig(engine.ConfigDelta{DupMACRate: ptr(1.0)}); err != nil {
					t.Fatal(err)
				}
				time.Sleep(2 * time.Second)
				requests := s.take()
				if n := distinctMACs(requests); n > tt.pool || n >= len(requests) {
					t.Errorf("%d distinct MACs in %d requests, want repeats from a pool of %d", n, len(requests), tt.pool)
				}
				if err := e.Stop(); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}
