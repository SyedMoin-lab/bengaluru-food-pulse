package geo

import (
	"context"
	"sync"
	"time"

	"bengaluru-food-pulse/api/internal/db"
)

// DefaultTTL is how long a loaded gazetteer is reused. Regions change
// rarely (seeds, an admin edit), and a reload is one small query.
const DefaultTTL = 5 * time.Minute

// Cache holds a gazetteer and reloads it after ttl.
type Cache struct {
	q   db.DBTX
	ttl time.Duration
	now func() time.Time

	mu  sync.Mutex
	g   *Gazetteer
	at  time.Time
	err error
}

// NewCache returns a cache that loads from q; ttl <= 0 reloads every call.
func NewCache(q db.DBTX, ttl time.Duration) *Cache {
	return &Cache{q: q, ttl: ttl, now: time.Now}
}

// Get returns the current gazetteer, reloading it when stale. If a reload
// fails and an older copy exists, the older copy is returned with no error
// (stale regions beat a failed job).
func (c *Cache) Get(ctx context.Context) (*Gazetteer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.g != nil && c.ttl > 0 && c.now().Sub(c.at) < c.ttl {
		return c.g, nil
	}
	g, err := Load(ctx, c.q)
	if err != nil {
		if c.g != nil {
			return c.g, nil
		}
		return nil, err
	}
	c.g, c.at = g, c.now()
	return g, nil
}

// Invalidate forces the next Get to reload.
func (c *Cache) Invalidate() {
	c.mu.Lock()
	c.at = time.Time{}
	c.mu.Unlock()
}
