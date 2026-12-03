// Package egress is the forward proxy that every yt-dlp run must use. It
// refuses connections to loopback, private, link-local and other internal
// addresses, so a download URL can't be used to reach the LAN, the app
// itself or a cloud metadata service (SSRF).
//
// The check runs on the resolved IP address at dial time (net.Dialer.Control),
// so DNS rebinding and redirects can't get around it: every hop of a redirect
// chain is a new connection through the proxy.
//
// The proxy listens on loopback. Each job gets its own random credential
// (a Grant), which also records what the job tried to reach.
package egress

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// BlockedError is returned when the destination address is not allowed.
type BlockedError struct{ Addr netip.Addr }

func (e *BlockedError) Error() string {
	return fmt.Sprintf("egress: %s is a private or reserved address", e.Addr)
}

// blockedPrefixes are ranges that net/netip's Is* methods don't already cover.
var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8",       // "this network"
		"100.64.0.0/10",   // carrier-grade NAT, also used by Tailscale
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // documentation
		"198.18.0.0/15",   // benchmarking
		"198.51.100.0/24", // documentation
		"203.0.113.0/24",  // documentation
		"240.0.0.0/4",     // reserved, including 255.255.255.255
		"::/96",           // deprecated IPv4-compatible addresses (::a.b.c.d)
		"64:ff9b:1::/48",  // local-use NAT64
		"100::/64",        // discard
		"2001::/32",       // Teredo (embeds an IPv4 address)
		"2001:db8::/32",   // documentation
		"2002::/16",       // 6to4 (embeds an IPv4 address)
		"fec0::/10",       // deprecated site-local
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// Allowed reports whether yt-dlp may connect to addr.
func Allowed(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap() // ::ffff:127.0.0.1 is 127.0.0.1
	if nat64.Contains(addr) {
		// Well-known NAT64: the last 32 bits are the IPv4 destination.
		b := addr.As16()
		return Allowed(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

// Proxy is the loopback forward proxy.
type Proxy struct {
	allowPrivate bool
	log          *slog.Logger
	ln           net.Listener
	srv          *http.Server
	dialer       *net.Dialer
	transport    *http.Transport

	mu     sync.Mutex
	grants map[string]*Grant // by username
	conns  map[net.Conn]struct{}
	closed bool

	// allowAddr overrides Allowed in tests.
	allowAddr func(netip.Addr) bool
}

// New starts the proxy on a random loopback port. With allowPrivate, every
// address is allowed (ALLOW_PRIVATE_DOWNLOAD_TARGETS=true).
func New(allowPrivate bool, log *slog.Logger) (*Proxy, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("egress proxy: %w", err)
	}
	p := &Proxy{
		allowPrivate: allowPrivate,
		log:          log,
		ln:           ln,
		grants:       map[string]*Grant{},
		conns:        map[net.Conn]struct{}{},
		allowAddr:    Allowed,
	}
	p.dialer = &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   p.control,
	}
	p.transport = &http.Transport{
		Proxy:                 nil,
		DialContext:           p.dialer.DialContext,
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	p.srv = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: 30 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	go func() {
		if err := p.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("egress proxy stopped", "err", err)
		}
	}()
	return p, nil
}

// Addr is the proxy's listen address.
func (p *Proxy) Addr() string { return p.ln.Addr().String() }

// Close stops the proxy and drops open tunnels.
func (p *Proxy) Close() error {
	p.mu.Lock()
	p.closed = true
	for c := range p.conns {
		c.Close()
	}
	p.mu.Unlock()
	p.transport.CloseIdleConnections()
	return p.srv.Close()
}

func (p *Proxy) control(_, address string, _ syscall.RawConn) error {
	if p.allowPrivate {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	if !p.allowAddr(addr) {
		return &BlockedError{Addr: addr}
	}
	return nil
}

// Grant is one job's credential for the proxy.
type Grant struct {
	p          *Proxy
	user, pass string

	blocked     atomic.Int64
	mu          sync.Mutex
	lastBlocked string
}

// Grant issues a new credential. Close it when the job ends.
func (p *Proxy) Grant() *Grant {
	g := &Grant{p: p, user: randomHex(8), pass: randomHex(16)}
	p.mu.Lock()
	p.grants[g.user] = g
	p.mu.Unlock()
	return g
}

// URL is the proxy URL with the credential, for yt-dlp's --proxy.
func (g *Grant) URL() string {
	return "http://" + g.user + ":" + g.pass + "@" + g.p.Addr()
}

// Close revokes the credential.
func (g *Grant) Close() {
	g.p.mu.Lock()
	delete(g.p.grants, g.user)
	g.p.mu.Unlock()
}

// Blocked returns how many connections were refused and the last host:port
// that was.
func (g *Grant) Blocked() (int64, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.blocked.Load(), g.lastBlocked
}

func (g *Grant) recordBlocked(target string) {
	g.blocked.Add(1)
	g.mu.Lock()
	g.lastBlocked = target
	g.mu.Unlock()
}

func (p *Proxy) authenticate(r *http.Request) *Grant {
	v, ok := strings.CutPrefix(r.Header.Get("Proxy-Authorization"), "Basic ")
	if !ok {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return nil
	}
	user, pass, ok := strings.Cut(string(raw), ":")
	if !ok {
		return nil
	}
	p.mu.Lock()
	g := p.grants[user]
	p.mu.Unlock()
	if g == nil || subtle.ConstantTimeCompare([]byte(pass), []byte(g.pass)) != 1 {
		return nil
	}
	return g
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g := p.authenticate(r)
	if g == nil {
		w.Header().Set("Proxy-Authenticate", `Basic realm="vortexdl"`)
		http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
		return
	}
	if r.Method == http.MethodConnect {
		p.tunnel(w, r, g)
		return
	}
	if !r.URL.IsAbs() || r.URL.Scheme != "http" {
		http.Error(w, "only absolute http:// URLs and CONNECT are proxied", http.StatusBadRequest)
		return
	}
	p.forward(w, r, g)
}

// failDial answers a failed upstream connection.
func (p *Proxy) failDial(w http.ResponseWriter, g *Grant, target string, err error) {
	var be *BlockedError
	if errors.As(err, &be) {
		g.recordBlocked(target)
		p.log.Warn("egress: blocked connection to a private address", "target", target, "addr", be.Addr.String())
		http.Error(w, "destination address not allowed", http.StatusForbidden)
		return
	}
	http.Error(w, "upstream connection failed", http.StatusBadGateway)
}

func (p *Proxy) tunnel(w http.ResponseWriter, r *http.Request, g *Grant) {
	target := r.Host
	if _, _, err := net.SplitHostPort(target); err != nil {
		http.Error(w, "CONNECT needs host:port", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	upstream, err := p.dialer.DialContext(ctx, "tcp", target)
	cancel()
	if err != nil {
		p.failDial(w, g, target, err)
		return
	}
	client, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		upstream.Close()
		return
	}
	if !p.track(client, upstream) {
		return
	}
	defer p.untrack(client, upstream)
	_ = client.SetDeadline(time.Time{})
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() {
		// rw.Reader may hold bytes the client sent right after CONNECT.
		_, _ = io.Copy(upstream, rw.Reader)
		closeWrite(upstream)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, upstream)
		closeWrite(client)
		done <- struct{}{}
	}()
	<-done
	<-done
}

func closeWrite(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
		return
	}
	_ = c.Close()
}

func (p *Proxy) track(conns ...net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		for _, c := range conns {
			c.Close()
		}
		return false
	}
	for _, c := range conns {
		p.conns[c] = struct{}{}
	}
	return true
}

func (p *Proxy) untrack(conns ...net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range conns {
		c.Close()
		delete(p.conns, c)
	}
}

func (p *Proxy) forward(w http.ResponseWriter, r *http.Request, g *Grant) {
	target := r.URL.Host
	if r.URL.Port() == "" {
		target = net.JoinHostPort(r.URL.Hostname(), "80")
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL = pr.In.URL
			pr.Out.Host = pr.In.Host
			pr.Out.Header.Del("Proxy-Authorization")
			pr.Out.Header.Del("Proxy-Connection")
		},
		Transport: p.transport,
		ErrorLog:  slog.NewLogLogger(p.log.Handler(), slog.LevelDebug),
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			p.failDial(w, g, target, err)
		},
	}
	rp.ServeHTTP(w, r)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
