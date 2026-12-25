package worker_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rdias66/radius-loadgen/internal/metrics"
	"github.com/rdias66/radius-loadgen/internal/pool"
	radiuspkg "github.com/rdias66/radius-loadgen/internal/radius"
	"github.com/rdias66/radius-loadgen/internal/testutil"
	"github.com/rdias66/radius-loadgen/internal/worker"
	layehradius "layeh.com/radius"
)

type users struct{}

func (users) Next() pool.User { return pool.User{Username: "u", Password: "p"} }
func (users) Len() int        { return 1 }

type nases struct{}

func (nases) Next() net.IP { return net.IPv4(10, 0, 0, 1) }
func (nases) Len() int     { return 1 }

type acct struct {
	req radiuspkg.AcctRequest
	at  time.Duration
}

type fakeSender struct {
	authDelay time.Duration
	stopDelay time.Duration
	result    func(n int) (radiuspkg.AuthResult, error)

	mu          sync.Mutex
	born        time.Time
	auths       int
	inFlight    int
	maxInFlight int
	stopping    int
	maxStopping int
	expired     int
	accts       []acct
}

func newFakeSender() *fakeSender { return &fakeSender{born: time.Now()} }

func wait(ctx context.Context, d time.Duration) error {
	if d == 0 {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (f *fakeSender) SendAuth(ctx context.Context, _ radiuspkg.AuthRequest) (radiuspkg.AuthResult, error) {
	f.mu.Lock()
	f.auths++
	n := f.auths
	f.inFlight++
	f.maxInFlight = max(f.maxInFlight, f.inFlight)
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.inFlight--
		f.mu.Unlock()
	}()

	if err := wait(ctx, f.authDelay); err != nil {
		return radiuspkg.AuthResult{}, err
	}
	if f.result != nil {
		return f.result(n)
	}
	return radiuspkg.AuthResult{Code: radiuspkg.AuthAccepted, FramedIP: framedIP(n)}, nil
}

func framedIP(n int) net.IP { return net.IPv4(100, 64, byte(n>>8), byte(n)) }

func (f *fakeSender) SendAcct(ctx context.Context, req radiuspkg.AcctRequest) error {
	if err := ctx.Err(); err != nil {
		f.mu.Lock()
		f.expired++
		f.mu.Unlock()
		return err
	}
	if req.StatusType == radiuspkg.AcctStop {
		f.mu.Lock()
		f.stopping++
		f.maxStopping = max(f.maxStopping, f.stopping)
		f.mu.Unlock()
		err := wait(ctx, f.stopDelay)
		f.mu.Lock()
		f.stopping--
		if err != nil {
			f.expired++
		}
		f.mu.Unlock()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accts = append(f.accts, acct{req: req, at: time.Since(f.born)})
	return nil
}

func (f *fakeSender) authCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.auths
}

func (f *fakeSender) acctsOf(status radiuspkg.AcctStatusType) []acct {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []acct
	for _, a := range f.accts {
		if a.req.StatusType == status {
			out = append(out, a)
		}
	}
	return out
}

func config(s radiuspkg.Sender, rec metrics.Recorder, rps float64) worker.Config {
	return worker.Config{
		ID:           1,
		Sender:       s,
		UserPool:     users{},
		NASPool:      nases{},
		Recorder:     rec,
		RPSPerWorker: rps,
	}
}

func start(cfgs ...worker.Config) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for _, cfg := range cfgs {
		w := worker.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
		wg.Go(func() { w.Run(ctx) })
	}
	return func() {
		cancel()
		wg.Wait()
	}
}

func TestRequestsDoNotWaitForEarlierReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newFakeSender()
		s.authDelay = 2 * time.Second
		rec := metrics.NewAtomicRecorder(1, 10)
		stop := start(config(s, rec, 10))

		time.Sleep(10*time.Second + time.Millisecond)
		if got := s.authCount(); got != 100 {
			t.Errorf("requests started in 10s at 10 RPS = %d, want 100", got)
		}
		stop()
		if got := rec.Report().Sent; got != 100 {
			t.Errorf("sent = %d, want 100", got)
		}
	})
}

type stallingRecorder struct {
	*metrics.AtomicRecorder
	stall func()
}

func (r stallingRecorder) Skip() {
	r.stall()
	r.AtomicRecorder.Skip()
}

func TestInFlightCapSkipsAndCounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newFakeSender()
		s.authDelay = time.Second
		rec := metrics.NewAtomicRecorder(1, 10)
		cfg := config(s, rec, 10)
		cfg.Limits = worker.NewLimits(3)
		stop := start(cfg)

		time.Sleep(10*time.Second + time.Millisecond)
		stop()

		r := rec.Report()
		if s.maxInFlight != 3 {
			t.Errorf("max in flight = %d, want 3", s.maxInFlight)
		}
		if r.Skipped == 0 || r.Sent+r.Skipped != 100 {
			t.Errorf("sent %d + skipped %d, want 100 scheduled with some skipped", r.Sent, r.Skipped)
		}
	})
}

func TestInFlightCapIsSharedByWorkers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newFakeSender()
		s.authDelay = time.Second
		rec := metrics.NewAtomicRecorder(4, 40)
		limits := worker.NewLimits(5)
		var cfgs []worker.Config
		for id := 1; id <= 4; id++ {
			cfg := config(s, rec, 10)
			cfg.ID = id
			cfg.Limits = limits
			cfgs = append(cfgs, cfg)
		}
		stop := start(cfgs...)
		time.Sleep(5 * time.Second)
		stop()

		if s.maxInFlight != 5 {
			t.Errorf("max in flight = %d, want 5", s.maxInFlight)
		}
	})
}

func TestCatchUpAfterStallIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newFakeSender()
		s.authDelay = time.Hour
		var once sync.Once
		rec := stallingRecorder{
			AtomicRecorder: metrics.NewAtomicRecorder(1, 100),
			stall:          func() { once.Do(func() { time.Sleep(10 * time.Second) }) },
		}
		cfg := config(s, rec, 100)
		cfg.Limits = worker.NewLimits(1)
		stop := start(cfg)
		time.Sleep(10*time.Second + 50*time.Millisecond)
		skipped := rec.Report().Skipped
		stop()

		if skipped > 20 {
			t.Errorf("requests due right after a 10s stall = %d, want at most 20", skipped)
		}
	})
}

func TestRamp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newFakeSender()
		cfg := config(s, metrics.NewAtomicRecorder(1, 100), 100)
		cfg.Ramp = 10 * time.Second
		stop := start(cfg)

		time.Sleep(5 * time.Second)
		firstHalf := s.authCount()
		time.Sleep(5 * time.Second)
		secondHalf := s.authCount() - firstHalf
		time.Sleep(time.Second)
		full := s.authCount() - firstHalf - secondHalf
		stop()

		if firstHalf == 0 || firstHalf*2 >= secondHalf {
			t.Errorf("first half of ramp sent %d, second half %d, want a rising rate", firstHalf, secondHalf)
		}
		if full < 98 || full > 101 {
			t.Errorf("requests in the second after ramp = %d, want about 100", full)
		}
	})
}

func TestRPSChangesAtRuntime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newFakeSender()
		var hot atomic.Pointer[worker.HotConfig]
		hot.Store(&worker.HotConfig{RPSPerWorker: 10})
		cfg := config(s, metrics.NewAtomicRecorder(1, 10), 10)
		cfg.HotCfg = &hot
		stop := start(cfg)

		time.Sleep(10 * time.Second)
		before := s.authCount()
		hot.Store(&worker.HotConfig{RPSPerWorker: 100})
		time.Sleep(10 * time.Second)
		after := s.authCount() - before
		stop()

		if after < 985 || after > 1001 {
			t.Errorf("requests in 10s after raising to 100 RPS = %d, want about 1000", after)
		}
	})
}

func TestExpiredSessionSendsStopWithItsFramedIP(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newFakeSender()
		cfg := config(s, metrics.NewAtomicRecorder(1, 1), 1)
		cfg.AccountingEnabled = true
		cfg.SessionDuration = 5 * time.Second
		cfg.InterimInterval = 2 * time.Second
		stop := start(cfg)

		time.Sleep(6*time.Second + time.Millisecond)
		synctest.Wait()

		stops := s.acctsOf(radiuspkg.AcctStop)
		if len(stops) != 1 {
			t.Fatalf("stops after the first session expired = %d, want 1", len(stops))
		}
		first := stops[0]
		if !first.req.FramedIPAddress.Equal(framedIP(1)) {
			t.Errorf("stop Framed-IP = %v, want %v", first.req.FramedIPAddress, framedIP(1))
		}
		if first.at != 6*time.Second || first.req.SessionTime != 5 {
			t.Errorf("stop at %v with session time %ds, want 6s and 5s", first.at, first.req.SessionTime)
		}
		interims := 0
		for _, a := range s.acctsOf(radiuspkg.AcctInterim) {
			if a.req.SessionID == first.req.SessionID {
				interims++
			}
		}
		if interims != 2 {
			t.Errorf("interims for the expired session = %d, want 2", interims)
		}
		stop()
	})
}

