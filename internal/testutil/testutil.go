// Package testutil provides shared test helpers used across all test suites:
// a fake UDP RADIUS server that captures received packets for assertion, and
// utilities for synchronising with its goroutine.
package testutil

import (
	"net"
	"sync"
	"testing"
	"time"
)

// Server is a fake UDP RADIUS server that captures raw received packets.
// Create one with NewServer; it is automatically stopped when the test ends.
type Server struct {
	// Addr is the "127.0.0.1:PORT" address to target in tests.
	Addr string

	mu       sync.Mutex
	packets  [][]byte
	response []byte
	replyFn  func(request []byte) []byte
	delay    time.Duration

	conn *net.UDPConn
	done chan struct{}
	wg   sync.WaitGroup
}

// NewServer starts a fake UDP RADIUS server on a random loopback port.
// The server is automatically stopped when tb's cleanup runs.
func NewServer(tb testing.TB) *Server {
	tb.Helper()

	addr, err := net.ResolveUDPAddr("udp", "127.0.0.1:0")
	if err != nil {
		tb.Fatalf("testutil.NewServer: resolve addr: %v", err)
	}

	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		tb.Fatalf("testutil.NewServer: listen: %v", err)
	}

	s := &Server{
		Addr: conn.LocalAddr().String(),
		conn: conn,
		done: make(chan struct{}),
	}

	s.wg.Add(1)
	go s.serve()

	tb.Cleanup(s.stop)
	return s
}

// serve reads UDP packets in a loop until stop is called.
func (s *Server) serve() {
	defer s.wg.Done()

	buf := make([]byte, 4096)
	for {
		n, addr, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			// A closed conn is the normal shutdown path.
			select {
			case <-s.done:
				return
			default:
				return
			}
		}

		pkt := make([]byte, n)
		copy(pkt, buf[:n])

		s.mu.Lock()
		s.packets = append(s.packets, pkt)
		resp, replyFn, delay := s.response, s.replyFn, s.delay
		s.mu.Unlock()

		if replyFn != nil {
			resp = replyFn(pkt)
		}
		if resp == nil {
			continue
		}
		if delay == 0 {
			s.reply(resp, addr)
			continue
		}
		s.wg.Go(func() {
			select {
			case <-time.After(delay):
				s.reply(resp, addr)
			case <-s.done:
			}
		})
	}
}

func (s *Server) reply(resp []byte, addr *net.UDPAddr) {
	s.conn.WriteToUDP(resp, addr) //nolint:errcheck
}

// stop closes the connection and waits for the serve goroutine to exit.
func (s *Server) stop() {
	close(s.done)
	s.conn.Close()
	s.wg.Wait()
}

// SetResponse configures the raw bytes sent as a reply to every received packet.
// Pass nil (the default) to send no response, simulating a dropped packet.
func (s *Server) SetResponse(raw []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.response = raw
}

// PacketCount returns the number of packets received so far.
func (s *Server) PacketCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.packets)
}

// Packet returns the i-th received raw packet (0-indexed).
// It panics if i is out of range — use PacketCount first.
func (s *Server) Packet(i int) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.packets[i]
}

func (s *Server) SetReplyFunc(fn func(request []byte) []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replyFn = fn
}

func (s *Server) SetReplyDelay(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delay = d
}

func (s *Server) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.packets = s.packets[:0]
	s.response = nil
	s.replyFn = nil
	s.delay = 0
}

// WaitForPackets blocks until at least n packets have been received or timeout
// elapses. It returns true if the condition was met, false on timeout.
func (s *Server) WaitForPackets(n int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if s.PacketCount() >= n {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return false
}

// AssertReceived is a test assertion that marks tb as failed if the server has
// not received exactly n packets.
func (s *Server) AssertReceived(tb testing.TB, n int) {
	tb.Helper()
	if got := s.PacketCount(); got != n {
		tb.Errorf("server received %d packets, want %d", got, n)
	}
}
