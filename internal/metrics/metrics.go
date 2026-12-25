// Package metrics defines the Recorder interface for tracking per-request
// outcomes and latencies, and the Report type printed at the end of a run.
package metrics

import (
	"sync/atomic"
	"time"
)

// Outcome classifies the result of a single RADIUS request attempt.
type Outcome int

const (
	// OutcomeUnknown is the zero value and MUST NOT be passed to Record.
	OutcomeUnknown Outcome = iota
	// OutcomeAccepted means the server returned Access-Accept.
	OutcomeAccepted
	// OutcomeRejected means the server returned Access-Reject.
	OutcomeRejected
	// OutcomeTimeout means no response arrived before the request deadline.
	OutcomeTimeout
	// OutcomeError means a non-timeout failure occurred (encoding, network, etc.).
	OutcomeError
)

type Report struct {
	Duration  time.Duration
	Workers   int
	TargetRPS int
	ActualRPS float64

	Sent     int64
	Accepted int64
	Rejected int64
	Timeout  int64
	Error    int64
	Skipped  int64

	LatencyP50MS  float64
	LatencyP95MS  float64
	LatencyP99MS  float64
	LatencyMaxMS  float64
	LatencyMeanMS float64
}

type Recorder interface {
	Record(outcome Outcome, latencyMS float64)

	Skip()

	// Report returns a snapshot of the current aggregated statistics.
	Report() Report
}

type AtomicRecorder struct {
	sent     atomic.Int64
	accepted atomic.Int64
	rejected atomic.Int64
	timeout  atomic.Int64
	errCount atomic.Int64
	skipped  atomic.Int64
	stopped  atomic.Int64

	latency latencyHistogram

	workers   int
	targetRPS atomic.Int64
	start     time.Time
}

func NewAtomicRecorder(workers, targetRPS int) *AtomicRecorder {
	r := &AtomicRecorder{
		workers: workers,
		start:   time.Now(),
	}
	r.SetTargetRPS(targetRPS)
	return r
}

func (r *AtomicRecorder) SetTargetRPS(rps int) {
	r.targetRPS.Store(int64(rps))
}

func (r *AtomicRecorder) Record(outcome Outcome, latencyMS float64) {
	r.sent.Add(1)
	switch outcome {
	case OutcomeAccepted:
		r.accepted.Add(1)
		r.latency.observe(latencyMS)
	case OutcomeRejected:
		r.rejected.Add(1)
		r.latency.observe(latencyMS)
	case OutcomeTimeout:
		r.timeout.Add(1)
	case OutcomeError:
		r.errCount.Add(1)
	}
}

func (r *AtomicRecorder) Skip() {
	r.skipped.Add(1)
}

func (r *AtomicRecorder) StopClock() {
	r.stopped.CompareAndSwap(0, int64(time.Since(r.start)))
}

func (r *AtomicRecorder) Report() Report {
	elapsed := time.Duration(r.stopped.Load())
	if elapsed == 0 {
		elapsed = time.Since(r.start)
	}
	sent := r.sent.Load()

	actualRPS := 0.0
	if secs := elapsed.Seconds(); secs > 0 {
		actualRPS = float64(sent) / secs
	}

	report := Report{
		Duration:  elapsed,
		Workers:   r.workers,
		TargetRPS: int(r.targetRPS.Load()),
		ActualRPS: actualRPS,
		Sent:      sent,
		Accepted:  r.accepted.Load(),
		Rejected:  r.rejected.Load(),
		Timeout:   r.timeout.Load(),
		Error:     r.errCount.Load(),
		Skipped:   r.skipped.Load(),
	}
	r.latency.fill(&report)
	return report
}
