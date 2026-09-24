package main

import (
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTrustedProxiesParse(t *testing.T) {
	for value, want := range map[string]string{
		"":              "",
		"  ":            "",
		"10.0.0.0/8":    "10.0.0.0/8",
		"127.0.0.1":     "127.0.0.1/32",
		"::1":           "::1/128",
		"2001:db8::/32": "2001:db8::/32",
		"10.0.0.0/8, 192.168.0.0/16 ,203.0.113.9": "10.0.0.0/8 192.168.0.0/16 203.0.113.9/32",
		"REMOTE_ADDR":                    "REMOTE_ADDR",
		" REMOTE_ADDR , 10.0.0.0/8,::1 ": "10.0.0.0/8 ::1/128 REMOTE_ADDR",
		"127.0.0.1,REMOTE_ADDR":          "127.0.0.1/32 REMOTE_ADDR",
	} {
		got, err := parseTrustedProxies(value)
		if err != nil {
			t.Errorf("parseTrustedProxies(%q): %v", value, err)

			continue
		}
		var s []string
		for _, p := range got.prefixes {
			s = append(s, p.String())
		}
		if got.remoteAddr {
			s = append(s, "REMOTE_ADDR")
		}
		if strings.Join(s, " ") != want {
			t.Errorf("parseTrustedProxies(%q) = %v, want %s", value, s, want)
		}
	}

	for _, value := range []string{"garbage", "10.0.0.0/33", "10.0.0.1/8", "10.0.0.0/8,", ",10.0.0.0/8", "10.0.0.0/8,,::1",
		"fe80::1%eth0", "::ffff:10.0.0.0/104", "10.0.0.0/8 192.168.0.0/16", "10.0.0.1:80", "[::1]", "*",
		"remote_addr", "Remote_Addr", "REMOTE_ADDRS", "REMOTE-ADDR", "$REMOTE_ADDR", "REMOTE_ADDR/32", "REMOTE_ADDR,", "REMOTE_ADDR 10.0.0.0/8"} {
		if got, err := parseTrustedProxies(value); err == nil {
			t.Errorf("parseTrustedProxies(%q) = %v, want an error", value, got)
		}
	}
}

func TestConfigReadsTrustedProxies(t *testing.T) {
	cfg, err := newConfig(environment(map[string]string{"TRUSTED_PROXIES": "10.0.0.0/8,REMOTE_ADDR,::1"}))
	if err != nil {
		t.Fatal(err)
	}
	if want := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("::1/128")}; !slices.Equal(cfg.trustedProxies.prefixes, want) || !cfg.trustedProxies.remoteAddr {
		t.Errorf("trustedProxies = %+v, want %v and REMOTE_ADDR", cfg.trustedProxies, want)
	}

	// Refused even with no APP_ORIGIN, whose absence ends the rest early.
	if _, err := newConfig(environment(map[string]string{"TRUSTED_PROXIES": "10.0.0.0/8,nope"})); err == nil || !strings.Contains(err.Error(), "TRUSTED_PROXIES") {
		t.Errorf("an invalid TRUSTED_PROXIES = %v, want an error naming it", err)
	}
}

func headerLines(values ...string) [][]byte {
	var lines [][]byte
	for _, v := range values {
		lines = append(lines, []byte(v))
	}

	return lines
}

