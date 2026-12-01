package discovery

import (
	"context"
	"errors"
	"net/netip"
	"sync"
)

// nonPublicPrefixes lists the IPv4 ranges that PublicAddress refuses on top
// of the checks of netip.Addr: the "this network" block and the shared
// address space of carrier-grade NAT.
var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
}

// errRefused is returned by requestGuard.check when a host resolves to an
// address that is not allowed.
var errRefused = errors.New("discovery: host resolves to a private address")

// errUnresolved is returned by requestGuard.check when a host does not
// resolve to any address.
var errUnresolved = errors.New("discovery: host could not be resolved")

// PublicAddress reports whether addr may be contacted during discovery. It
// returns false for private (RFC 1918 and IPv6 ULA), loopback, link-local
// (unicast and multicast) and unspecified addresses, for 0.0.0.0/8 and for
// the carrier-grade NAT range 100.64.0.0/10. IPv4-mapped IPv6 addresses are
// unmapped before the checks.
func PublicAddress(addr netip.Addr) bool {
	addr = addr.Unmap()

	if !addr.IsValid() ||
		addr.IsPrivate() ||
		addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsUnspecified() {
		return false
	}

	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}

	return true
}

// verdict is the outcome of the last check of a host.
type verdict int

const (
	// The zero verdict, left unnamed, means the host was never checked.
	_ verdict = iota

	// verdictPermitted means every address of the host is allowed.
	verdictPermitted

	// verdictRefused means an address of the host is not allowed.
	verdictRefused

	// verdictUnresolved means the host did not resolve to any address.
	verdictUnresolved
)

// decision is the cached outcome of the check of a host.
type decision struct {
	// verdict is the outcome of the check.
	verdict verdict

	// addrs holds the checked addresses of a permitted host.
	addrs []netip.Addr
}

// requestGuard decides whether a host may be contacted, and returns the
// addresses that it checked so that the caller dials only those. It caches
// its decisions for the life of one discovery run.
type requestGuard struct {
	// allow reports whether an address may be contacted.
	allow func(netip.Addr) bool

	// resolve returns the addresses of a host name.
	resolve func(ctx context.Context, host string) ([]netip.Addr, error)

	// mu guards decisions.
	mu sync.Mutex

	// decisions holds the outcome of the last check of each host.
	decisions map[string]decision
}

// newRequestGuard creates a guard with the given address check and resolver.
func newRequestGuard(
	allow func(netip.Addr) bool,
	resolve func(ctx context.Context, host string) ([]netip.Addr, error),
) *requestGuard {
	return &requestGuard{
		allow:     allow,
		resolve:   resolve,
		decisions: make(map[string]decision),
	}
}

// check returns the addresses that the caller may dial for host. An IP
// literal is checked as is; a name is resolved first. It returns errRefused
// when any address fails the allow check, and errUnresolved when the host
// does not resolve or resolves to no address.
//
// Permitted and refused hosts are cached, so every connection to a host uses
// the addresses checked first. A host that did not resolve is checked again
// on the next call. Since the caller dials only the returned addresses, a
// DNS answer that changes after the check (DNS rebinding) cannot redirect a
// connection to an address that was not checked.
func (g *requestGuard) check(ctx context.Context, host string) ([]netip.Addr, error) {
	g.mu.Lock()
	cached, ok := g.decisions[host]
	g.mu.Unlock()

	if ok {
		switch cached.verdict {
		case verdictPermitted:
			return cached.addrs, nil
		case verdictRefused:
			return nil, errRefused
		}
	}

	addrs, err := g.addresses(ctx, host)
	if err != nil || len(addrs) == 0 {
		g.store(host, decision{verdict: verdictUnresolved})
		return nil, errUnresolved
	}

	for _, addr := range addrs {
		if !g.allow(addr) {
			g.store(host, decision{verdict: verdictRefused})
			return nil, errRefused
		}
	}

	g.store(host, decision{verdict: verdictPermitted, addrs: addrs})

	return addrs, nil
}

// verdictOf returns the outcome of the last check of host.
func (g *requestGuard) verdictOf(host string) verdict {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.decisions[host].verdict
}

// store records the decision for host. A refusal is final for the run, so a
// later answer of the resolver cannot turn a refused host into a permitted
// one.
func (g *requestGuard) store(host string, d decision) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.decisions[host].verdict == verdictRefused {
		return
	}

	g.decisions[host] = d
}

// addresses returns the address of an IP literal, or resolves a host name.
func (g *requestGuard) addresses(ctx context.Context, host string) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr}, nil
	}

	return g.resolve(ctx, host)
}
