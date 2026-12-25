package main

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"time"

	"layeh.com/radius"
	"layeh.com/radius/rfc2865"
	"layeh.com/radius/rfc2869"

	radiuspkg "github.com/rdias66/radius-loadgen/internal/radius"
	"github.com/rdias66/radius-loadgen/internal/radiusflags"
)

const replyTimeout = 5 * time.Second

func main() {
	var host, secret, variant, user, password string
	var port int
	radiusflags.Register(flag.CommandLine, &host, &secret, os.Getenv)
	flag.IntVar(&port, "port", 1812, "RADIUS authentication port")
	flag.StringVar(&variant, "variant", "valid", "Message-Authenticator: valid|corrupted|missing")
	flag.StringVar(&user, "user", "loaduser0001", "subscriber user name")
	flag.StringVar(&password, "password", "testpass", "subscriber password")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	reply, err := send(net.JoinHostPort(host, fmt.Sprint(port)), variant, user, password, []byte(secret))
	if err != nil {
		log.Error("request failed", "variant", variant, "error", err)
		os.Exit(1)
	}
	log.Info("request sent", "message_authenticator", variant, "reply", reply, "waited", replyTimeout.String())
}

func accessRequest(variant, user, password string, secret []byte) ([]byte, error) {
	pkt := radius.New(radius.CodeAccessRequest, secret)
	if err := rfc2865.UserName_SetString(pkt, user); err != nil {
		return nil, fmt.Errorf("set User-Name: %w", err)
	}
	if err := rfc2865.UserPassword_SetString(pkt, password); err != nil {
		return nil, fmt.Errorf("set User-Password: %w", err)
	}
	switch variant {
	case "missing":
	case "valid", "corrupted":
		if err := sign(pkt, secret, variant == "corrupted"); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unknown variant %q", variant)
	}
	raw, err := pkt.Encode()
	if err != nil {
		return nil, fmt.Errorf("encode packet: %w", err)
	}
	return raw, nil
}

func sign(pkt *radius.Packet, secret []byte, corrupt bool) error {
	if err := rfc2869.MessageAuthenticator_Set(pkt, make([]byte, 16)); err != nil {
		return fmt.Errorf("set Message-Authenticator placeholder: %w", err)
	}
	unsigned, err := pkt.Encode()
	if err != nil {
		return fmt.Errorf("encode unsigned packet: %w", err)
	}
	signature := radiuspkg.ComputeMessageAuthenticator(unsigned, secret)
	if corrupt {
		signature[0] ^= 0xff
	}
	if err := rfc2869.MessageAuthenticator_Set(pkt, signature); err != nil {
		return fmt.Errorf("set Message-Authenticator: %w", err)
	}
	return nil
}

func send(addr, variant, user, password string, secret []byte) (reply string, err error) {
	raw, err := accessRequest(variant, user, password, secret)
	if err != nil {
		return "", fmt.Errorf("build %s request: %w", variant, err)
	}
	conn, err := net.Dial("udp", addr)
	if err != nil {
		return "", fmt.Errorf("dial %s: %w", addr, err)
	}
	defer func() {
		if cerr := conn.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("close socket: %w", cerr))
		}
	}()
	if err := conn.SetDeadline(time.Now().Add(replyTimeout)); err != nil {
		return "", fmt.Errorf("set deadline: %w", err)
	}
	if _, err := conn.Write(raw); err != nil {
		return "", fmt.Errorf("send request: %w", err)
	}
	buf := make([]byte, radius.MaxPacketLength)
	n, err := conn.Read(buf)
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "none", nil
	}
	if err != nil {
		return "", fmt.Errorf("read reply: %w", err)
	}
	resp, err := radius.Parse(buf[:n], secret)
	if err != nil {
		return "", fmt.Errorf("parse reply: %w", err)
	}
	return resp.Code.String(), nil
}
