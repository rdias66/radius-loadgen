package nas_test

import (
	"net"
	"slices"
	"sync"
	"testing"

	"github.com/rdias66/radius-loadgen/internal/nas"
)

func TestNewPoolRejectsBadInput(t *testing.T) {
	for name, ips := range map[string][]string{
		"none":         nil,
		"not an ip":    {"10.0.0.1", "nas-1"},
		"empty string": {""},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := nas.NewPool(ips); err == nil {
				t.Errorf("NewPool(%q) succeeded", ips)
			}
		})
	}
}

func TestPoolCyclesInOrder(t *testing.T) {
	p, err := nas.NewPool([]string{"10.0.0.1", "10.0.0.2"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for range 3 {
		got = append(got, p.Next().String())
	}
	if want := []string{"10.0.0.1", "10.0.0.2", "10.0.0.1"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	if p.Len() != 2 {
		t.Errorf("len = %d, want 2", p.Len())
	}
}

func TestPoolReturnsFourByteCopies(t *testing.T) {
	p, err := nas.NewPool([]string{"10.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	ip := p.Next()
	if len(ip) != net.IPv4len {
		t.Fatalf("len = %d, want %d", len(ip), net.IPv4len)
	}
	ip[3] = 99
	if got := p.Next().String(); got != "10.0.0.1" {
		t.Errorf("next = %s after caller changed the previous result", got)
	}
}

func TestPoolSharesEvenlyBetweenGoroutines(t *testing.T) {
	p, err := nas.NewPool([]string{"10.0.0.1", "10.0.0.2"})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	seen := map[string]int{}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			for range 100 {
				ip := p.Next().String()
				mu.Lock()
				seen[ip]++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if seen["10.0.0.1"] != 500 || seen["10.0.0.2"] != 500 {
		t.Errorf("calls per ip = %v, want 500 each", seen)
	}
}
