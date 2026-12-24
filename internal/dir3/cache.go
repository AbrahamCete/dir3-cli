package dir3

import (
	"context"
	"sync"
	"time"
)

// payload is a complete upstream body. It is shared and must not be modified.
type payload struct {
	body      []byte
	fetchedAt time.Time
}

type cacheEntry struct {
	payload
	expiresAt time.Time
	lastUsed  time.Time
}

type inflightCall struct {
	done      chan struct{}
	payload   payload
	err       error
	abandoned bool
}

// bodyCache is an in-memory read-through cache with singleflight coalescing. It never
// stores errors, and waiters retry when the request owner was canceled.
type bodyCache struct {
	ttl      time.Duration
	maxItems int
	maxBytes int
	now      func() time.Time

	mu         sync.Mutex
	totalBytes int
	entries    map[string]*cacheEntry
	inflight   map[string]*inflightCall
}

func newBodyCache(ttl time.Duration, maxItems, maxBytes int, now func() time.Time) *bodyCache {
	return &bodyCache{
		ttl: ttl, maxItems: maxItems, maxBytes: maxBytes, now: now,
		entries:  make(map[string]*cacheEntry),
		inflight: make(map[string]*inflightCall),
	}
}

// get returns the cached payload for key or loads it once for all concurrent callers.
// load must validate the body: whatever it returns without an error is cached.
func (c *bodyCache) get(ctx context.Context, key string, load func(context.Context) (payload, error)) (p payload, cached bool, err error) {
	for {
		if err := ctx.Err(); err != nil {
			return payload{}, false, err
		}
		c.mu.Lock()
		now := c.now()
		if e, ok := c.entries[key]; ok {
			if now.Before(e.expiresAt) {
				e.lastUsed = now
				c.mu.Unlock()
				return e.payload, true, nil
			}
			c.removeLocked(key)
		}
		if call, busy := c.inflight[key]; busy {
			c.mu.Unlock()
			select {
			case <-call.done:
				if call.abandoned {
					continue
				}
				return call.payload, false, call.err
			case <-ctx.Done():
				return payload{}, false, ctx.Err()
			}
		}
		call := &inflightCall{done: make(chan struct{}), abandoned: true}
		c.inflight[key] = call
		c.mu.Unlock()
		return c.lead(ctx, key, call, load)
	}
}

// lead runs load as the owner. The deferred release also covers a panic in load, in
// which case the call stays abandoned and waiters load the body themselves.
func (c *bodyCache) lead(ctx context.Context, key string, call *inflightCall, load func(context.Context) (payload, error)) (payload, bool, error) {
	defer func() {
		c.mu.Lock()
		delete(c.inflight, key)
		if !call.abandoned && call.err == nil {
			c.putLocked(key, call.payload)
		}
		c.mu.Unlock()
		close(call.done)
	}()
	p, err := load(ctx)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return payload{}, false, ctxErr
	}
	call.payload, call.err, call.abandoned = p, err, false
	return p, false, err
}

// forget drops an entry whose content proved to be out of date.
func (c *bodyCache) forget(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[key]; ok {
		c.removeLocked(key)
	}
}

func (c *bodyCache) removeLocked(key string) {
	c.totalBytes -= len(c.entries[key].body)
	delete(c.entries, key)
}

func (c *bodyCache) putLocked(key string, p payload) {
	if len(p.body) > c.maxBytes || c.maxItems < 1 {
		return
	}
	now := c.now()
	for k, e := range c.entries {
		if !now.Before(e.expiresAt) {
			c.removeLocked(k)
		}
	}
	for len(c.entries) >= c.maxItems || c.totalBytes+len(p.body) > c.maxBytes {
		oldest := ""
		for k, e := range c.entries {
			if oldest == "" || e.lastUsed.Before(c.entries[oldest].lastUsed) {
				oldest = k
			}
		}
		c.removeLocked(oldest)
	}
	c.entries[key] = &cacheEntry{payload: p, expiresAt: now.Add(c.ttl), lastUsed: now}
	c.totalBytes += len(p.body)
}
