// Package auth handles sessions, the session cookie, client identification
// behind reverse proxies, and login throttling.
package auth

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// ClientInfo describes where a request came from.
type ClientInfo struct {
	// IP is the client's address: the connection's peer, or the address a
	// trusted proxy reported.
	IP netip.Addr
	// Secure is true if the client used HTTPS: directly, or to a trusted
	// proxy that said so in X-Forwarded-Proto.
	Secure bool
}

// ProxyResolver works out ClientInfo, believing X-Forwarded-* headers only
// when they come from a trusted proxy.
type ProxyResolver struct {
	Trusted []netip.Prefix
}

func (p ProxyResolver) trusted(a netip.Addr) bool {
	for _, pr := range p.Trusted {
		if pr.Contains(a) {
			return true
		}
	}
	return false
}

// Resolve returns the ClientInfo for r.
//
// X-Forwarded-For is read from right to left: each trusted proxy appends the
// address it received the request from, so the first address that isn't a
// trusted proxy is the client. Entries further left were written by the
// client itself and can't be believed.
func (p ProxyResolver) Resolve(r *http.Request) ClientInfo {
	peer := parseHostAddr(r.RemoteAddr)
	ci := ClientInfo{IP: peer, Secure: r.TLS != nil}
	if !peer.IsValid() || !p.trusted(peer) {
		return ci
	}
	if hops := forwardedFor(r.Header); len(hops) > 0 {
		// An unparsable entry stops the walk; the last good address seen
		// (or the peer itself) is used, never an entry left of the bad one.
		var client netip.Addr
		for i := len(hops) - 1; i >= 0; i-- {
			if !hops[i].IsValid() {
				break
			}
			client = hops[i]
			if !p.trusted(hops[i]) {
				break
			}
		}
		if client.IsValid() {
			ci.IP = client
		}
	}
	if proto := firstValue(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		ci.Secure = strings.EqualFold(proto, "https")
	}
	return ci
}

func forwardedFor(h http.Header) []netip.Addr {
	var out []netip.Addr
	for _, line := range h.Values("X-Forwarded-For") {
		for _, part := range strings.Split(line, ",") {
			out = append(out, parseHostAddr(strings.TrimSpace(part)))
		}
	}
	return out
}

// firstValue returns the first comma-separated value. The outermost proxy
// (the one the client talked to) writes the first X-Forwarded-Proto entry.
func firstValue(s string) string {
	v, _, _ := strings.Cut(s, ",")
	return strings.TrimSpace(v)
}

// parseHostAddr accepts "ip", "ip:port" and "[ipv6]:port".
func parseHostAddr(s string) netip.Addr {
	if a, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil {
		return a.Unmap()
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		if a, err := netip.ParseAddr(host); err == nil {
			return a.Unmap()
		}
	}
	return netip.Addr{}
}

type clientInfoKey struct{}

// WithClientInfo returns a context carrying ci.
func WithClientInfo(ctx context.Context, ci ClientInfo) context.Context {
	return context.WithValue(ctx, clientInfoKey{}, ci)
}

// ClientInfoFrom returns the ClientInfo stored by the ClientInfo middleware.
func ClientInfoFrom(ctx context.Context) ClientInfo {
	ci, _ := ctx.Value(clientInfoKey{}).(ClientInfo)
	return ci
}

// Middleware stores the resolved ClientInfo in the request context.
func (p ProxyResolver) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(WithClientInfo(r.Context(), p.Resolve(r))))
	})
}
