// Package agent serves container stats, network and volume operations, and
// registry probes on each node. The panel runs it as a global service (ADR 3)
// because each Docker socket exposes its own node's resources.
package agent

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	neturl "net/url"
	"sync"
	"time"

	"modularnost/internal/docker"
)

// Token is what the panel presents to an agent, and what the agent checks.
func Token(secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("service:agent"))
	return hex.EncodeToString(mac.Sum(nil))
}

func Routes(secret, node string, dk *docker.Client) http.Handler {
	want := Token(secret)
	mux := http.NewServeMux()
	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !hmac.Equal([]byte(r.Header.Get("X-Panel-Token")), []byte(want)) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	}
	registerNetworkRoutes(mux, dk, auth)
	registerVolumeRoutes(mux, dk, auth)
	registerRegistryProbeRoute(mux, dk, secret, auth)
	mux.HandleFunc("GET /host-usage", auth(func(w http.ResponseWriter, r *http.Request) {
		localOperationResponse(w, ReadHostUsage(r.Context()), nil)
	}))
	mux.HandleFunc("GET /stats", auth(func(w http.ResponseWriter, r *http.Request) {
		stats, err := dk.Stats(r.Context(), r.FormValue("service"))
		if err != nil {
			log.Printf("agent: collect stats: %v", err)
			http.Error(w, "could not load metrics", http.StatusBadGateway)
			return
		}
		for i := range stats {
			stats[i].Node = node
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(stats)
	}))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	})
	return mux
}

// Collector gathers stats from every agent, falling back to the local socket
// when no agents are deployed (a single-node cluster does not need them).
type Collector struct {
	service    string // swarm service name of the agent, e.g. "panel_agent"
	port       string
	secret     string
	local      localStatsReader
	lookupHost func(context.Context, string) ([]string, error)
	http       *http.Client
	samplesMu  sync.Mutex
	samples    map[string]*statsSample
	collecting int
	sampleNow  func() time.Time
}

type localStatsReader interface {
	Stats(context.Context, string) ([]docker.TaskStats, error)
	NodeName(context.Context) (string, error)
}

func NewCollector(service, port, secret string, local *docker.Client) *Collector {
	return &Collector{
		service: service, port: port, secret: secret, local: local,
		lookupHost: net.DefaultResolver.LookupHost,
		http:       &http.Client{Timeout: 10 * time.Second},
	}
}

// Stats returns stats for the whole cluster, or for one service when named.
func (c *Collector) Stats(ctx context.Context, service string) ([]docker.TaskStats, error) {
	return c.sample(ctx, service, c.collect)
}

func (c *Collector) collect(ctx context.Context, service string) ([]docker.TaskStats, error) {
	addrs, discoveryErr := c.agents(ctx)
	if len(addrs) == 0 {
		stats, err := c.local.Stats(ctx, service)
		if err != nil {
			return nil, err
		}
		node, _ := c.local.NodeName(ctx)
		for i := range stats {
			stats[i].Node = node
		}
		if discoveryErr != nil {
			stats = append(stats, docker.TaskStats{
				Node: "tasks." + c.service, Err: discoveryErr.Error(), Partial: true,
			})
		}
		return stats, nil
	}

	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out []docker.TaskStats
	)
	for _, addr := range addrs {
		wg.Add(1)
		go func(addr string) {
			defer wg.Done()
			stats, err := c.fetch(ctx, addr, service)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				// An unreachable node becomes a row, not a failed page.
				log.Printf("agent: collect stats from %s: %v", addr, err)
				out = append(out, docker.TaskStats{Node: addr, Err: "could not load metrics", Partial: true})
				return
			}
			out = append(out, stats...)
		}(addr)
	}
	wg.Wait()
	docker.SortStats(out)
	return out, nil
}

// agents resolves the agent service to one address per running task. Swarm
// publishes those under tasks.<service>, unlike the load-balanced service name.
func (c *Collector) agents(ctx context.Context) ([]string, error) {
	if c.service == "" {
		return nil, nil
	}
	ips, err := c.lookupHost(ctx, "tasks."+c.service)
	if err != nil {
		return nil, fmt.Errorf("agent discovery failed: %w", err)
	}
	addrs := make([]string, 0, len(ips))
	for _, ip := range ips {
		addrs = append(addrs, net.JoinHostPort(ip, c.port))
	}
	return addrs, nil
}

func (c *Collector) fetch(ctx context.Context, addr, service string) ([]docker.TaskStats, error) {
	url := "http://" + addr + "/stats"
	if service != "" {
		url += "?service=" + neturl.QueryEscape(service)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Panel-Token", Token(c.secret))
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("agent: %s", resp.Status)
	}
	var stats []docker.TaskStats
	return stats, json.NewDecoder(resp.Body).Decode(&stats)
}
