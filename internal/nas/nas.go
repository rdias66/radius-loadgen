// Package nas implements the NAS-IP pool that cycles virtual NAS device
// addresses across workers so requests appear to come from many NAS devices.
package nas

import (
	"fmt"
	"net"
	"sync/atomic"
)

// Pool cycles a fixed list of NAS IP addresses in round-robin order.
// It satisfies pool.NASPool via structural typing — no import of that package
// is required to avoid a circular dependency.
// All methods are safe to call from multiple goroutines concurrently.
type Pool struct {
	ips     []net.IP
	counter atomic.Uint64
}

// NewPool parses ips (string representations) and returns a Pool ready for
// use. Returns an error if ips is empty or any entry is not a valid IP.
func NewPool(ips []string) (*Pool, error) {
	if len(ips) == 0 {
		return nil, fmt.Errorf("nas pool: at least one IP address required")
	}
	parsed := make([]net.IP, 0, len(ips))
	for _, s := range ips {
		ip := net.ParseIP(s)
		if ip == nil {
			return nil, fmt.Errorf("nas pool: invalid IP address %q", s)
		}
		// Normalise to 4-byte form; RADIUS NAS-IP-Address is IPv4 only.
		if v4 := ip.To4(); v4 != nil {
			ip = v4
		}
		parsed = append(parsed, ip)
	}
	return &Pool{ips: parsed}, nil
}

// Next returns the next NAS IP address in round-robin order.
// The returned value is a copy; callers must not modify pool internals.
func (p *Pool) Next() net.IP {
	idx := p.counter.Add(1) - 1
	src := p.ips[idx%uint64(len(p.ips))]
	dst := make(net.IP, len(src))
	copy(dst, src)
	return dst
}

// Len returns the number of NAS IPs in the pool.
func (p *Pool) Len() int {
	return len(p.ips)
}
