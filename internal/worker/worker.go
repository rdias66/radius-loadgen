// Package worker implements the per-goroutine send loop that drives
// authentication and accounting requests at a controlled rate.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rdias66/radius-loadgen/internal/logger"
	"github.com/rdias66/radius-loadgen/internal/metrics"
	"github.com/rdias66/radius-loadgen/internal/pool"
	radiuspkg "github.com/rdias66/radius-loadgen/internal/radius"
)

// HotConfig is the subset of Config that can be changed at runtime while
// workers are running. The engine stores one shared instance behind an
// atomic.Pointer; workers load a fresh copy on every request cycle so that
// configuration changes take effect within one send cycle without restarting.
type HotConfig struct {
	// RPSPerWorker is this worker's share of the total target RPS.
	RPSPerWorker float64
	// BadAuthRate is the fraction of requests sent with a wrong password.
	BadAuthRate float64
	// DupMACRate is the fraction of requests that reuse a collision MAC.
	DupMACRate float64
	// CollisionMACs is the read-only shared pool for duplicate-MAC simulation.
	CollisionMACs []string
	// InterimInterval is the period between Interim-Update packets per session.
	// Changes only affect sessions started after the update.
	InterimInterval time.Duration
}

type Config struct {
	ID                int
	Sender            radiuspkg.Sender
	UserPool          pool.UserPool
	NASPool           pool.NASPool
	Recorder          metrics.Recorder
	RPSPerWorker      float64
	Ramp              time.Duration
	AccountingEnabled bool
	InterimInterval   time.Duration
	SessionDuration   time.Duration
	BadAuthRate       float64
	DupMACRate        float64
	CollisionMACs     []string
	HotCfg            *atomic.Pointer[HotConfig]
	Limits            *Limits
}

const (
	DefaultCollisionPoolSize = 20
	MaxCollisionPoolSize     = 100_000

	DefaultMaxInFlight = 1000
	maxConcurrentStops = 128
	maxCatchUp         = 100 * time.Millisecond
	minInterval        = time.Microsecond
	stopTimeout        = 3 * time.Second
	rateCheckPeriod    = 250 * time.Millisecond
)

type Limits struct {
	requests chan struct{}
	stops    chan struct{}
}

func NewLimits(maxInFlight int) *Limits {
	if maxInFlight <= 0 {
		maxInFlight = DefaultMaxInFlight
	}
	return &Limits{
		requests: make(chan struct{}, maxInFlight),
		stops:    make(chan struct{}, maxConcurrentStops),
	}
}

type Worker struct {
	cfg      Config
	log      *slog.Logger
	requests sync.WaitGroup
	sessions sync.WaitGroup
}

func New(cfg Config, log *slog.Logger) *Worker {
	if cfg.Limits == nil {
		cfg.Limits = NewLimits(DefaultMaxInFlight)
	}
	return &Worker{
		cfg: cfg,
		log: log.With(logger.WorkerID, cfg.ID),
	}
}

func (w *Worker) Run(ctx context.Context) {
	start := time.Now()
	interval := w.intervalAt(0)
	due := start.Add(w.firstDelay(interval))

	timer := time.NewTimer(min(time.Until(due), rateCheckPeriod))
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			w.requests.Wait()
			w.sessions.Wait()
			return
		case <-timer.C:
			now := time.Now()
			if now.Before(due) {
				if current := w.intervalAt(now.Sub(start)); current != interval {
					due = now.Add(rescale(due.Sub(now), interval, current))
					interval = current
				}
			} else {
				if now.Sub(due) > maxCatchUp {
					due = now.Add(-maxCatchUp)
				}
				for !due.After(now) && ctx.Err() == nil {
					w.dispatch(ctx)
					interval = w.intervalAt(due.Sub(start))
					due = due.Add(interval)
				}
			}
			timer.Reset(min(time.Until(due), rateCheckPeriod))
		}
	}
}

func rescale(remaining, from, to time.Duration) time.Duration {
	return time.Duration(float64(remaining) * float64(to) / float64(from))
}

func (w *Worker) firstDelay(interval time.Duration) time.Duration {
	const goldenRatioFraction = 0.6180339887
	_, phase := math.Modf(float64(max(w.cfg.ID-1, 0)) * goldenRatioFraction)
	return time.Duration(float64(interval) * (1 - phase))
}

func (w *Worker) dispatch(ctx context.Context) {
	select {
	case w.cfg.Limits.requests <- struct{}{}:
		w.requests.Go(func() {
			defer func() { <-w.cfg.Limits.requests }()
			w.sendOne(ctx)
		})
	default:
		w.cfg.Recorder.Skip()
	}
}

