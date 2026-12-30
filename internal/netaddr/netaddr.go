// Package netaddr tells addresses on the internet from private ones, so nobody can use the server to reach the network
// it's on.
package netaddr

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Ranges that aren't on the internet, or that lead to addresses that aren't, beyond those netip knows.
var special = func() (out []netip.Prefix) {
	for _, p := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.88.99.0/24", "198.18.0.0/15", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "2001::/23", "2002::/16", "fec0::/10"} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

// Public is whether an address is on the internet.
func Public(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range special {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Network is what one stranger is taken to have: an IPv4 address, or the /64 of an IPv6 one, since whoever has one
// address there has them all.
func Network(ip netip.Addr) netip.Prefix {
	ip = ip.Unmap().WithZone("")
	bits := 32
	if ip.Is6() {
		bits = 64
	}
	p, _ := ip.Prefix(bits)
	return p
}

// LocalBase is the address a request reached the server at, such as http://localhost:8080, when it came from the same
// machine without https. Behind most home routers, that machine can't reach the server's public name, so this is what
// works there. Otherwise it's empty.
func LocalBase(r *http.Request) string {
	if r.TLS != nil {
		return ""
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if ip, err := netip.ParseAddr(host); host == "localhost" || strings.HasSuffix(host, ".localhost") || err == nil && ip.IsLoopback() {
		return "http://" + r.Host
	}
	return ""
}
