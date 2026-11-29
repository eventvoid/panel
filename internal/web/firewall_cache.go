package web

import (
	"context"
	"sync"
	"time"

	"modularnost/internal/firewall"
)

const firewallSpecTTL = 3 * time.Second

type firewallSpecCache struct {
	mu      sync.Mutex
	spec    firewall.Spec
	expires time.Time
	epoch   uint64
	pending *firewallSpecLoad
}

type firewallSpecLoad struct {
	done  chan struct{}
	epoch uint64
	err   error
}

func (c *firewallSpecCache) invalidate() {
	c.mu.Lock()
	c.epoch++
	c.expires = time.Time{}
	c.mu.Unlock()
}

func (c *firewallSpecCache) get(ctx context.Context, load func(context.Context) (firewall.Spec, time.Time, error)) (firewall.Spec, error) {
	for ctx.Err() == nil {
		c.mu.Lock()
		if time.Now().Before(c.expires) {
			spec := c.spec
			c.mu.Unlock()
			return spec, nil
		}
		flight := c.pending
		if flight == nil {
			flight = &firewallSpecLoad{done: make(chan struct{}), epoch: c.epoch}
			c.pending = flight
			go c.refresh(ctx, flight, load)
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return firewall.Spec{}, ctx.Err()
		case <-flight.done:
		}
		c.mu.Lock()
		current := flight.epoch == c.epoch
		c.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return firewall.Spec{}, err
		}
		if current && flight.err != nil {
			return firewall.Spec{}, flight.err
		}
	}
	return firewall.Spec{}, ctx.Err()
}

func (c *firewallSpecCache) refresh(ctx context.Context, flight *firewallSpecLoad, load func(context.Context) (firewall.Spec, time.Time, error)) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), firewall.CoreRequestTimeout)
	defer cancel()
	spec, expires, err := load(ctx)
	if err == nil {
		err = ctx.Err()
	}
	c.mu.Lock()
	if flight.epoch == c.epoch && err == nil {
		c.spec, c.expires = spec, expires
	}
	flight.err = err
	c.pending = nil
	close(flight.done)
	c.mu.Unlock()
}
