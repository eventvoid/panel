package main

import (
	"context"
	"testing"
	"time"

	"modularnost/internal/firewall"
)

func TestFirewallModeStopsWhenCanceled(t *testing.T) {
	t.Setenv("PANEL_MODULE_SECRET", "test-secret")
	t.Setenv("PANEL_CORE_URL", "http://127.0.0.1:1")
	t.Setenv("PANEL_NODE", "test-node")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		firewallMode(ctx, "firewall")
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("firewall mode did not stop after cancellation")
	}
}

func TestFirewallTokenFromEnvironment(t *testing.T) {
	for _, tc := range []struct{ name, secret, token, want string }{
		{"configured token", "", "dedicated-token", "dedicated-token"},
		{"configured token takes precedence", "old-secret", "dedicated-token", "dedicated-token"},
		{"legacy secret", "old-secret", "", firewall.Token("old-secret")},
		{"missing credentials", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PANEL_MODULE_SECRET", tc.secret)
			t.Setenv("PANEL_FIREWALL_TOKEN", tc.token)
			if got := firewallToken(); got != tc.want {
				t.Errorf("firewallToken() = %q, want %q", got, tc.want)
			}
		})
	}
}
