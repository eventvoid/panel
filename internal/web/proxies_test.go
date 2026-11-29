package web

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"testing"
)

func TestTrustedProxySet(t *testing.T) {
	static := netip.MustParsePrefix("192.0.2.0/24")
	staticProxy := netip.MustParseAddr("192.0.2.3")
	task := netip.MustParseAddr("10.0.0.5")
	task6 := netip.MustParseAddr("2001:db8::5")
	newTask := netip.MustParseAddr("10.0.0.9")
	lookupErr := errors.New("temporary DNS failure")
	for _, tc := range []struct {
		name    string
		static  []netip.Prefix
		initial []netip.Addr
		update  []netip.Addr
		err     error
		want    []netip.Addr
	}{
		{name: "static prefixes", static: []netip.Prefix{static}, want: []netip.Addr{staticProxy}},
		{name: "resolved addresses", initial: []netip.Addr{task, task6}, want: []netip.Addr{task, task6}},
		{name: "union", static: []netip.Prefix{static}, initial: []netip.Addr{task}, want: []netip.Addr{staticProxy, task}},
		{name: "lookup error keeps previous set", static: []netip.Prefix{static}, initial: []netip.Addr{task}, update: []netip.Addr{newTask}, err: lookupErr, want: []netip.Addr{staticProxy, task}},
		{name: "successful lookup replaces old task", initial: []netip.Addr{task}, update: []netip.Addr{newTask}, want: []netip.Addr{newTask}},
		{name: "empty lookup clears old task", static: []netip.Prefix{static}, initial: []netip.Addr{task}, update: []netip.Addr{}, want: []netip.Addr{staticProxy}},
		{name: "IPv4-mapped task", initial: []netip.Addr{netip.MustParseAddr("::ffff:10.0.0.5")}, want: []netip.Addr{task}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{TrustedProxies: tc.static}
			refresh := func(addrs []netip.Addr, lookupErr error) {
				t.Helper()
				err := s.refreshTrustedProxies(t.Context(), "panel_traefik", func(_ context.Context, network, host string) ([]netip.Addr, error) {
					if network != "ip" || host != "tasks.panel_traefik." {
						t.Fatalf("lookup used %q, %q", network, host)
					}
					return addrs, lookupErr
				})
				if !errors.Is(err, lookupErr) {
					t.Fatalf("refresh error = %v, want %v", err, lookupErr)
				}
			}
			if tc.initial != nil {
				refresh(tc.initial, nil)
			}
			if tc.update != nil || tc.err != nil {
				refresh(tc.update, tc.err)
			}

			for _, addr := range []netip.Addr{staticProxy, task, task6, newTask, netip.MustParseAddr("10.0.0.20"), netip.MustParseAddr("2001:db8::6")} {
				want := slices.Contains(tc.want, addr)
				if got := isTrusted(addr, s.trustedProxyPrefixes()); got != want {
					t.Errorf("trust for %s = %v, want %v", addr, got, want)
				}
				r := req(netip.AddrPortFrom(addr, 1234).String())
				r.Header.Set("X-Forwarded-Proto", "https")
				if got := s.sessionCookieAttrs(r).Secure; got != want {
					t.Errorf("Secure cookie for %s = %v, want %v", addr, got, want)
				}
			}
		})
	}
}
