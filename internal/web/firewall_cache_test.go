package web

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"modularnost/internal/firewall"
)

func TestFirewallSpecCacheSurvivesStartingCallerCancellation(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "successful refresh"},
		{name: "failed refresh", err: errors.New("load firewall spec")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var c firewallSpecCache
				var calls atomic.Int32
				started, release := make(chan struct{}), make(chan struct{})
				peers := []string{"10.0.0.1"}
				load := func(ctx context.Context) (firewall.Spec, time.Time, error) {
					if calls.Add(1) == 1 {
						close(started)
					}
					select {
					case <-ctx.Done():
						return firewall.Spec{}, time.Time{}, ctx.Err()
					case <-release:
						if tc.err != nil {
							return firewall.Spec{}, time.Time{}, tc.err
						}
						return firewall.Spec{Peers: peers}, time.Now().Add(firewallSpecTTL), nil
					}
				}
				first, cancel := context.WithCancel(t.Context())
				defer cancel()
				firstErr := make(chan error, 1)
				go func() {
					_, err := c.get(first, load)
					firstErr <- err
				}()
				<-started
				go func() {
					spec, err := c.get(t.Context(), load)
					if !errors.Is(err, tc.err) || (tc.err == nil && !slices.Equal(spec.Peers, peers)) {
						t.Errorf("second caller got %+v, %v, want error %v", spec, err, tc.err)
					}
				}()
				synctest.Wait()
				cancel()
				synctest.Wait()
				select {
				case err := <-firstErr:
					if !errors.Is(err, context.Canceled) {
						t.Errorf("starting caller got %v, want context.Canceled", err)
					}
				default:
					t.Error("starting caller waited for refresh after cancellation")
				}
				close(release)
				synctest.Wait()
				if got := calls.Load(); got != 1 {
					t.Errorf("loaded %d times, want 1", got)
				}
			})
		})
	}
}

func TestFirewallSpecCacheCoalescesAndInvalidates(t *testing.T) {
	var c firewallSpecCache
	var calls atomic.Int32
	load := func(ctx context.Context) (firewall.Spec, time.Time, error) {
		n := calls.Add(1)
		return firewall.Spec{Peers: []string{strconv.Itoa(int(n))}}, time.Now().Add(firewallSpecTTL), nil
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			spec, err := c.get(t.Context(), load)
			if err != nil || len(spec.Peers) != 1 || spec.Peers[0] != "1" {
				t.Errorf("spec = %+v, %v", spec, err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("loaded %d times", calls.Load())
	}
	c.invalidate()
	if spec, err := c.get(t.Context(), load); err != nil || len(spec.Peers) != 1 || spec.Peers[0] != "2" {
		t.Fatalf("spec after invalidation = %+v, %v", spec, err)
	}
}
