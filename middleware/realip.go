// SPDX-License-Identifier: LGPL-3.0-only
// Copyright (C) 2026 Dušan Mitrović

package middleware

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/dusnm/sienna"
	"github.com/dusnm/sienna/audit"
	"github.com/dusnm/sienna/internal/reqinfo"
)

var (
	// ErrUntrustedProxy is the cause of the 403 returned when trusted
	// proxies are configured and a request arrives from another address.
	ErrUntrustedProxy = errors.New("request from an untrusted proxy")
	// ErrNoClientIP is returned when a proxied request carries no usable
	// X-Real-IP or X-Forwarded-For header.
	ErrNoClientIP = errors.New("unable to determine the client IP address from proxy headers")
)

// RealIP resolves the client IP address, available through
// sienna.ClientIP(ctx).
//
// With no trusted proxies, the connection's remote address is used. With
// trusted proxies (addresses or CIDR ranges), the app is assumed to run
// behind them: requests from any other address are rejected with 403, and
// the client address is taken from X-Real-IP or, failing that, the
// right-most X-Forwarded-For entry that is not itself a trusted proxy.
//
// Requests arriving over a unix socket are always treated as coming from
// a trusted proxy, since only a local reverse proxy can reach the socket.
func RealIP(trusted ...netip.Prefix) sienna.Middleware {
	isTrusted := func(a netip.Addr) bool {
		for _, p := range trusted {
			if p.Contains(a) {
				return true
			}
		}

		return false
	}

	return func(next sienna.HandlerFunc) sienna.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			info := reqinfo.From(r.Context())

			remote, unix := remoteAddr(r.RemoteAddr)
			if !unix && !remote.IsValid() {
				return sienna.Internal(errors.New("unparseable remote address " + r.RemoteAddr))
			}

			if !unix && len(trusted) == 0 {
				info.ClientIP = remote
				return next(w, r)
			}

			if !unix && !isTrusted(remote) {
				audit.Record(r.Context(), "proxy.untrusted", audit.Denied, "request from an untrusted proxy")

				return sienna.Wrap(
					errors.Join(ErrUntrustedProxy, errors.New("remote address "+remote.String())),
					http.StatusForbidden,
					"",
				).WithCode("untrusted_proxy")
			}

			client, ok := fromHeaders(r.Header, isTrusted)
			if !ok {
				return sienna.Internal(ErrNoClientIP)
			}

			info.ClientIP = client

			return next(w, r)
		}
	}
}

// remoteAddr parses r.RemoteAddr. Unix socket connections have a
// RemoteAddr of "@" or "".
func remoteAddr(s string) (netip.Addr, bool) {
	if s == "" || s == "@" {
		return netip.Addr{}, true
	}

	host, _, err := net.SplitHostPort(s)
	if err != nil {
		host = s
	}

	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}

	return a.Unmap().WithZone(""), false
}

func fromHeaders(h http.Header, isTrusted func(netip.Addr) bool) (netip.Addr, bool) {
	if v := strings.TrimSpace(h.Get("X-Real-IP")); v != "" {
		if a, err := netip.ParseAddr(v); err == nil {
			return a.Unmap().WithZone(""), true
		}
	}

	var hops []string
	for _, line := range h.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(line, ",")...)
	}

	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return netip.Addr{}, false
		}

		a = a.Unmap().WithZone("")
		if !isTrusted(a) {
			return a, true
		}
	}

	return netip.Addr{}, false
}

// MustParsePrefixes parses addresses ("10.0.0.1") and CIDR ranges
// ("10.0.0.0/8") into prefixes, panicking on invalid input. Use
// ParsePrefixes for configuration read at runtime.
func MustParsePrefixes(s ...string) []netip.Prefix {
	p, err := ParsePrefixes(s...)
	if err != nil {
		panic(err)
	}

	return p
}

// ParsePrefixes parses addresses and CIDR ranges into prefixes.
func ParsePrefixes(s ...string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(s))
	for _, v := range s {
		v = strings.TrimSpace(v)
		if strings.Contains(v, "/") {
			p, err := netip.ParsePrefix(v)
			if err != nil {
				return nil, err
			}

			out = append(out, p.Masked())

			continue
		}

		a, err := netip.ParseAddr(v)
		if err != nil {
			return nil, err
		}

		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}

	return out, nil
}
