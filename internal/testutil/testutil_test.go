package testutil_test

import (
	"net"
	"testing"
	"time"

	"github.com/rdias66/radius-loadgen/internal/testutil"
)

// sendAndAck sends payload to srv and blocks until the server echoes back resp,
// ensuring the packet has been processed before any assertion runs.
func sendAndAck(t testing.TB, conn net.Conn, payload, ack []byte) {
	t.Helper()

	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write payload: %v", err)
	}

	buf := make([]byte, len(ack)+4)
	conn.SetDeadline(time.Now().Add(time.Second)) //nolint:errcheck
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read ack: %v", err)
	}
	if string(buf[:n]) != string(ack) {
		t.Fatalf("got ack %q, want %q", buf[:n], ack)
	}
	conn.SetDeadline(time.Time{}) //nolint:errcheck // reset deadline
}

// TestNewServer_CapturesPacket verifies that a sent UDP packet is received and
// stored, and that SetResponse delivers a reply.
func TestNewServer_CapturesPacket(t *testing.T) {
	t.Parallel()

	srv := testutil.NewServer(t)
	srv.SetResponse([]byte("ack"))

	conn, err := net.Dial("udp", srv.Addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	payload := []byte("hello radius")
	sendAndAck(t, conn, payload, []byte("ack"))

	srv.AssertReceived(t, 1)

	got := srv.Packet(0)
	if string(got) != string(payload) {
		t.Errorf("captured %q, want %q", got, payload)
	}
}

// TestNewServer_MultiplePackets verifies sequential packet capture.
func TestNewServer_MultiplePackets(t *testing.T) {
	t.Parallel()

	srv := testutil.NewServer(t)
	srv.SetResponse([]byte("ack"))

	conn, err := net.Dial("udp", srv.Addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	const n = 5
	for i := 0; i < n; i++ {
		sendAndAck(t, conn, []byte("pkt"), []byte("ack"))
	}

	srv.AssertReceived(t, n)
}

// TestServer_Reset verifies that Reset clears captured packets and response.
func TestServer_Reset(t *testing.T) {
	t.Parallel()

	srv := testutil.NewServer(t)
	srv.SetResponse([]byte("ack"))

	conn, err := net.Dial("udp", srv.Addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	sendAndAck(t, conn, []byte("first"), []byte("ack"))
	srv.AssertReceived(t, 1)

	srv.Reset()
	srv.AssertReceived(t, 0)

	// After Reset, response is nil — server no longer replies.
	// Use WaitForPackets to synchronise instead of ack.
	if _, err := conn.Write([]byte("second")); err != nil {
		t.Fatalf("write after reset: %v", err)
	}
	if !srv.WaitForPackets(1, time.Second) {
		t.Fatal("packet after Reset not received within 1s")
	}
	srv.AssertReceived(t, 1)
}

// TestServer_NoResponse verifies the default no-reply behaviour (dropped packet
// simulation) and that WaitForPackets returns true once the packet arrives.
func TestServer_NoResponse(t *testing.T) {
	t.Parallel()

	srv := testutil.NewServer(t) // no SetResponse → no reply

	conn, err := net.Dial("udp", srv.Addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if _, err := conn.Write([]byte("fire-and-forget")); err != nil {
		t.Fatalf("write: %v", err)
	}

	if !srv.WaitForPackets(1, time.Second) {
		t.Fatal("packet not received within 1s")
	}
	srv.AssertReceived(t, 1)
}

// TestServer_WaitForPackets_Timeout verifies that WaitForPackets returns false
// when no packet arrives within the deadline.
func TestServer_WaitForPackets_Timeout(t *testing.T) {
	t.Parallel()

	srv := testutil.NewServer(t)

	if srv.WaitForPackets(1, 20*time.Millisecond) {
		t.Error("WaitForPackets returned true with no packets sent")
	}
}
