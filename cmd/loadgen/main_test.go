package main

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/rdias66/radius-loadgen/internal/metrics"
	"github.com/rdias66/radius-loadgen/internal/radiusflags"
)

func TestPrintReportShowsSkipped(t *testing.T) {
	var out strings.Builder
	printReport(&out, metrics.Report{Sent: 90, Skipped: 10})

	if !strings.Contains(out.String(), "skipped:      10  (in-flight cap)") {
		t.Errorf("report does not show skipped requests:\n%s", out.String())
	}
}

func TestPrintReportShowsLatency(t *testing.T) {
	var out strings.Builder
	printReport(&out, metrics.Report{
		LatencyP50MS:  1.25,
		LatencyP95MS:  4.5,
		LatencyP99MS:  11.75,
		LatencyMaxMS:  89.4,
		LatencyMeanMS: 2,
	})

	want := `latency (ms), accepted and rejected only; timeouts and errors are not measured:
  p50:        1.25
  p95:        4.50
  p99:        11.75
  max:        89.40
  mean:       2.00
`
	if !strings.Contains(out.String(), want) {
		t.Errorf("report does not show latency as\n%s\ngot:\n%s", want, out.String())
	}
}

func TestValidateConfigLoadSettings(t *testing.T) {
	valid := loadgenConfig{host: "h", secret: "s", users: radiusflags.UserSource{DSN: "d"}, workers: 1, rps: 1, maxInFlight: 1}
	tests := []struct {
		name    string
		change  func(*loadgenConfig)
		wantErr bool
	}{
		{"until shutdown", func(c *loadgenConfig) { c.sessionDuration = 0 }, false},
		{"negative session duration", func(c *loadgenConfig) { c.sessionDuration = -time.Second }, true},
		{"zero max in flight means the default", func(c *loadgenConfig) { c.maxInFlight = 0 }, false},
		{"negative max in flight", func(c *loadgenConfig) { c.maxInFlight = -1 }, true},
		{"negative duration", func(c *loadgenConfig) { c.duration = -time.Second }, true},
		{"negative ramp", func(c *loadgenConfig) { c.ramp = -time.Second }, true},
		{"negative interim interval", func(c *loadgenConfig) { c.interimInterval = -time.Second }, true},
		{"rates at one", func(c *loadgenConfig) { c.badAuthRate, c.dupMACRate = 1, 1 }, false},
		{"bad auth rate above one", func(c *loadgenConfig) { c.badAuthRate = 1.1 }, true},
		{"bad auth rate not a number", func(c *loadgenConfig) { c.badAuthRate = math.NaN() }, true},
		{"negative dup mac rate", func(c *loadgenConfig) { c.dupMACRate = -0.1 }, true},
		{"dup mac rate not a number", func(c *loadgenConfig) { c.dupMACRate = math.NaN() }, true},
		{"negative collision pool", func(c *loadgenConfig) { c.collisionPoolSize = -1 }, true},
		{"huge collision pool", func(c *loadgenConfig) { c.collisionPoolSize = 1 << 30 }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := valid
			tt.change(&cfg)
			if err := validateConfig(cfg); (err != nil) != tt.wantErr {
				t.Errorf("validateConfig error = %v, want error %v", err, tt.wantErr)
			}
		})
	}
}
