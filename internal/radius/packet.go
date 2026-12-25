// Package radius wraps RADIUS packet construction and defines the Sender
// interface consumed by worker goroutines. The Message-Authenticator
// HMAC-MD5 computation (CVE-2024-3596 mitigation) is implemented here.
package radius

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"net"
)

// AuthRequest carries the RADIUS attributes required to build an Access-Request.
type AuthRequest struct {
	Username         string
	Password         string
	NASIPAddress     net.IP
	CallingStationID string
	NASPort          uint32
}

// AuthCode is the application-level outcome code of an Access-Request exchange.
// Transport failures (timeout, network error) are reported as errors, not
// AuthCode values.
type AuthCode int

const (
	// AuthUnknown is the zero value; it MUST NOT appear in a result returned
	// by Sender.SendAuth.
	AuthUnknown AuthCode = iota
	// AuthAccepted means the server returned Access-Accept.
	AuthAccepted
	// AuthRejected means the server returned Access-Reject.
	AuthRejected
	// AuthChallenge means the server returned Access-Challenge (EAP).
	// This load generator does not perform EAP; workers treat it as a non-fatal
	// unexpected response.
	AuthChallenge
)

// AuthResult is the application-level result of an Access-Request exchange.
// It carries both the outcome code and, on Access-Accept, the Framed-IP-Address
// assigned by the server so the accounting session can echo it back exactly
// as a real NAS would (required for rlm_sqlippool to release the address).
type AuthResult struct {
	// Code is the server's decision.
	Code AuthCode
	// FramedIP is the IP address assigned by the server on Access-Accept.
	// It is nil for any other outcome.
	FramedIP net.IP
}

// AcctStatusType identifies the RADIUS accounting event type.
type AcctStatusType int

const (
	// AcctStatusUnknown is the zero value; it MUST NOT be used in a sent packet.
	AcctStatusUnknown AcctStatusType = iota
	// AcctStart signals the beginning of a subscriber session.
	AcctStart
	// AcctInterim signals a periodic update during an active session.
	AcctInterim
	// AcctStop signals the end of a subscriber session.
	AcctStop
)

// AcctRequest carries the RADIUS attributes required to build an Accounting-Request.
type AcctRequest struct {
	StatusType       AcctStatusType
	SessionID        string // UUID v4
	Username         string
	NASIPAddress     net.IP
	CallingStationID string
	FramedIPAddress  net.IP
	InputOctets      uint32
	OutputOctets     uint32
	SessionTime      uint32 // seconds elapsed since session start
}

// ComputeMessageAuthenticator computes the HMAC-MD5 Message-Authenticator
// signature over an already-encoded RADIUS packet keyed with the shared secret.
//
// The caller MUST follow this exact sequence (RFC 3579 + CVE-2024-3596):
//  1. Set a 16-byte zero placeholder with rfc2869.MessageAuthenticator_Set
//  2. Encode the full packet with packet.Encode()
//  3. Call ComputeMessageAuthenticator(encoded, secret) — this function
//  4. Write the returned signature back with rfc2869.MessageAuthenticator_Set
//  5. Send — do NOT re-encode after step 4
//
// Deviating from this sequence produces a signature that FreeRADIUS silently drops.
func ComputeMessageAuthenticator(encodedPacket, secret []byte) []byte {
	mac := hmac.New(md5.New, secret)
	mac.Write(encodedPacket)
	return mac.Sum(nil)
}

// Sender sends RADIUS authentication and accounting requests to a target server.
// All methods MUST be safe to call from multiple goroutines concurrently.
type Sender interface {
	// SendAuth sends an Access-Request and returns the server's decision.
	// A non-nil error indicates a transport failure (timeout, network error).
	// An Access-Reject is NOT an error — inspect AuthResult.Code.
	// On Access-Accept, AuthResult.FramedIP is populated from the server's reply.
	SendAuth(ctx context.Context, req AuthRequest) (AuthResult, error)

	// SendAcct sends an Accounting-Request to the accounting port.
	// A non-nil error indicates a transport failure; a nil error means the
	// server acknowledged the packet with Accounting-Response.
	SendAcct(ctx context.Context, req AcctRequest) error
}
