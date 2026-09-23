package main

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

// remoteAddrToken in TRUSTED_PROXIES trusts each request's own socket peer.
const remoteAddrToken = "REMOTE_ADDR"

// trustedProxies are the peers whose forwarded headers name the client.
type trustedProxies struct {
	prefixes   []netip.Prefix
	remoteAddr bool
}

// forPeer is what one request trusts: the listed prefixes, plus the peer's
// own address when REMOTE_ADDR is set. The shared list is never appended to.
func (t trustedProxies) forPeer(peer netip.Addr) []netip.Prefix {
	if !t.remoteAddr {
		return t.prefixes
	}

	return append(slices.Clip(t.prefixes), netip.PrefixFrom(peer, peer.BitLen()))
}

// parseTrustedProxies reads TRUSTED_PROXIES: comma-separated CIDRs, bare IPs
// or REMOTE_ADDR. Any entry it cannot read is an error, never a silently
// narrower list.
func parseTrustedProxies(value string) (trustedProxies, error) {
	var trusted trustedProxies
	if strings.TrimSpace(value) == "" {
		return trusted, nil
	}

	for _, entry := range strings.Split(value, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			return trustedProxies{}, fmt.Errorf("TRUSTED_PROXIES has an empty entry in %q", value)
		}
		if entry == remoteAddrToken {
			trusted.remoteAddr = true

			continue
		}

		var prefix netip.Prefix
		if strings.Contains(entry, "/") {
			p, err := netip.ParsePrefix(entry)
			if err != nil {
				return trustedProxies{}, fmt.Errorf("TRUSTED_PROXIES entry %q is not a CIDR, an IP address or REMOTE_ADDR", entry)
			}
			if p != p.Masked() {
				return trustedProxies{}, fmt.Errorf("TRUSTED_PROXIES entry %q has host bits set; did you mean %s?", entry, p.Masked())
			}
			prefix = p
		} else {
			addr, err := netip.ParseAddr(entry)
			if err != nil {
				return trustedProxies{}, fmt.Errorf("TRUSTED_PROXIES entry %q is not a CIDR, an IP address or REMOTE_ADDR", entry)
			}
			// PrefixFrom drops the zone, so it is refused here.
			if addr.Zone() != "" {
				return trustedProxies{}, fmt.Errorf("TRUSTED_PROXIES entry %q must not carry a zone", entry)
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		if prefix.Addr().Zone() != "" {
			return trustedProxies{}, fmt.Errorf("TRUSTED_PROXIES entry %q must not carry a zone", entry)
		}
		if prefix.Addr().Is4In6() {
			return trustedProxies{}, fmt.Errorf("TRUSTED_PROXIES entry %q is IPv4-mapped; write it as IPv4", entry)
		}

		trusted.prefixes = append(trusted.prefixes, prefix)
	}

	return trusted, nil
}

func trustedAddr(addr netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}

	return false
}

// forwardedAddr reads one X-Forwarded-For hop: a bare IP, optionally with a
// port, IPv6 optionally bracketed.
func forwardedAddr(hop string) (netip.Addr, bool) {
	hop = strings.TrimSpace(hop)
	if addr, err := netip.ParseAddr(hop); err == nil {
		return addr.Unmap(), addr.Zone() == ""
	}
	if addrPort, err := netip.ParseAddrPort(hop); err == nil {
		return addrPort.Addr().Unmap(), addrPort.Addr().Zone() == ""
	}
	if strings.HasPrefix(hop, "[") && strings.HasSuffix(hop, "]") {
		if addr, err := netip.ParseAddr(hop[1 : len(hop)-1]); err == nil && addr.Is6() {
			return addr.Unmap(), addr.Zone() == ""
		}
	}

	return netip.Addr{}, false
}

// clientAddr is whose sign-in quota a request spends. Headers are read only
// when the peer is a trusted proxy, and X-Forwarded-For is walked from the
// right: the first hop not in trusted is the client, and hops to its left,
// which the client wrote, are never read. No other header is ever read: an
// absent X-Forwarded-For, or an unparseable hop reached by the walk, means the
// peer's own address. fallback reports that the peer's own address was used
// although TRUSTED_PROXIES is set.
func clientAddr(peer netip.Addr, forwardedFor [][]byte, proxies trustedProxies) (addr netip.Addr, fallback bool) {
	peer = peer.Unmap()
	if len(proxies.prefixes) == 0 && !proxies.remoteAddr {
		return peer, false
	}
	trusted := proxies.forPeer(peer)
	if !trustedAddr(peer, trusted) {
		return peer, true
	}

	if client, ok := walkForwardedFor(forwardedFor, trusted); ok {
		return client, false
	}

	return peer, true
}

func walkForwardedFor(lines [][]byte, trusted []netip.Prefix) (netip.Addr, bool) {
	var hops []string
	for _, line := range lines {
		hops = append(hops, strings.Split(string(line), ",")...)
	}
	if strings.TrimSpace(strings.Join(hops, "")) == "" {
		return netip.Addr{}, false
	}

	var leftmost netip.Addr
	for i := len(hops) - 1; i >= 0; i-- {
		addr, ok := forwardedAddr(hops[i])
		if !ok {
			return netip.Addr{}, false
		}
		if !trustedAddr(addr, trusted) {
			return addr, true
		}
		leftmost = addr
	}

	return leftmost, true
}

// fallbackWarning logs at most once a minute, counting what it held back.
type fallbackWarning struct {
	mu     sync.Mutex
	last   time.Time
	unsaid int
}

// note records one fallback and says whether to log it, with the count since
// the last warning.
func (w *fallbackWarning) note(now time.Time) (int, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.unsaid++
	if !w.last.IsZero() && now.Sub(w.last) < time.Minute {
		return 0, false
	}

	n := w.unsaid
	w.last, w.unsaid = now, 0

	return n, true
}

// peerAddr is the socket peer as a netip.Addr.
func peerAddr(ip net.IP) (netip.Addr, bool) {
	addr, ok := netip.AddrFromSlice(ip)

	return addr.Unmap(), ok
}
