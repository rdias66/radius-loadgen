package radiusflags_test

import (
	"flag"
	"io"
	"testing"

	"github.com/rdias66/radius-loadgen/internal/radiusflags"
)

func TestUserSource(t *testing.T) {
	tests := []struct {
		name    string
		env     string
		args    []string
		want    string
		wantErr bool
	}{
		{name: "nothing set", wantErr: true},
		{name: "dsn from the environment", env: "postgres://env"},
		{name: "dsn flag", args: []string{"--seed-dsn", "postgres://flag"}},
		{name: "file", args: []string{"--users-file", "u.csv"}, want: "u.csv"},
		{name: "file wins over the environment", env: "postgres://env", args: []string{"--users-file", "u.csv"}, want: "u.csv"},
		{name: "file and dsn flag", args: []string{"--users-file", "u.csv", "--seed-dsn", "postgres://flag"}, wantErr: true},
		{name: "file and dsn flag, other order", args: []string{"--seed-dsn", "postgres://flag", "--users-file", "u.csv"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			var source radiusflags.UserSource
			source.Register(fs, func(string) string { return tt.env })
			if err := fs.Parse(tt.args); err != nil {
				t.Fatal(err)
			}
			if err := source.Validate(); (err != nil) != tt.wantErr {
				t.Errorf("error = %v, want error %v", err, tt.wantErr)
			}
			if !tt.wantErr && source.File != tt.want {
				t.Errorf("file = %q, want %q", source.File, tt.want)
			}
		})
	}
}