func TestShutdownStopsEveryOpenSession(t *testing.T) {
	tests := []struct {
		name            string
		sessionDuration time.Duration
		authDelay       time.Duration
		runFor          time.Duration
	}{
		{name: "until shutdown", sessionDuration: 0, authDelay: time.Millisecond, runFor: 10 * time.Minute},
		{name: "not yet expired", sessionDuration: time.Hour, authDelay: time.Millisecond, runFor: time.Minute},
		{name: "accept arriving during shutdown", sessionDuration: time.Minute, authDelay: 3 * time.Second, runFor: 2 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newFakeSender()
				s.authDelay = tt.authDelay
				rec := metrics.NewAtomicRecorder(1, 1)
				cfg := config(s, rec, 1)
				cfg.AccountingEnabled = true
				cfg.SessionDuration = tt.sessionDuration
				stop := start(cfg)

				time.Sleep(tt.runFor + 10*time.Millisecond)
				if got := len(s.acctsOf(radiuspkg.AcctStop)); got != 0 {
					t.Fatalf("stops before shutdown = %d, want 0", got)
				}
				stop()

				sent := int(rec.Report().Sent)
				if sent == 0 || sent != s.authCount() {
					t.Fatalf("sent = %d of %d started, want all recorded", sent, s.authCount())
				}
				starts := s.acctsOf(radiuspkg.AcctStart)
				stops := s.acctsOf(radiuspkg.AcctStop)
				if len(starts) != sent || len(stops) != sent {
					t.Fatalf("starts %d, stops %d, want %d each", len(starts), len(stops), sent)
				}
				given := map[string]net.IP{}
				for _, a := range starts {
					given[a.req.SessionID] = a.req.FramedIPAddress
				}
				for _, a := range stops {
					if !a.req.FramedIPAddress.Equal(given[a.req.SessionID]) {
						t.Errorf("session %s stopped with %v, given %v", a.req.SessionID, a.req.FramedIPAddress, given[a.req.SessionID])
					}
				}
			})
		})
	}
}

func TestShutdownBoundsConcurrentStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newFakeSender()
		s.stopDelay = 2 * time.Second
		cfg := config(s, metrics.NewAtomicRecorder(1, 100), 100)
		cfg.AccountingEnabled = true
		stop := start(cfg)
		time.Sleep(10*time.Second + time.Millisecond)
		stop()

		if got := len(s.acctsOf(radiuspkg.AcctStop)); got != 1000 {
			t.Errorf("stops = %d, want 1000", got)
		}
		if s.maxStopping != 128 {
			t.Errorf("max concurrent stops = %d, want 128", s.maxStopping)
		}
		if s.expired != 0 {
			t.Errorf("stops that ran out of time waiting for a slot = %d, want 0", s.expired)
		}
	})
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func TestOutcomeMapping(t *testing.T) {
	code := func(c radiuspkg.AuthCode) func(int) (radiuspkg.AuthResult, error) {
		return func(int) (radiuspkg.AuthResult, error) { return radiuspkg.AuthResult{Code: c}, nil }
	}
	fail := func(err error) func(int) (radiuspkg.AuthResult, error) {
		return func(int) (radiuspkg.AuthResult, error) { return radiuspkg.AuthResult{}, err }
	}
	tests := []struct {
		name   string
		result func(int) (radiuspkg.AuthResult, error)
		want   metrics.Report
	}{
		{"accept", code(radiuspkg.AuthAccepted), metrics.Report{Accepted: 1}},
		{"reject", code(radiuspkg.AuthRejected), metrics.Report{Rejected: 1}},
		{"challenge", code(radiuspkg.AuthChallenge), metrics.Report{Error: 1}},
		{"network timeout", fail(fmt.Errorf("exchange: %w", timeoutError{})), metrics.Report{Timeout: 1}},
		{"deadline exceeded", fail(fmt.Errorf("exchange: %w", context.DeadlineExceeded)), metrics.Report{Timeout: 1}},
		{"other error", fail(errors.New("boom")), metrics.Report{Error: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newFakeSender()
				s.result = tt.result
				rec := metrics.NewAtomicRecorder(1, 1)
				stop := start(config(s, rec, 1))
				time.Sleep(time.Second + time.Millisecond)
				stop()

				r := rec.Report()
				got := metrics.Report{Accepted: r.Accepted, Rejected: r.Rejected, Timeout: r.Timeout, Error: r.Error}
				if got != tt.want || r.Sent != 1 {
					t.Errorf("sent %d, counts %+v, want 1, %+v", r.Sent, got, tt.want)
				}
			})
		})
	}
}

