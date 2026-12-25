// sender.go implements the Sender interface using the layeh.com/radius UDP
// transport. A single Client may be shared across multiple worker goroutines.
package radius

import (
	"context"
	"fmt"
	"time"

	layehradius "layeh.com/radius"
	"layeh.com/radius/rfc2865"
	"layeh.com/radius/rfc2866"
	"layeh.com/radius/rfc2869"
)

// Client implements Sender using layeh.com/radius.
// Create with NewClient; safe to share across goroutines.
type Client struct {
	authAddr string // "host:authPort"
	acctAddr string // "host:acctPort"
	secret   []byte
	timeout  time.Duration
}

// NewClient returns a Client targeting the RADIUS server at host with the
// given auth and accounting ports. timeout is the per-request deadline applied
// on top of any parent context deadline.
func NewClient(host string, authPort, acctPort int, secret string, timeout time.Duration) *Client {
	return &Client{
		authAddr: fmt.Sprintf("%s:%d", host, authPort),
		acctAddr: fmt.Sprintf("%s:%d", host, acctPort),
		secret:   []byte(secret),
		timeout:  timeout,
	}
}

// SendAuth builds and sends an Access-Request and returns the server's
// decision. The Message-Authenticator attribute is computed per RFC 3579
// (CVE-2024-3596 mitigation). A non-nil error indicates a transport failure;
// Access-Reject is returned as AuthRejected, not as an error.
func (c *Client) SendAuth(ctx context.Context, req AuthRequest) (AuthResult, error) {
	pkt := layehradius.New(layehradius.CodeAccessRequest, c.secret)

	if err := rfc2865.UserName_SetString(pkt, req.Username); err != nil {
		return AuthResult{Code: AuthUnknown}, fmt.Errorf("set UserName: %w", err)
	}
	if err := rfc2865.UserPassword_SetString(pkt, req.Password); err != nil {
		return AuthResult{Code: AuthUnknown}, fmt.Errorf("set UserPassword: %w", err)
	}
	if req.NASIPAddress != nil {
		if err := rfc2865.NASIPAddress_Set(pkt, req.NASIPAddress); err != nil {
			return AuthResult{Code: AuthUnknown}, fmt.Errorf("set NASIPAddress: %w", err)
		}
	}
	if req.CallingStationID != "" {
		if err := rfc2865.CallingStationID_SetString(pkt, req.CallingStationID); err != nil {
			return AuthResult{Code: AuthUnknown}, fmt.Errorf("set CallingStationID: %w", err)
		}
	}
	if err := rfc2865.NASPort_Set(pkt, rfc2865.NASPort(req.NASPort)); err != nil {
		return AuthResult{Code: AuthUnknown}, fmt.Errorf("set NASPort: %w", err)
	}

	// CVE-2024-3596: set zero placeholder → encode → sign → do NOT re-encode.
	if err := rfc2869.MessageAuthenticator_Set(pkt, make([]byte, 16)); err != nil {
		return AuthResult{Code: AuthUnknown}, fmt.Errorf("set MessageAuthenticator placeholder: %w", err)
	}
	encoded, err := pkt.Encode()
	if err != nil {
		return AuthResult{Code: AuthUnknown}, fmt.Errorf("encode packet: %w", err)
	}
	sig := ComputeMessageAuthenticator(encoded, c.secret)
	if err := rfc2869.MessageAuthenticator_Set(pkt, sig); err != nil {
		return AuthResult{Code: AuthUnknown}, fmt.Errorf("set MessageAuthenticator sig: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	resp, err := layehradius.DefaultClient.Exchange(reqCtx, pkt, c.authAddr)
	if err != nil {
		return AuthResult{Code: AuthUnknown}, fmt.Errorf("exchange: %w", err)
	}

	switch resp.Code {
	case layehradius.CodeAccessAccept:
		framedIP := rfc2865.FramedIPAddress_Get(resp)
		return AuthResult{Code: AuthAccepted, FramedIP: framedIP}, nil
	case layehradius.CodeAccessReject:
		return AuthResult{Code: AuthRejected}, nil
	case layehradius.CodeAccessChallenge:
		return AuthResult{Code: AuthChallenge}, nil
	default:
		return AuthResult{Code: AuthUnknown}, fmt.Errorf("unexpected response code: %d", resp.Code)
	}
}

// SendAcct sends an Accounting-Request to the accounting port and waits for
// Accounting-Response acknowledgement. A nil error means the server acked.
func (c *Client) SendAcct(ctx context.Context, req AcctRequest) error {
	pkt := layehradius.New(layehradius.CodeAccountingRequest, c.secret)

	var statusType rfc2866.AcctStatusType
	switch req.StatusType {
	case AcctStart:
		statusType = rfc2866.AcctStatusType_Value_Start
	case AcctInterim:
		statusType = rfc2866.AcctStatusType_Value_InterimUpdate
	case AcctStop:
		statusType = rfc2866.AcctStatusType_Value_Stop
	default:
		return fmt.Errorf("unknown acct status type: %d", req.StatusType)
	}

	if err := rfc2866.AcctStatusType_Set(pkt, statusType); err != nil {
		return fmt.Errorf("set AcctStatusType: %w", err)
	}
	if err := rfc2866.AcctSessionID_SetString(pkt, req.SessionID); err != nil {
		return fmt.Errorf("set AcctSessionID: %w", err)
	}
	if err := rfc2865.UserName_SetString(pkt, req.Username); err != nil {
		return fmt.Errorf("set UserName: %w", err)
	}
	if req.NASIPAddress != nil {
		if err := rfc2865.NASIPAddress_Set(pkt, req.NASIPAddress); err != nil {
			return fmt.Errorf("set NASIPAddress: %w", err)
		}
	}
	if req.CallingStationID != "" {
		if err := rfc2865.CallingStationID_SetString(pkt, req.CallingStationID); err != nil {
			return fmt.Errorf("set CallingStationID: %w", err)
		}
	}
	if req.FramedIPAddress != nil {
		if err := rfc2865.FramedIPAddress_Set(pkt, req.FramedIPAddress); err != nil {
			return fmt.Errorf("set FramedIPAddress: %w", err)
		}
	}
	if err := rfc2866.AcctInputOctets_Set(pkt, rfc2866.AcctInputOctets(req.InputOctets)); err != nil {
		return fmt.Errorf("set AcctInputOctets: %w", err)
	}
	if err := rfc2866.AcctOutputOctets_Set(pkt, rfc2866.AcctOutputOctets(req.OutputOctets)); err != nil {
		return fmt.Errorf("set AcctOutputOctets: %w", err)
	}
	if err := rfc2866.AcctSessionTime_Set(pkt, rfc2866.AcctSessionTime(req.SessionTime)); err != nil {
		return fmt.Errorf("set AcctSessionTime: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	resp, err := layehradius.DefaultClient.Exchange(reqCtx, pkt, c.acctAddr)
	if err != nil {
		return fmt.Errorf("exchange: %w", err)
	}
	if resp.Code != layehradius.CodeAccountingResponse {
		return fmt.Errorf("unexpected accounting response code: %d", resp.Code)
	}
	return nil
}
