package radius_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"testing"

	layeh "layeh.com/radius"
	"layeh.com/radius/rfc2865"
	"layeh.com/radius/rfc2869"

	"github.com/rdias66/radius-loadgen/internal/radius"
)

// TestComputeMessageAuthenticator is the table-driven test pattern for this project.
// It is also the single most critical correctness test in the codebase:
// a wrong Message-Authenticator causes FreeRADIUS to silently drop the packet.
func TestComputeMessageAuthenticator(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		packet []byte
		secret []byte
	}{
		{
			name:   "all-zero packet with short secret",
			packet: make([]byte, 20),
			secret: []byte("secret"),
		},
		{
			name:   "production dev secret",
			packet: bytes.Repeat([]byte{0xAB}, 40),
			secret: []byte("localtesting123"),
		},
		{
			name:   "single-byte packet",
			packet: []byte{0x01},
			secret: []byte("s"),
		},
		{
			name:   "empty packet",
			packet: []byte{},
			secret: []byte("localtesting123"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := radius.ComputeMessageAuthenticator(tt.packet, tt.secret)

			// HMAC-MD5 always produces exactly 16 bytes.
			if len(got) != 16 {
				t.Fatalf("len = %d, want 16", len(got))
			}

			// Idempotent: identical inputs must always produce identical output.
			got2 := radius.ComputeMessageAuthenticator(tt.packet, tt.secret)
			if !bytes.Equal(got, got2) {
				t.Error("not idempotent: same inputs produced different outputs")
			}

			// Cross-check against an independent HMAC-MD5 computation.
			h := hmac.New(md5.New, tt.secret)
			h.Write(tt.packet)
			want := h.Sum(nil)
			if !bytes.Equal(got, want) {
				t.Errorf("got  %x\nwant %x", got, want)
			}

			// Sensitivity: a different secret must produce a different result.
			other := radius.ComputeMessageAuthenticator(tt.packet, []byte("different-secret-xyz"))
			if bytes.Equal(got, other) {
				t.Error("different secret produced the same authenticator")
			}
		})
	}
}

// TestComputeMessageAuthenticator_PacketSensitivity verifies that a single-byte
// change in the packet changes the output (basic avalanche check).
func TestComputeMessageAuthenticator_PacketSensitivity(t *testing.T) {
	t.Parallel()

	pkt := make([]byte, 40)
	secret := []byte("localtesting123")

	base := radius.ComputeMessageAuthenticator(pkt, secret)

	modified := make([]byte, len(pkt))
	copy(modified, pkt)
	modified[0] ^= 0x01

	got := radius.ComputeMessageAuthenticator(modified, secret)
	if bytes.Equal(base, got) {
		t.Error("flipping one bit in the packet did not change the authenticator")
	}
}

// TestComputeMessageAuthenticator_RealPacket tests the complete
// encode → sign → verify flow using a real layeh.com/radius-encoded
// Access-Request. This mirrors the exact production code path.
func TestComputeMessageAuthenticator_RealPacket(t *testing.T) {
	t.Parallel()

	secret := []byte("localtesting123")

	// Step 1 — build a real Access-Request with a zero placeholder.
	pkt := layeh.New(layeh.CodeAccessRequest, secret)
	if err := rfc2865.UserName_SetString(pkt, "testuser"); err != nil {
		t.Fatalf("set UserName: %v", err)
	}
	if err := rfc2865.UserPassword_SetString(pkt, "testpass"); err != nil {
		t.Fatalf("set UserPassword: %v", err)
	}
	if err := rfc2869.MessageAuthenticator_Set(pkt, make([]byte, 16)); err != nil {
		t.Fatalf("set zero placeholder: %v", err)
	}

	// Step 2 — encode.
	encoded, err := pkt.Encode()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	// Step 3 — compute signature over the encoded packet.
	sig := radius.ComputeMessageAuthenticator(encoded, secret)

	if len(sig) != 16 {
		t.Fatalf("len(sig) = %d, want 16", len(sig))
	}

	// Cross-check against independent HMAC-MD5.
	h := hmac.New(md5.New, secret)
	h.Write(encoded)
	want := h.Sum(nil)
	if !bytes.Equal(sig, want) {
		t.Errorf("sig mismatch:\n  got  %x\n  want %x", sig, want)
	}

	// Step 4 — write sig back into the packet.
	if err := rfc2869.MessageAuthenticator_Set(pkt, sig); err != nil {
		t.Fatalf("write sig back: %v", err)
	}

	// Verify the stored attribute matches what we computed.
	stored, err := rfc2869.MessageAuthenticator_Lookup(pkt)
	if err != nil {
		t.Fatalf("lookup stored sig: %v", err)
	}
	if !bytes.Equal(stored, sig) {
		t.Errorf("round-trip failed:\n  stored %x\n  want   %x", stored, sig)
	}
}
