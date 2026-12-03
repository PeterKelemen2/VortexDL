package egress

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestAllowed(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.255.255.254", "::1", // loopback
		"10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.10", // RFC 1918
		"169.254.169.254", "169.254.0.1", "fe80::1", // link-local, cloud metadata
		"100.64.0.1", "100.127.255.254", // CGNAT
		"0.0.0.0", "0.1.2.3", "::", // unspecified / this network
		"224.0.0.1", "239.255.255.250", "ff02::1", "ff05::2", // multicast
		"240.0.0.1", "255.255.255.255", // reserved, broadcast
		"fc00::1", "fd12:3456::1", // unique local
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", // IPv4-mapped
		"::127.0.0.1",                       // IPv4-compatible
		"64:ff9b::7f00:1", "64:ff9b::a00:1", // NAT64 to private
		"64:ff9b:1::1",                         // local-use NAT64
		"2002:7f00:1::1", "2001:0:4136:e378::", // 6to4, Teredo
		"192.0.0.1", "198.18.0.1", "192.0.2.1", "fec0::1",
	}
	for _, s := range blocked {
		if Allowed(netip.MustParseAddr(s)) {
			t.Errorf("%s allowed, want blocked", s)
		}
	}
	allowed := []string{"93.184.216.34", "8.8.8.8", "1.1.1.1", "2606:4700:4700::1111", "2a00:1450:4001::200e",
		"64:ff9b::808:808", "::ffff:8.8.8.8", "172.32.0.1", "100.128.0.1"}
	for _, s := range allowed {
		if !Allowed(netip.MustParseAddr(s)) {
			t.Errorf("%s blocked, want allowed", s)
		}
	}
	if Allowed(netip.Addr{}) {
		t.Error("invalid address allowed")
	}
}

func newProxy(t *testing.T) *Proxy {
	t.Helper()
	p, err := New(false, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}

// connect sends a CONNECT through the proxy and returns the status line and
// the open connection.
func connect(t *testing.T, p *Proxy, auth, target string) (int, net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", p.Addr())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", target, target)
	if auth != "" {
		fmt.Fprintf(c, "Proxy-Authorization: Basic %s\r\n", base64.StdEncoding.EncodeToString([]byte(auth)))
	}
	io.WriteString(c, "\r\n")
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(c)
	res, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, c, br
}

func creds(g *Grant) string {
	u, _ := url.Parse(g.URL())
	pw, _ := u.User.Password()
	return u.User.Username() + ":" + pw
}

func TestProxyRequiresGrant(t *testing.T) {
	p := newProxy(t)
	g := p.Grant()
	if code, _, _ := connect(t, p, "", "example.com:443"); code != http.StatusProxyAuthRequired {
		t.Fatalf("no credentials: %d", code)
	}
	user, _, _ := strings.Cut(creds(g), ":")
	if code, _, _ := connect(t, p, user+":wrong", "example.com:443"); code != http.StatusProxyAuthRequired {
		t.Fatalf("wrong password: %d", code)
	}
	g.Close()
	if code, _, _ := connect(t, p, creds(g), "example.com:443"); code != http.StatusProxyAuthRequired {
		t.Fatalf("revoked grant: %d", code)
	}
}

func TestProxyBlocksPrivateTargets(t *testing.T) {
	// A real listener on loopback: the proxy must refuse it even though it
	// would answer.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "secret") }))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())

	p := newProxy(t)
	g := p.Grant()
	defer g.Close()
	for _, target := range []string{
		"127.0.0.1:" + port,
		"localhost:" + port, // a name that resolves to loopback
		"[::1]:" + port,
		"[::ffff:127.0.0.1]:" + port,
		"169.254.169.254:80",
		"10.0.0.1:80",
		"0.0.0.0:" + port,
	} {
		if code, _, _ := connect(t, p, creds(g), target); code != http.StatusForbidden {
			t.Errorf("CONNECT %s: %d, want 403", target, code)
		}
	}
	n, last := g.Blocked()
	if n < 6 || last == "" {
		t.Fatalf("grant recorded %d blocked connections (last %q)", n, last)
	}

	// Plain-HTTP proxying is checked the same way.
	proxyURL, _ := url.Parse(g.URL())
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}, Timeout: 10 * time.Second}
	res, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || strings.Contains(string(body), "secret") {
		t.Fatalf("plain HTTP to loopback: %d %q", res.StatusCode, body)
	}
}

func TestProxyForwards(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			http.Error(w, "proxy credential leaked upstream", 500)
			return
		}
		io.WriteString(w, "hello "+r.URL.Path)
	}))
	defer srv.Close()
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "tls ok") }))
	defer tlsSrv.Close()

	p := newProxy(t)
	// Treat loopback as public, to exercise the forwarding paths in a test.
	p.allowAddr = func(a netip.Addr) bool { return a.IsLoopback() }
	g := p.Grant()
	defer g.Close()
	proxyURL, _ := url.Parse(g.URL())

	tr := tlsSrv.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(proxyURL)
	client := &http.Client{Transport: tr, Timeout: 10 * time.Second}
	for _, tc := range []struct{ url, want string }{{srv.URL + "/x", "hello /x"}, {tlsSrv.URL, "tls ok"}} {
		res, err := client.Get(tc.url)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || string(body) != tc.want {
			t.Fatalf("%s: %d %q", tc.url, res.StatusCode, body)
		}
	}
	if n, _ := g.Blocked(); n != 0 {
		t.Fatalf("blocked %d allowed connections", n)
	}
}

func TestAllowPrivate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "lan") }))
	defer srv.Close()
	p, err := New(true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	g := p.Grant()
	if code, _, _ := connect(t, p, creds(g), srv.Listener.Addr().String()); code != 200 {
		t.Fatalf("ALLOW_PRIVATE_DOWNLOAD_TARGETS: CONNECT %d", code)
	}
}

func TestCloseDropsTunnels(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			defer c.Close()
			io.Copy(io.Discard, c)
		}
	}()
	p, err := New(true, nil)
	if err != nil {
		t.Fatal(err)
	}
	g := p.Grant()
	code, c, br := connect(t, p, creds(g), ln.Addr().String())
	if code != 200 {
		t.Fatalf("CONNECT %d", code)
	}
	p.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := br.ReadByte(); err == nil {
		t.Fatal("tunnel still open after Close")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("tunnel still open after Close (read timed out)")
	}
}