func (w *Worker) intervalAt(elapsed time.Duration) time.Duration {
	rps := w.cfg.RPSPerWorker
	if w.cfg.HotCfg != nil {
		if hc := w.cfg.HotCfg.Load(); hc != nil {
			rps = hc.RPSPerWorker
		}
	}
	if rps <= 0 {
		return time.Second
	}
	if w.cfg.Ramp > 0 && elapsed < w.cfg.Ramp {
		fraction := elapsed.Seconds() / w.cfg.Ramp.Seconds()
		fraction = math.Max(fraction, 0.05)
		rps *= fraction
	}
	return max(time.Duration(float64(time.Second)/rps), minInterval)
}

func (w *Worker) sendOne(ctx context.Context) {
	badAuthRate := w.cfg.BadAuthRate
	dupMACRate := w.cfg.DupMACRate
	collisionMACs := w.cfg.CollisionMACs
	interimInterval := w.cfg.InterimInterval
	if w.cfg.HotCfg != nil {
		if hc := w.cfg.HotCfg.Load(); hc != nil {
			badAuthRate = hc.BadAuthRate
			dupMACRate = hc.DupMACRate
			collisionMACs = hc.CollisionMACs
			interimInterval = hc.InterimInterval
		}
	}

	user := w.cfg.UserPool.Next()
	nasIP := w.cfg.NASPool.Next()

	password := user.Password
	if badAuthRate > 0 && rand.Float64() < badAuthRate {
		password = "wrongpassword"
	}

	mac := randomMAC()
	if dupMACRate > 0 && len(collisionMACs) > 0 && rand.Float64() < dupMACRate {
		mac = collisionMACs[rand.IntN(len(collisionMACs))]
	}

	req := radiuspkg.AuthRequest{
		Username:         user.Username,
		Password:         password,
		NASIPAddress:     nasIP,
		CallingStationID: mac,
		NASPort:          rand.Uint32(),
	}

	start := time.Now()
	result, err := w.cfg.Sender.SendAuth(context.WithoutCancel(ctx), req)
	latencyMS := float64(time.Since(start).Microseconds()) / 1000.0

	if err != nil {
		outcome := outcomeFromError(err)
		w.cfg.Recorder.Record(outcome, latencyMS)
		w.log.Debug("auth error",
			logger.User, user.Username,
			logger.NASIP, nasIP.String(),
			"error", err,
		)
		return
	}

	outcome := outcomeFromResult(result)
	w.cfg.Recorder.Record(outcome, latencyMS)
	switch result.Code {
	case radiuspkg.AuthAccepted:
		w.log.Info("login_ok",
			logger.User, user.Username,
			logger.NASIP, nasIP.String(),
			logger.MAC, mac,
			logger.LatencyMS, latencyMS,
		)
	case radiuspkg.AuthRejected:
		w.log.Info("login_incorrect",
			logger.User, user.Username,
			logger.NASIP, nasIP.String(),
			logger.MAC, mac,
			logger.LatencyMS, latencyMS,
		)
	}

	if result.Code == radiuspkg.AuthAccepted && w.cfg.AccountingEnabled {
		if result.FramedIP == nil {
			w.log.Warn("no Framed-IP in Access-Accept; IP pool may be exhausted",
				logger.User, user.Username,
			)
			return
		}
		w.startSession(ctx, req, result.FramedIP, interimInterval)
	}
}

func (w *Worker) startSession(ctx context.Context, req radiuspkg.AuthRequest, framedIP net.IP, interimInterval time.Duration) {
	sessionID := newSessionID()
	w.sessions.Go(func() {
		w.runSession(ctx, req, sessionID, framedIP, interimInterval)
	})
}

func (w *Worker) runSession(
	ctx context.Context,
	req radiuspkg.AuthRequest,
	sessionID string,
	framedIP net.IP,
	interimInterval time.Duration,
) {
	start := time.Now()

	base := radiuspkg.AcctRequest{
		SessionID:        sessionID,
		Username:         req.Username,
		NASIPAddress:     req.NASIPAddress,
		CallingStationID: req.CallingStationID,
		FramedIPAddress:  framedIP,
	}

	w.sendAcct(context.WithoutCancel(ctx), base, radiuspkg.AcctStart, 0, 0, 0)
	w.log.Info("session_start",
		logger.User, req.Username,
		logger.SessionID, sessionID,
		logger.MAC, req.CallingStationID,
		logger.FramedIP, framedIP.String(),
	)

	sessionCtx := ctx
	if w.cfg.SessionDuration > 0 {
		var expire context.CancelFunc
		sessionCtx, expire = context.WithDeadline(ctx, start.Add(w.cfg.SessionDuration))
		defer expire()
	}
	w.interimLoop(sessionCtx, base, start, interimInterval)

	elapsed := w.sendStop(context.WithoutCancel(ctx), base, start)
	w.log.Info("ip_released",
		logger.User, req.Username,
		logger.SessionID, sessionID,
		logger.MAC, req.CallingStationID,
		logger.FramedIP, framedIP.String(),
		"session_time_s", elapsed,
	)
}

