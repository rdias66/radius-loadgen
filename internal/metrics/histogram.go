package metrics

import (
	"math"
	"sync/atomic"
)

const (
	subBucketsPerOctave = 32
	lowestExponent      = -4
	highestExponent     = 16
	bucketCount         = (highestExponent - lowestExponent + 1) * subBucketsPerOctave
	lowestBucketMS      = 1.0 / 32
	highestLatencyMS    = 1 << highestExponent
	nanosPerMS          = 1e6
)

type latencyHistogram struct {
	buckets  [bucketCount]atomic.Int64
	sumNanos atomic.Int64
	maxBits  atomic.Uint64
}

func (h *latencyHistogram) observe(ms float64) {
	if !(ms > 0) {
		ms = 0
	}
	ms = min(ms, highestLatencyMS)

	for {
		current := h.maxBits.Load()
		if ms <= math.Float64frombits(current) || h.maxBits.CompareAndSwap(current, math.Float64bits(ms)) {
			break
		}
	}
	h.sumNanos.Add(int64(math.Round(ms * nanosPerMS)))
	h.buckets[bucketOf(ms)].Add(1)
}

func (h *latencyHistogram) fill(r *Report) {
	var counts [bucketCount]int64
	var total int64
	for i := range h.buckets {
		counts[i] = h.buckets[i].Load()
		total += counts[i]
	}
	if total == 0 {
		return
	}
	sumMS := float64(h.sumNanos.Load()) / nanosPerMS
	maxMS := math.Float64frombits(h.maxBits.Load())

	percentile := func(percent int64) float64 {
		rank := (total*percent + 99) / 100
		var seen int64
		for i, count := range counts {
			seen += count
			if seen >= rank {
				return min(bucketMidMS(i), maxMS)
			}
		}
		return maxMS
	}

	r.LatencyP50MS = percentile(50)
	r.LatencyP95MS = percentile(95)
	r.LatencyP99MS = percentile(99)
	r.LatencyMaxMS = maxMS
	r.LatencyMeanMS = min(sumMS/float64(total), maxMS)
}

func bucketOf(ms float64) int {
	inRange := min(max(ms, lowestBucketMS), math.Nextafter(highestLatencyMS, 0))
	frac, exp := math.Frexp(inRange)
	return (exp-lowestExponent)*subBucketsPerOctave + int((frac-0.5)*2*subBucketsPerOctave)
}

func bucketMidMS(i int) float64 {
	frac := 0.5 + (float64(i%subBucketsPerOctave)+0.5)/(2*subBucketsPerOctave)
	return math.Ldexp(frac, i/subBucketsPerOctave+lowestExponent)
}
