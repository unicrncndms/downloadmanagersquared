// Package dnscache remembers what a lookup answered for a short while, so the
// connections of one download share one lookup. A Binding and a Tunnel each
// own one: an answer is only good on the path that got it.
package dnscache

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"
)

// TTL is how long an answer is kept.
const TTL = 45 * time.Second

// Cache is safe for concurrent use. The zero value is ready; Now is for tests.
type Cache struct {
	Now func() time.Time

	mu      sync.Mutex
	hits    map[string]*entry
	rotate  uint
	sweepAt int // len(hits) from which a new key first drops the expired answers
}

type entry struct {
	ips  []net.IP
	at   time.Time
	done chan struct{} // closed when the lookup that fills it ends
	err  error
}

// Lookup answers key from the cache, or from look, which runs once for
// connections that ask together. Each answer starts at the next address, so
// connections spread over a host's addresses. Failures are not kept.
func (c *Cache) Lookup(ctx context.Context, key string, look func(context.Context) ([]net.IP, error)) ([]net.IP, error) {
	key = strings.TrimSuffix(strings.ToLower(key), ".") // "Files.Example." is "files.example"
	for {
		c.mu.Lock()
		if c.hits == nil {
			c.hits = map[string]*entry{}
		}
		e := c.hits[key]
		switch {
		case e == nil || (e.done == nil && c.expired(e)):
			if len(c.hits) >= c.sweepAt {
				c.sweep()
			}
			if len(c.hits) >= maxEntries { // a flood of names, all fresh: start again
				c.dropDone()
			}
			e = &entry{done: make(chan struct{})}
			c.hits[key] = e
			done := e.done
			c.mu.Unlock()
			// The lookup must not die with the first caller's context, nor hold it up.
			go func() {
				ips, err := look(context.WithoutCancel(ctx))
				c.mu.Lock()
				e.ips, e.err = ips, err
				e.at = c.now()
				if e.err != nil || len(e.ips) == 0 {
					delete(c.hits, key)
				}
				close(e.done)
				e.done = nil
				c.mu.Unlock()
			}()
			select {
			case <-done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return c.answer(e)
		case e.done != nil:
			done := e.done
			c.mu.Unlock()
			select {
			case <-done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if e.err != nil {
				return nil, e.err
			}
			continue
		}
		c.mu.Unlock()
		return c.answer(e)
	}
}

// sweep drops the expired answers, so hosts never looked up again do not stay
// in memory. The next sweep comes once the map has doubled again.
func (c *Cache) sweep() {
	for k, e := range c.hits {
		if e.done == nil && c.expired(e) {
			delete(c.hits, k)
		}
	}
	c.sweepAt = max(256, 2*len(c.hits))
}

// maxEntries bounds the cache however many names are asked within the TTL.
const maxEntries = 4096

func (c *Cache) dropDone() {
	for k, e := range c.hits {
		if e.done == nil {
			delete(c.hits, k)
		}
	}
	c.sweepAt = 256
}

// expired: older than the TTL, or from the future (the clock was set back,
// which would otherwise keep an answer until the clock catches up).
func (c *Cache) expired(e *entry) bool {
	d := c.now().Sub(e.at)
	return d > TTL || d < 0
}

// answer is a copy of e's addresses, rotated by one more than the last answer.
func (c *Cache) answer(e *entry) ([]net.IP, error) {
	if e.err != nil {
		return nil, e.err
	}
	c.mu.Lock()
	n := int(c.rotate % uint(max(len(e.ips), 1)))
	c.rotate++
	c.mu.Unlock()
	out := make([]net.IP, 0, len(e.ips))
	out = append(append(out, e.ips[n:]...), e.ips[:n]...)
	return out, nil
}

func (c *Cache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}
