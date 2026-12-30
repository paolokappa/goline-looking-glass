package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestSafeAddr(t *testing.T) {
	for _, c := range []struct{ q, p, in, want string }{
		{"bgp", "IPv4", "1.1.1.0/24", "1.1.1.0/24"}, {"bgp", "IPv4", " 1.1.1.7/24 ", "1.1.1.0/24"}, {"bgp", "IPv4", "10.1.2.3", "10.1.2.3"},
		{"bgp", "IPv6", "2606:4700::/32", "2606:4700::/32"}, {"advertised-routes", "IPv6", "2001:db8::2", "2001:db8::2"},
		{"ping", "IPv4", "1.1.1.1", "1.1.1.1"}, {"trace", "IPv6", "2606:4700:4700::1111", "2606:4700:4700::1111"}, {"summary", "IPv4", "x;y", ""},
	} {
		if got, err := safeAddr(context.Background(), c.q, c.p, c.in); err != nil || got != c.want {
			t.Errorf("%v: got %q %v", c, got, err)
		}
	}
	bad := []string{"", "extensive", "peer/verbose", "statistics", "community/1", "1.1.1.1;id", "1.1.1.1 | save x", "1.1.1.1\nquit", "-c", "all", "0x7f.1", "1.1.1.1/33", "fe80::1%eth0", "::ffff:10.0.0.1", "$(id)", strings.Repeat("a", 300)}
	for _, q := range []string{"bgp", "advertised-routes", "ping", "trace"} {
		for _, p := range []string{"IPv4", "IPv6"} {
			for _, in := range bad {
				if got, err := safeAddr(context.Background(), q, p, in); err == nil {
					t.Errorf("%s %s %q accepted as %q", q, p, in, got)
				}
			}
		}
	}
	for _, in := range []string{"192.168.1.1", "10.0.0.1", "127.0.0.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "224.0.0.1", "255.255.255.255", "172.16.0.1", "192.0.2.1", "203.0.113.1", "192.88.99.1", "localhost", "1.1.1.0/24"} {
		if got, err := safeAddr(context.Background(), "ping", "IPv4", in); err == nil {
			t.Errorf("ping %q accepted as %q", in, got)
		}
	}
	for _, in := range []string{"::1", "fd00::1", "fe80::1", "64:ff9b::a00:1", "2002:a00:1::1", "ff02::1", "::", "::10.0.0.1", "100::1", "2001:db8::1", "3fff::1", "5f00::1", "4000::1"} {
		if got, err := safeAddr(context.Background(), "trace", "IPv6", in); err == nil {
			t.Errorf("trace %q accepted as %q", in, got)
		}
	}
	if _, err := safeAddr(context.Background(), "bgp", "IPv4", "2606:4700::/32"); err == nil {
		t.Error("wrong family accepted")
	}
}

func TestCommands(t *testing.T) {
	hw, jn := RouterConfig{OSType: "huawei"}, RouterConfig{OSType: "junos"}
	for _, c := range []struct {
		r          RouterConfig
		p, a, want string
	}{
		{hw, "IPv4", "1.1.1.0/24", "display bgp routing-table 1.1.1.0 24"}, {hw, "IPv6", "2606:4700::/32", "display bgp ipv6 routing-table 2606:4700:: 32"},
		{jn, "IPv4", "0.0.0.0/0", "show route table inet.0 0.0.0.0/0 exact"}, {jn, "IPv4", "1.1.1.0/24", "show route table inet.0 1.1.1.0/24"}, {jn, "IPv6", "::/0", "show route table inet6.0 ::/0 exact"},
	} {
		if got, _ := generateCommand("bgp", c.p, c.a, c.r); got != c.want {
			t.Errorf("got %q want %q", got, c.want)
		}
	}
}

func TestClientLimit(t *testing.T) {
	config.Security.RateLimit = RateLimitConfig{WindowMs: 900000, Max: 5}
	n := 0
	for i := 0; i < 50; i++ {
		if allowClient(fmt.Sprintf("2001:db8:1:1::%x", i+1)) { // one /64 = one client
			n++
		}
	}
	if n != 5 || !allowClient("192.0.2.9") || !allowClient("2001:db8:1:2::1") || allowClient("junk") {
		t.Errorf("one client got %d, or another client was refused", n)
	}
}

func TestPoW(t *testing.T) {
	c := generatePowChallenge()
	n, h := 0, ""
	for ; ; n++ {
		if h = sha256hex(fmt.Sprintf("%s:%d", c, n)); strings.HasPrefix(h, "0000") {
			break
		}
	}
	nonce := fmt.Sprint(n)
	if verifyPoW(c+"0", nonce, h) || verifyPoW("a.9999999999.b", nonce, h) || verifyPoW("", "", "") || verifyPoW(c, "x", h) {
		t.Error("a false challenge was accepted")
	}
	if !verifyPoW(c, nonce, h) || verifyPoW(c, nonce, h) {
		t.Error("a challenge must be good once")
	}
}

func TestFullMapsAndSites(t *testing.T) {
	config.Security.RateLimit = RateLimitConfig{WindowMs: 900000, Max: 5}
	n := 0
	for i := 0; i < 200; i++ {
		if allowClient(fmt.Sprintf("2001:db8:77:%x::1", i)) {
			n++
		}
	}
	if n != 20 {
		t.Errorf("one /48 got %d", n)
	}
	for i := 0; i < 30000; i++ {
		if !allowClient(fmt.Sprintf("10.%d.%d.%d", i>>16, i>>8&255, i&255)) {
			t.Fatal("a new client was refused because the map is full")
		}
	}
	if len(clientLimits) > 20000 {
		t.Error("map without a limit")
	}
}

// G1: a router that accepts and says nothing gives its slot back
func TestSilentRouter(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	hostKeyCheck = ssh.InsecureIgnoreHostKey()
	port := l.Addr().(*net.TCPAddr).Port
	for i := 0; i < maxSessions+2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		at := time.Now()
		err := runCommand(ctx, fmt.Sprintf("192.0.2.%d", i), RouterConfig{Connection: ConnectionConfig{Host: "127.0.0.1", Port: port}}, "x", func(string) bool { return true })
		cancel()
		if !errors.Is(err, errRouter) || time.Since(at) > 2*time.Second {
			t.Fatalf("attempt %d: %v after %v", i, err, time.Since(at))
		}
	}
	if v, ok := sshSlots.Load("127.0.0.1"); !ok || len(v.(chan struct{})) != 0 {
		t.Error("slots not given back")
	}
}

// Loading the page again must not refuse the new query because the old one is still ending.
func TestNextQueryWaitsForTheOneBefore(t *testing.T) {
	k, _ := clientKey("192.0.2.77")
	one := clientRouter{k, "127.0.0.1"}
	r := RouterConfig{OSType: "junos"}
	r.Connection.Host, r.Connection.Port = "127.0.0.1", 1 // nobody listens there
	activeClients.Store(one, true)
	time.AfterFunc(400*time.Millisecond, func() { activeClients.Delete(one) })
	at := time.Now()
	if err := runCommand(context.Background(), "192.0.2.77", r, "x", nil); !errors.Is(err, errRouter) || time.Since(at) < 400*time.Millisecond {
		t.Errorf("after the end of the first: %v in %v", err, time.Since(at))
	}
	activeClients.Store(one, true)
	defer activeClients.Delete(one)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := runCommand(ctx, "192.0.2.77", r, "x", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a client that goes away while it waits: %v", err)
	}
}