func TestClientAddr(t *testing.T) {
	trusted := trustedProxies{prefixes: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("2001:db8:ffff::/48")}}
	proxy := netip.MustParseAddr("10.1.2.3")
	stranger := netip.MustParseAddr("198.51.100.50")

	tests := []struct {
		name         string
		peer         netip.Addr
		trusted      trustedProxies
		xff          []string
		want         string
		wantFallback bool
	}{
		{name: "no trusted proxies ignores headers", peer: stranger, xff: []string{"203.0.113.7"}, want: "198.51.100.50"},
		{name: "an untrusted peer ignores headers", peer: stranger, trusted: trusted, xff: []string{"203.0.113.7"}, want: "198.51.100.50", wantFallback: true},
		{name: "an untrusted peer with no headers", peer: stranger, trusted: trusted, want: "198.51.100.50", wantFallback: true},
		{name: "single value", peer: proxy, trusted: trusted, xff: []string{"203.0.113.7"}, want: "203.0.113.7"},
		{name: "multi-hop", peer: proxy, trusted: trusted, xff: []string{"203.0.113.7, 10.9.9.9, 10.8.8.8"}, want: "203.0.113.7"},
		{name: "several header lines in order", peer: proxy, trusted: trusted, xff: []string{"203.0.113.7", "10.9.9.9"}, want: "203.0.113.7"},
		{name: "a forged prefix is ignored", peer: proxy, trusted: trusted, xff: []string{"1.1.1.1, 2.2.2.2, 203.0.113.7"}, want: "203.0.113.7"},
		{name: "a forged garbage prefix is never read", peer: proxy, trusted: trusted, xff: []string{"unknown, 203.0.113.7"}, want: "203.0.113.7"},
		{name: "a forged trusted-looking prefix", peer: proxy, trusted: trusted, xff: []string{"10.0.0.1, 203.0.113.7, 10.9.9.9"}, want: "203.0.113.7"},
		{name: "all trusted takes the leftmost", peer: proxy, trusted: trusted, xff: []string{"10.5.5.5, 10.6.6.6"}, want: "10.5.5.5"},
		{name: "IPv4 with a port", peer: proxy, trusted: trusted, xff: []string{"203.0.113.7:51234"}, want: "203.0.113.7"},
		{name: "bare IPv6", peer: proxy, trusted: trusted, xff: []string{"2001:db8:1::7"}, want: "2001:db8:1::7"},
		{name: "bracketed IPv6", peer: proxy, trusted: trusted, xff: []string{"[2001:db8:1::7]"}, want: "2001:db8:1::7"},
		{name: "bracketed IPv6 with a port", peer: proxy, trusted: trusted, xff: []string{"[2001:db8:1::7]:443, [2001:db8:ffff::1]:80"}, want: "2001:db8:1::7"},
		{name: "IPv4-mapped counts as IPv4", peer: netip.MustParseAddr("::ffff:10.1.2.3"), trusted: trusted, xff: []string{"::ffff:203.0.113.7"}, want: "203.0.113.7"},
		{name: "no X-Forwarded-For falls back to the socket", peer: proxy, trusted: trusted, want: "10.1.2.3", wantFallback: true},
		{name: "a blank X-Forwarded-For falls back to the socket", peer: proxy, trusted: trusted, xff: []string{" "}, want: "10.1.2.3", wantFallback: true},
		{name: "an unparseable hop falls back to the socket", peer: proxy, trusted: trusted, xff: []string{"203.0.113.7, nonsense"}, want: "10.1.2.3", wantFallback: true},
		{name: "an empty hop falls back to the socket", peer: proxy, trusted: trusted, xff: []string{"203.0.113.7,"}, want: "10.1.2.3", wantFallback: true},
		{name: "a zoned hop falls back to the socket", peer: proxy, trusted: trusted, xff: []string{"fe80::1%eth0"}, want: "10.1.2.3", wantFallback: true},
		{name: "a CIDR hop falls back to the socket", peer: proxy, trusted: trusted, xff: []string{"203.0.113.0/24"}, want: "10.1.2.3", wantFallback: true},
		{name: "an unparseable hop behind a trusted one falls back to the socket", peer: proxy, trusted: trusted, xff: []string{"nope, 10.9.9.9"}, want: "10.1.2.3", wantFallback: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, fallback := clientAddr(tt.peer, headerLines(tt.xff...), tt.trusted)
			if got != netip.MustParseAddr(tt.want) || fallback != tt.wantFallback {
				t.Errorf("clientAddr = %v, fallback %v, want %s, fallback %v", got, fallback, tt.want, tt.wantFallback)
			}
		})
	}
}

