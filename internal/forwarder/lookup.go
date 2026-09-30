package forwarder

import (
	"context"
	"errors"
	"net"
	"time"
)

// LookupViaServer returns a hostname resolver that sends DNS queries
// directly to dnsServer (a literal IPv4/IPv6 address; the query port is
// fixed at 53), bypassing the OS resolver and any system DNS cache. It has
// the same signature and semantics as defaultLookupIP: it returns the first
// resolved IP as a string, or an error when the query fails or yields no
// addresses. There is deliberately no fallback to the OS resolver — an
// unreachable or misconfigured server surfaces as a resolution error.
//
// The returned function is safe for concurrent use and never caches: every
// call is a fresh query (caching remains the Forwarder's resolvedIP layer).
func LookupViaServer(dnsServer string) func(host string) (string, error) {
	return lookupViaAddr(net.JoinHostPort(dnsServer, "53"))
}

// lookupViaAddr builds the resolver for a full host:port DNS server
// address. It is unexported so tests can point at a fake DNS server on a
// high loopback port — binding port 53 requires privileges.
func lookupViaAddr(serverAddr string) func(host string) (string, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	resolver := &net.Resolver{
		// PreferGo selects the pure-Go resolver, which speaks DNS directly
		// over the connections Dial provides; combined with the address
		// rewrite below, no system resolver (e.g. mDNSResponder) or system
		// DNS cache is ever consulted.
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			// network is the resolver's choice ("udp"/"tcp"); only the
			// address is rewritten to the configured server.
			return dialer.DialContext(ctx, network, serverAddr)
		},
	}
	return func(host string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		ips, err := resolver.LookupIP(ctx, "ip", host)
		if err != nil {
			return "", err
		}
		if len(ips) == 0 {
			return "", errors.New("forwarder: DNS returned no IP addresses")
		}
		return ips[0].String(), nil
	}
}
