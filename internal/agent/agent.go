// Package agent collects container stats per node: a manager's socket only sees
// its own containers, so the panel's binary also runs as a global agent service
// (ADR 3) and the panel merges the answers.
package agent

import (
	"context"
	"crypto/cipher"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	neturl "net/url"
	"sync"
	"time"

	"modularnost/internal/docker"
	"modularnost/internal/nodecred"
)

func Token(secret string) string {
	return nodecred.AgentToken(secret)
}

func Routes(creds Credentials, node string, dk *docker.Client) http.Handler {
	mux := http.NewServeMux()
	auth := creds.authenticate
	registerNetworkRoutes(mux, dk, auth)
	registerVolumeRoutes(mux, dk, auth)
	registerRegistryProbeRoute(mux, dk, creds.probeCipher, auth)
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
	service     string // swarm service name of the agent, e.g. "panel_agent"
	port        string
	signingKey  ed25519.PrivateKey
	legacyToken string
	probeCipher cipher.AEAD
	local       *docker.Client
	http        *http.Client
	samplesMu   sync.Mutex
	samples     map[string]*statsSample
	collecting  int
}

func NewCollector(service, port, secret string, local *docker.Client) *Collector {
	return &Collector{
		service: service, port: port, local: local,
		signingKey:  nodecred.AgentSigningKey(secret),
		legacyToken: Token(secret),
		probeCipher: registryProbeCipher(nodecred.AgentProbeKey(secret)),
		http:        &http.Client{Timeout: 10 * time.Second},
	}
}

// Stats returns stats for the whole cluster, or for one service when named.
func (c *Collector) Stats(ctx context.Context, service string) ([]docker.TaskStats, error) {
	return c.sample(ctx, service, c.collect)
}

func (c *Collector) collect(ctx context.Context, service string) ([]docker.TaskStats, error) {
	addrs := c.agents(ctx)
	if len(addrs) == 0 {
		// No agents: this is the only node we can see anyway.
		stats, err := c.local.Stats(ctx, service)
		if err != nil {
			return nil, err
		}
		node, _ := c.local.NodeName(ctx)
		for i := range stats {
			stats[i].Node = node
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
				out = append(out, docker.TaskStats{Node: addr, Err: "could not load metrics"})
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
func (c *Collector) agents(ctx context.Context) []string {
	if c.service == "" {
		return nil
	}
	ips, err := net.DefaultResolver.LookupHost(ctx, "tasks."+c.service)
	if err != nil {
		return nil
	}
	addrs := make([]string, 0, len(ips))
	for _, ip := range ips {
		addrs = append(addrs, net.JoinHostPort(ip, c.port))
	}
	return addrs
}

func (c *Collector) fetch(ctx context.Context, addr, service string) ([]docker.TaskStats, error) {
	url := "http://" + addr + "/stats"
	if service != "" {
		url += "?service=" + neturl.QueryEscape(service)
	}
	req, err := c.signedRequest(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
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