func TestClientAddrTrustsTheRemoteAddr(t *testing.T) {
	remote := trustedProxies{remoteAddr: true}
	mixed := trustedProxies{prefixes: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, remoteAddr: true}
	proxy := netip.MustParseAddr("192.0.2.10")
	proxy6 := netip.MustParseAddr("2001:db8:ffff::1")

	tests := []struct {
		name         string
		peer         netip.Addr
		trusted      trustedProxies
		xff          []string
		want         string
		wantFallback bool
	}{
		{name: "the peer names the client", peer: proxy, trusted: remote, xff: []string{"203.0.113.7"}, want: "203.0.113.7"},
		{name: "a forged prefix is ignored", peer: proxy, trusted: remote, xff: []string{"1.1.1.1, 203.0.113.7"}, want: "203.0.113.7"},
		{name: "the peer's own address is skipped", peer: proxy, trusted: remote, xff: []string{"203.0.113.7, 192.0.2.10"}, want: "203.0.113.7"},
		{name: "only the peer's host is trusted", peer: proxy, trusted: remote, xff: []string{"203.0.113.7, 192.0.2.11"}, want: "192.0.2.11"},
		{name: "an untrusted intervening proxy is the client", peer: proxy, trusted: remote, xff: []string{"1.1.1.1, 203.0.113.7, 198.51.100.9"}, want: "198.51.100.9"},
		{name: "a listed intervening proxy is skipped", peer: proxy, trusted: mixed, xff: []string{"1.1.1.1, 203.0.113.7, 10.9.9.9"}, want: "203.0.113.7"},
		{name: "an IPv4-mapped peer is trusted as IPv4", peer: netip.MustParseAddr("::ffff:192.0.2.10"), trusted: remote, xff: []string{"1.1.1.1, 203.0.113.7, 192.0.2.10"}, want: "203.0.113.7"},
		{name: "an IPv6 peer is trusted as a /128", peer: proxy6, trusted: remote, xff: []string{"203.0.113.7, 2001:db8:ffff::2"}, want: "2001:db8:ffff::2"},
		{name: "an IPv6 peer's own address is skipped", peer: proxy6, trusted: remote, xff: []string{"2001:db8:1::7, 2001:db8:ffff::1"}, want: "2001:db8:1::7"},
		{name: "no X-Forwarded-For falls back to the socket", peer: proxy, trusted: remote, want: "192.0.2.10", wantFallback: true},
		{name: "a blank X-Forwarded-For falls back to the socket", peer: proxy, trusted: remote, xff: []string{" "}, want: "192.0.2.10", wantFallback: true},
		{name: "an unparseable hop falls back to the socket", peer: proxy, trusted: remote, xff: []string{"203.0.113.7, nonsense"}, want: "192.0.2.10", wantFallback: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, fallback := clientAddr(tt.peer, headerLines(tt.xff...), tt.trusted)
			if got != netip.MustParseAddr(tt.want) || fallback != tt.wantFallback {
				t.Errorf("clientAddr = %v, fallback %v, want %s, fallback %v", got, fallback, tt.want, tt.wantFallback)
			}
		})
	}
}

func TestTheRemoteAddrIsTrustedPerRequest(t *testing.T) {
	// Spare capacity would let an append share one backing array.
	prefixes := make([]netip.Prefix, 1, 16)
	prefixes[0] = netip.MustParsePrefix("10.0.0.0/8")
	trusted := trustedProxies{prefixes: prefixes, remoteAddr: true}

	var wg sync.WaitGroup
	for i := range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			peer := netip.AddrFrom4([4]byte{192, 0, 2, byte(i)})
			other := netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)})
			for range 50 {
				// Another request's peer is not trusted in this one.
				if got, _ := clientAddr(peer, headerLines("203.0.113.7, "+other.String()), trusted); got != other {
					t.Errorf("peer %v: clientAddr = %v, want %v", peer, got, other)

					return
				}
				if got, _ := clientAddr(peer, headerLines("203.0.113.7, "+peer.String()), trusted); got.String() != "203.0.113.7" {
					t.Errorf("peer %v: clientAddr = %v, want 203.0.113.7", peer, got)

					return
				}
			}
		}()
	}
	wg.Wait()

	if len(trusted.prefixes) != 1 || prefixes[:cap(prefixes)][1] != (netip.Prefix{}) {
		t.Errorf("the shared configuration was mutated: %v", prefixes[:cap(prefixes)])
	}
}

func TestTheFallbackWarningIsRateLimited(t *testing.T) {
	var w fallbackWarning
	start := time.Unix(1_000_000, 0)

	if n, ok := w.note(start); !ok || n != 1 {
		t.Fatalf("the first fallback = %d, %v, want 1, reported", n, ok)
	}
	for i := range 3 {
		if _, ok := w.note(start.Add(time.Duration(i+1) * time.Second)); ok {
			t.Fatalf("a fallback within the minute was reported")
		}
	}
	if n, ok := w.note(start.Add(time.Minute)); !ok || n != 4 {
		t.Errorf("the fallback a minute later = %d, %v, want 4 counted, reported", n, ok)
	}
}
