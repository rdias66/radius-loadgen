package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"layeh.com/radius"
	"layeh.com/radius/rfc2865"

	"github.com/rdias66/radius-loadgen/internal/radiusflags"
	"github.com/rdias66/radius-loadgen/internal/testutil"
)

func TestRunLogsInTheUsersOfAFileWithoutADatabase(t *testing.T) {
	const secret = "s"
	srv := testutil.NewServer(t)
	srv.SetReplyFunc(func(request []byte) []byte {
		p, err := radius.Parse(request, []byte(secret))
		if err != nil {
			return nil
		}
		reply, err := p.Response(radius.CodeAccessAccept).Encode()
		if err != nil {
			return nil
		}
		return reply
	})
	host, portText, err := net.SplitHostPort(srv.Addr)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "users.csv")
	if err := os.WriteFile(file, []byte("alice,secret1\nbob,secret2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		srv.WaitForPackets(2, 5*time.Second)
		cancel()
	}()
	err = run(ctx, loadgenConfig{
		host: host, port: port, acctPort: port, secret: secret,
		workers: 1, rps: 50, nasPool: "127.0.0.1",
		users: radiusflags.UserSource{File: file},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}

	if srv.PacketCount() < 2 {
		t.Fatalf("server received %d packets, want at least 2", srv.PacketCount())
	}
	var got []string
	for i := range 2 {
		p, err := radius.Parse(srv.Packet(i), []byte(secret))
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, rfc2865.UserName_GetString(p)+":"+rfc2865.UserPassword_GetString(p))
	}
	slices.Sort(got)
	if want := []string{"alice:secret1", "bob:secret2"}; !slices.Equal(got, want) {
		t.Errorf("logins = %v, want %v", got, want)
	}
}
