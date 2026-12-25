package errors_test

import (
	"errors"
	"fmt"
	"testing"

	loadgenerr "github.com/rdias66/radius-loadgen/internal/errors"
)

// TestSentinels verifies the sentinel errors are non-nil and match themselves
// via errors.Is (the required comparison method).
func TestSentinels(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		sentinel error
	}{
		{"ErrPoolEmpty", loadgenerr.ErrPoolEmpty},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if tt.sentinel == nil {
				t.Fatal("sentinel must not be nil")
			}

			if !errors.Is(tt.sentinel, tt.sentinel) {
				t.Error("sentinel must match itself via errors.Is")
			}

			// Verify it survives wrapping.
			wrapped := fmt.Errorf("operation failed: %w", tt.sentinel)
			if !errors.Is(wrapped, tt.sentinel) {
				t.Error("sentinel must be unwrappable via errors.Is")
			}
		})
	}
}
