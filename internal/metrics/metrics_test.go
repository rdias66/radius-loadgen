package metrics_test

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"sync"
	"testing"

	"github.com/rdias66/radius-loadgen/internal/metrics"
)

const maxRelativeError = 1.0 / 64

func assertClose(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > want*maxRelativeError {
		t.Errorf("%s = %v, want %v within %.2f%%", name, got, want, maxRelativeError*100)
	}
}

func TestPercentilesOfKnownDistribution(t *testing.T) {
	tests := []struct {
		name  string
		scale float64
	}{
		{"0.05ms to 50ms", 0.05},
		{"1ms to 1s", 1},
		{"60ms to 60s", 60},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := metrics.NewAtomicRecorder(1, 1)
			for _, i := range rand.Perm(1000) {
				rec.Record(metrics.OutcomeAccepted, float64(i+1)*tt.scale)
			}
			r := rec.Report()

			assertClose(t, "p50", r.LatencyP50MS, 500*tt.scale)
			assertClose(t, "p95", r.LatencyP95MS, 950*tt.scale)
			assertClose(t, "p99", r.LatencyP99MS, 990*tt.scale)
			if r.LatencyMaxMS != 1000*tt.scale {
				t.Errorf("max = %v, want exactly %v", r.LatencyMaxMS, 1000*tt.scale)
			}
			if math.Abs(r.LatencyMeanMS-500.5*tt.scale) > 0.001 {
				t.Errorf("mean = %v, want %v", r.LatencyMeanMS, 500.5*tt.scale)
			}
		})
	}
}

func TestPercentilesSeparateASlowTail(t *testing.T) {
	rec := metrics.NewAtomicRecorder(1, 1)
	for range 94 {
		rec.Record(metrics.OutcomeAccepted, 2)
	}
	for range 4 {
		rec.Record(metrics.OutcomeRejected, 40)
	}
	for range 2 {
		rec.Record(metrics.OutcomeAccepted, 800)
	}
	r := rec.Report()

	assertClose(t, "p50", r.LatencyP50MS, 2)
	assertClose(t, "p95", r.LatencyP95MS, 40)
	assertClose(t, "p99", r.LatencyP99MS, 800)
}

func TestOnlyAnsweredRequestsCountTowardsLatency(t *testing.T) {
	rec := metrics.NewAtomicRecorder(1, 1)
	rec.Record(metrics.OutcomeAccepted, 10)
	rec.Record(metrics.OutcomeRejected, 30)
	rec.Record(metrics.OutcomeTimeout, 5000)
	rec.Record(metrics.OutcomeTimeout, 5000)
	rec.Record(metrics.OutcomeError, 9000)
	rec.Skip()
	r := rec.Report()

	if r.Sent != 5 || r.Accepted != 1 || r.Rejected != 1 || r.Timeout != 2 || r.Error != 1 || r.Skipped != 1 {
		t.Errorf("sent %d, accepted %d, rejected %d, timeout %d, error %d, skipped %d, want 5, 1, 1, 2, 1, 1",
			r.Sent, r.Accepted, r.Rejected, r.Timeout, r.Error, r.Skipped)
	}
	if r.LatencyMaxMS != 30 || r.LatencyMeanMS != 20 {
		t.Errorf("max %v, mean %v, want 30, 20", r.LatencyMaxMS, r.LatencyMeanMS)
	}
	assertClose(t, "p99", r.LatencyP99MS, 30)
}

func latencies(r metrics.Report) [5]float64 {
	return [5]float64{r.LatencyP50MS, r.LatencyP95MS, r.LatencyP99MS, r.LatencyMaxMS, r.LatencyMeanMS}
}

func TestLatencyIsZeroWithNoAnsweredRequest(t *testing.T) {
	rec := metrics.NewAtomicRecorder(1, 1)
	rec.Record(metrics.OutcomeTimeout, 5000)

	if got := latencies(rec.Report()); got != [5]float64{} {
		t.Errorf("p50, p95, p99, max, mean = %v, want all 0", got)
	}
}

func TestLatencyInputIsClamped(t *testing.T) {
	tests := []struct {
		name  string
		input float64
		want  float64
	}{
		{"zero", 0, 0},
		{"negative", -3, 0},
		{"not a number", math.NaN(), 0},
		{"negative infinity", math.Inf(-1), 0},
		{"positive infinity", math.Inf(1), 65536},
		{"above range", 1e12, 65536},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := metrics.NewAtomicRecorder(1, 1)
			rec.Record(metrics.OutcomeAccepted, tt.input)
			r := rec.Report()

			if r.LatencyMaxMS != tt.want || r.LatencyMeanMS != tt.want {
				t.Errorf("max %v, mean %v, want %v", r.LatencyMaxMS, r.LatencyMeanMS, tt.want)
			}
			assertClose(t, "p50", r.LatencyP50MS, tt.want)
			assertClose(t, "p99", r.LatencyP99MS, tt.want)
			if _, err := json.Marshal(r); err != nil {
				t.Errorf("report does not encode as JSON: %v", err)
			}
		})
	}
}

func TestConcurrentRecording(t *testing.T) {
	const writers, perWriter = 8, 1000
	rec := metrics.NewAtomicRecorder(writers, 1)

	var wg sync.WaitGroup
	for range writers {
		wg.Go(func() {
			for i := range perWriter {
				rec.Record(metrics.OutcomeAccepted, float64(i+1))
				rec.Record(metrics.OutcomeTimeout, 5000)
			}
		})
	}
	wg.Go(func() {
		for range 100 {
			r := rec.Report()
			if r.LatencyP99MS > r.LatencyMaxMS || r.LatencyMeanMS > r.LatencyMaxMS {
				t.Errorf("p99 %v or mean %v above max %v while recording", r.LatencyP99MS, r.LatencyMeanMS, r.LatencyMaxMS)
				return
			}
		}
	})
	wg.Wait()
	r := rec.Report()

	if r.Accepted != writers*perWriter || r.Timeout != writers*perWriter || r.Sent != 2*writers*perWriter {
		t.Errorf("accepted %d, timeout %d, sent %d", r.Accepted, r.Timeout, r.Sent)
	}
	if r.LatencyMaxMS != perWriter || r.LatencyMeanMS != 500.5 {
		t.Errorf("max %v, mean %v, want %d, 500.5", r.LatencyMaxMS, r.LatencyMeanMS, perWriter)
	}
	assertClose(t, "p50", r.LatencyP50MS, 500)
	assertClose(t, "p95", r.LatencyP95MS, 950)
	assertClose(t, "p99", r.LatencyP99MS, 990)
}

func BenchmarkRecord(b *testing.B) {
	rec := metrics.NewAtomicRecorder(1, 1)
	b.ReportAllocs()
	for b.Loop() {
		rec.Record(metrics.OutcomeAccepted, 12.345)
	}
}

func BenchmarkRecordParallel(b *testing.B) {
	rec := metrics.NewAtomicRecorder(1, 1)
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		ms := 0.05
		for pb.Next() {
			rec.Record(metrics.OutcomeAccepted, ms)
			if ms *= 1.01; ms > 60000 {
				ms = 0.05
			}
		}
	})
}
