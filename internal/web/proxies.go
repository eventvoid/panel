package web

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/netip"
	"time"
)

func (s *Server) RunTrustedProxyRefresh(ctx context.Context, service string) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	var lastErr string
	for {
		switch err := s.refreshTrustedProxies(ctx, service, net.DefaultResolver.LookupNetIP); {
		case ctx.Err() != nil:
			return
		case err == nil:
			lastErr = ""
		case err.Error() != lastErr:
			lastErr = err.Error()
			log.Print(lastErr)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) refreshTrustedProxies(ctx context.Context, service string, lookup func(context.Context, string, string) ([]netip.Addr, error)) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Use an absolute name so DNS search domains cannot add another trust source.
	host := "tasks." + service + "."
	addrs, err := lookup(ctx, "ip", host)
	if err != nil {
		return fmt.Errorf("resolve trusted proxy %s: %w", host, err)
	}
	proxies := make([]netip.Prefix, len(s.TrustedProxies), len(s.TrustedProxies)+len(addrs))
	copy(proxies, s.TrustedProxies)
	for _, addr := range addrs {
		addr = addr.Unmap()
		proxies = append(proxies, netip.PrefixFrom(addr, addr.BitLen()))
	}
	s.proxySnapshot.Store(&proxies)
	return nil
}

func (s *Server) trustedProxyPrefixes() []netip.Prefix {
	if snapshot := s.proxySnapshot.Load(); snapshot != nil {
		return *snapshot
	}
	return s.TrustedProxies
}