func (w *Worker) sendStop(ctx context.Context, base radiuspkg.AcctRequest, start time.Time) uint32 {
	elapsed := uint32(time.Since(start).Seconds())

	w.cfg.Limits.stops <- struct{}{}
	defer func() { <-w.cfg.Limits.stops }()

	ctx, cancel := context.WithTimeout(ctx, stopTimeout)
	defer cancel()
	w.sendAcct(ctx, base, radiuspkg.AcctStop, elapsed, randomOctets(), randomOctets())
	return elapsed
}

// interimLoop sends Interim-Update packets at interimInterval until ctx is
// cancelled. It returns immediately if interimInterval is zero.
func (w *Worker) interimLoop(ctx context.Context, base radiuspkg.AcctRequest, start time.Time, interimInterval time.Duration) {
	if interimInterval <= 0 {
		<-ctx.Done()
		return
	}

	ticker := time.NewTicker(interimInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			elapsed := uint32(time.Since(start).Seconds())
			w.sendAcct(ctx, base, radiuspkg.AcctInterim, elapsed, randomOctets(), randomOctets())
		}
	}
}

// sendAcct builds and sends a single accounting packet. Errors are logged at
// Debug level and otherwise ignored — accounting failures are non-fatal.
func (w *Worker) sendAcct(
	ctx context.Context,
	base radiuspkg.AcctRequest,
	status radiuspkg.AcctStatusType,
	sessionTime, inputOctets, outputOctets uint32,
) {
	req := base
	req.StatusType = status
	req.SessionTime = sessionTime
	req.InputOctets = inputOctets
	req.OutputOctets = outputOctets

	if err := w.cfg.Sender.SendAcct(ctx, req); err != nil {
		w.log.Debug("acct error",
			"status_type", status,
			"session", base.SessionID,
			"error", err,
		)
	}
}

// outcomeFromError maps a transport error to a metrics.Outcome.
func outcomeFromError(err error) metrics.Outcome {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return metrics.OutcomeTimeout
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return metrics.OutcomeTimeout
	}
	return metrics.OutcomeError
}

// outcomeFromResult maps an AuthResult to a metrics.Outcome.
func outcomeFromResult(r radiuspkg.AuthResult) metrics.Outcome {
	switch r.Code {
	case radiuspkg.AuthAccepted:
		return metrics.OutcomeAccepted
	case radiuspkg.AuthRejected:
		return metrics.OutcomeRejected
	default:
		return metrics.OutcomeError
	}
}

// newSessionID returns a random UUID v4 string.
func newSessionID() string {
	hi := rand.Uint64()
	lo := rand.Uint64()
	b := [16]byte{
		byte(hi >> 56), byte(hi >> 48), byte(hi >> 40), byte(hi >> 32),
		byte(hi >> 24), byte(hi >> 16), byte(hi >> 8), byte(hi),
		byte(lo >> 56), byte(lo >> 48), byte(lo >> 40), byte(lo >> 32),
		byte(lo >> 24), byte(lo >> 16), byte(lo >> 8), byte(lo),
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant RFC 4122
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// randomOctets returns a random simulated byte counter between 1 MB and 100 MB,
// suitable for Acct-Input-Octets and Acct-Output-Octets.
func randomOctets() uint32 {
	const minMB, maxMB = 1, 100
	return rand.Uint32N((maxMB-minMB)*1024*1024) + minMB*1024*1024
}

func GenerateCollisionPool(n int) []string {
	if n == 0 {
		n = DefaultCollisionPoolSize
	}
	macs := make([]string, n)
	for i := range macs {
		macs[i] = randomMAC()
	}
	return macs
}

// randomMAC returns a random locally-administered unicast MAC address string
// in the format "xx:xx:xx:xx:xx:xx".
func randomMAC() string {
	hi := rand.Uint32()
	lo := rand.Uint32()
	b := [6]byte{
		byte(hi >> 8), byte(hi),
		byte(lo >> 24), byte(lo >> 16), byte(lo >> 8), byte(lo),
	}
	b[0] = (b[0] | 0x02) & 0xfe // locally-administered, unicast
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x",
		b[0], b[1], b[2], b[3], b[4], b[5])
}