func TestActualRPSIsWithin5PercentOfTarget(t *testing.T) {
	const (
		target  = 200
		workers = 4
		ramp    = 500 * time.Millisecond
		window  = 10 * time.Second
	)
	synctest.Test(t, func(t *testing.T) {
		s := newFakeSender()
		s.authDelay = 50 * time.Millisecond
		rec := metrics.NewAtomicRecorder(workers, target)
		limits := worker.NewLimits(100)
		var cfgs []worker.Config
		for id := 1; id <= workers; id++ {
			cfg := config(s, rec, float64(target)/workers)
			cfg.ID = id
			cfg.Ramp = ramp
			cfg.Limits = limits
			cfgs = append(cfgs, cfg)
		}
		stop := start(cfgs...)
		defer stop()

		time.Sleep(ramp + 200*time.Millisecond)
		before := rec.Report()
		time.Sleep(window)
		after := rec.Report()

		actual := float64(after.Sent-before.Sent) / (after.Duration - before.Duration).Seconds()
		if actual < target*0.95 || actual > target*1.05 {
			t.Errorf("actual RPS after ramp = %.1f, want within 5%% of %d", actual, target)
		}
	})
}

func TestRateOverUDPDoesNotDependOnReplyDelay(t *testing.T) {
	const (
		secret  = "testsecret"
		target  = 200
		workers = 4
		ramp    = 500 * time.Millisecond
		window  = 2 * time.Second
	)
	srv := testutil.NewServer(t)
	srv.SetReplyDelay(50 * time.Millisecond)
	srv.SetReplyFunc(func(raw []byte) []byte {
		req, err := layehradius.Parse(raw, []byte(secret))
		if err != nil {
			return nil
		}
		reply, err := req.Response(layehradius.CodeAccessAccept).Encode()
		if err != nil {
			return nil
		}
		return reply
	})
	_, port, err := net.SplitHostPort(srv.Addr)
	if err != nil {
		t.Fatal(err)
	}
	authPort, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}

	sender := radiuspkg.NewClient("127.0.0.1", authPort, authPort, secret, time.Second)
	rec := metrics.NewAtomicRecorder(workers, target)
	limits := worker.NewLimits(100)
	var cfgs []worker.Config
	for id := 1; id <= workers; id++ {
		cfg := config(sender, rec, float64(target)/workers)
		cfg.ID = id
		cfg.Ramp = ramp
		cfg.Limits = limits
		cfgs = append(cfgs, cfg)
	}
	stop := start(cfgs...)
	defer stop()

	time.Sleep(ramp + 200*time.Millisecond)
	before := rec.Report()
	time.Sleep(window)
	after := rec.Report()

	actual := float64(after.Sent-before.Sent) / (after.Duration - before.Duration).Seconds()
	if actual < target*0.75 || actual > target*1.25 {
		t.Errorf("actual RPS after ramp = %.1f, want within 25%% of %d", actual, target)
	}
	if after.Accepted != after.Sent || after.Skipped != 0 {
		t.Errorf("accepted %d of %d sent, skipped %d", after.Accepted, after.Sent, after.Skipped)
	}
}

func TestLowRateFollowsTheRamp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newFakeSender()
		cfg := config(s, metrics.NewAtomicRecorder(1, 1), 0.1)
		cfg.Ramp = 30 * time.Second
		stop := start(cfg)

		time.Sleep(20*time.Second + time.Millisecond)
		early := s.authCount()
		time.Sleep(10 * time.Second)
		byRampEnd := s.authCount()
		stop()

		if early != 0 || byRampEnd != 1 {
			t.Errorf("requests at 0.1 RPS with a 30s ramp = %d after 20s and %d after 30s, want 0 and 1", early, byRampEnd)
		}
	})
}

func TestWaitingWorkerFollowsARateChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newFakeSender()
		var hot atomic.Pointer[worker.HotConfig]
		hot.Store(&worker.HotConfig{RPSPerWorker: 0.01})
		cfg := config(s, metrics.NewAtomicRecorder(1, 1), 0.01)
		cfg.HotCfg = &hot
		stop := start(cfg)

		time.Sleep(10*time.Second + time.Millisecond)
		hot.Store(&worker.HotConfig{RPSPerWorker: 100})
		time.Sleep(time.Second)
		got := s.authCount()
		stop()

		if got < 70 || got > 101 {
			t.Errorf("requests in the second after raising 0.01 RPS to 100 = %d, want about 100 and no burst", got)
		}
	})
}
