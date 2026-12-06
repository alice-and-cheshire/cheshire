package netx

// clientaddr.go: the client address behind a reverse proxy (CHESHIRE_TRUSTED_PROXIES). Login
// attempt limits (internal/auth) and station pairing code limits (internal/hub/pairing) count by it.

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
)

// ClientAddr is the client address for limits (login attempts, station pairing codes over the
// stream). Without trusted proxies it is the connection address remote: anyone can set
// X-Forwarded-For. Behind a reverse proxy (Envoy, Traefik) every client arrives from the proxy's
// address and would share one bucket. So a connection from an address in proxies gets
// forwardedFor (the X-Forwarded-For values): from right to left, the first address not in proxies
// is the client (values left of it were set by the client itself).
func ClientAddr(remote string, forwardedFor []string, proxies []netip.Prefix) string {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	if !trusted(host, proxies) {
		return host
	}
	var hops []string
	for _, v := range forwardedFor {
		for _, h := range strings.Split(v, ",") {
			hops = append(hops, strings.TrimSpace(h))
		}
	}
	for i := len(hops) - 1; i >= 0; i-- {
		addr, err := netip.ParseAddr(hops[i])
		if err != nil {
			break // garbage in the chain: trust nothing further left
		}
		if !trusted(addr.String(), proxies) {
			return addr.String()
		}
	}
	return host
}

// trusted reports whether the address is in the proxy list.
func trusted(host string, proxies []netip.Prefix) bool {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range proxies {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// ParseTrustedProxies parses CHESHIRE_TRUSTED_PROXIES: addresses and CIDRs, comma separated.
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.Split(raw, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if !strings.Contains(f, "/") {
			addr, err := netip.ParseAddr(f)
			if err != nil {
				return nil, fmt.Errorf("CHESHIRE_TRUSTED_PROXIES: %q is not an address or CIDR", f)
			}
			out = append(out, netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(f)
		if err != nil {
			return nil, fmt.Errorf("CHESHIRE_TRUSTED_PROXIES: %q is not an address or CIDR", f)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}
