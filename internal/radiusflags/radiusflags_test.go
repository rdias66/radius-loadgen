package radiusflags_test

import (
	"bytes"
	"flag"
	"strings"
	"testing"

	"github.com/rdias66/radius-loadgen/internal/radiusflags"
)

func TestRegisterPrecedence(t *testing.T) {
	tests := []struct {
		name       string
		env        map[string]string
		args       []string
		wantHost   string
		wantSecret string
	}{
		{
			name:       "defaults without env or flags",
			wantHost:   "localhost",
			wantSecret: "localtesting123",
		},
		{
			name:       "environment replaces defaults",
			env:        map[string]string{"RADIUS_HOST": "freeradius", "RADIUS_SECRET": "from-env"},
			wantHost:   "freeradius",
			wantSecret: "from-env",
		},
		{
			name:       "flags override environment",
			env:        map[string]string{"RADIUS_HOST": "freeradius", "RADIUS_SECRET": "from-env"},
			args:       []string{"--host", "10.0.0.1", "--secret", "from-flag"},
			wantHost:   "10.0.0.1",
			wantSecret: "from-flag",
		},
		{
			name:       "explicit empty flag stays empty",
			env:        map[string]string{"RADIUS_SECRET": "from-env"},
			args:       []string{"--secret="},
			wantHost:   "localhost",
			wantSecret: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			var host, secret string
			radiusflags.Register(fs, &host, &secret, func(k string) string { return tt.env[k] })

			if err := fs.Parse(tt.args); err != nil {
				t.Fatalf("parse %v: %v", tt.args, err)
			}
			if host != tt.wantHost {
				t.Errorf("host = %q, want %q", host, tt.wantHost)
			}
			if secret != tt.wantSecret {
				t.Errorf("secret = %q, want %q", secret, tt.wantSecret)
			}
		})
	}
}

func TestRegisterKeepsSecretOutOfUsage(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	var usage bytes.Buffer
	fs.SetOutput(&usage)

	var host, secret string
	radiusflags.Register(fs, &host, &secret, func(k string) string {
		if k == "RADIUS_SECRET" {
			return "s3cr3t-value"
		}
		return ""
	})
	fs.PrintDefaults()

	if !strings.Contains(usage.String(), "-secret") {
		t.Fatalf("usage does not list the secret flag:\n%s", usage.String())
	}
	if strings.Contains(usage.String(), "s3cr3t-value") || strings.Contains(usage.String(), "localtesting123") {
		t.Errorf("usage prints the secret:\n%s", usage.String())
	}
}

func TestRegisterSeedDSN(t *testing.T) {
	const fromEnv = "postgres://user:hunter2@db/radius"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"environment", nil, fromEnv},
		{"flag overrides environment", []string{"--dsn", "postgres://other"}, "postgres://other"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			var usage bytes.Buffer
			fs.SetOutput(&usage)

			var dsn string
			radiusflags.RegisterSeedDSN(fs, "dsn", &dsn, func(string) string { return fromEnv })
			if err := fs.Parse(tt.args); err != nil {
				t.Fatalf("parse %v: %v", tt.args, err)
			}
			fs.PrintDefaults()

			if dsn != tt.want {
				t.Errorf("dsn = %q, want %q", dsn, tt.want)
			}
			if !strings.Contains(usage.String(), "-dsn") || strings.Contains(usage.String(), "hunter2") {
				t.Errorf("usage must list the flag without the password:\n%s", usage.String())
			}
		})
	}
}
