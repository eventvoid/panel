package agent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"modularnost/internal/docker"
)

type localStatsStub struct{}

func (localStatsStub) Stats(_ context.Context, service string) ([]docker.TaskStats, error) {
	return []docker.TaskStats{{Service: service, Slot: 1, Mem: 128}}, nil
}

func (localStatsStub) NodeName(context.Context) (string, error) {
	return "manager", nil
}

func TestStatsLocalFallback(t *testing.T) {
	for _, tc := range []struct {
		name, agentService string
		wantFailure        docker.TaskStats
	}{
		{name: "no agents configured"},
		{
			name: "DNS failure", agentService: "panel_agent",
			wantFailure: docker.TaskStats{
				Node: "tasks.panel_agent", Err: "agent discovery failed: DNS unavailable", Partial: true,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewCollector(tc.agentService, "8080", "", nil)
			c.local = localStatsStub{}
			c.lookupHost = func(_ context.Context, host string) ([]string, error) {
				if tc.agentService == "" || host != "tasks."+tc.agentService {
					t.Errorf("unexpected lookup for %q", host)
				}
				return nil, errors.New("DNS unavailable")
			}
			want := []docker.TaskStats{{Node: "manager", Service: "web", Slot: 1, Mem: 128}}
			if tc.wantFailure.Partial {
				want = append(want, tc.wantFailure)
			}
			for range 2 {
				got, err := c.Stats(t.Context(), "web")
				if err != nil || !slices.Equal(got, want) {
					t.Fatalf("stats = %+v, %v; want %+v", got, err, want)
				}
			}
		})
	}
}

type statsTransport func(*http.Request) (*http.Response, error)

func (f statsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestStatsKeepsDataWhenAnAgentFails(t *testing.T) {
	c := NewCollector("panel_agent", "8080", "", nil)
	c.lookupHost = func(context.Context, string) ([]string, error) {
		return []string{"192.0.2.1", "192.0.2.2"}, nil
	}
	c.http.Transport = statsTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Hostname() == "192.0.2.2" {
			return nil, errors.New("agent unavailable")
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`[{"node":"worker","service":"web","slot":1,"mem":256}]`)),
		}, nil
	})
	want := []docker.TaskStats{
		{Node: "192.0.2.2:8080", Err: "could not load metrics", Partial: true},
		{Node: "worker", Service: "web", Slot: 1, Mem: 256},
	}
	got, err := c.Stats(t.Context(), "web")
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("stats = %+v, %v; want %+v", got, err, want)
	}
}
