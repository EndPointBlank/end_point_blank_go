package endpointblank

import (
	"sync"
	"time"
)

const authCacheMaxSize = 1000

type authCacheEntry struct {
	value     any
	writtenAt time.Time
	expiresAt time.Time
	seq       uint64
}

// AuthenticationCache caches successful authorizations for CacheTTL, keyed
// on the caller's Authorization header, the route, the method, the app and
// the version. It is per process; Get it with AuthCache.
//
// Validity is re-derived on every read against the CacheTTL configured now:
// lowering it shortens the life of entries already cached (from their next
// read), and raising it never extends an entry past the expiry it was written
// with. A CacheTTL of 0 disables the cache, and any read or store that
// observes it disabled clears the entire cache, not only the entry it was
// looking at; a store while disabled inserts nothing. A disable followed by a
// re-enable with no read or store in between flushes nothing. At 1000 entries
// the ones no longer valid are evicted first, then the oldest.
type AuthenticationCache struct {
	mu      sync.Mutex
	entries map[string]authCacheEntry
	seq     uint64
}

var authCache = &AuthenticationCache{entries: map[string]authCacheEntry{}}

// AuthCache returns the process-wide authorization cache.
func AuthCache() *AuthenticationCache { return authCache }

// currentTTLOrClearLocked reads the configured TTL and, if it means
// disabled, clears everything in the same critical section.
func (c *AuthenticationCache) currentTTLOrClearLocked() (time.Duration, bool) {
	ttl := CurrentConfiguration().CacheTTL()
	if ttl <= 0 {
		c.entries = map[string]authCacheEntry{}
		return 0, false
	}
	return ttl, true
}

func validEntry(e authCacheEntry, now time.Time, ttl time.Duration) bool {
	if !now.Before(e.expiresAt) {
		return false
	}
	return now.Sub(e.writtenAt) < ttl
}

// Store caches value under key, if value is not nil and the cache is enabled.
func (c *AuthenticationCache) Store(key string, value any) {
	if value == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ttl, ok := c.currentTTLOrClearLocked()
	if !ok {
		return
	}
	now := nowFunc()
	for k, e := range c.entries {
		if !validEntry(e, now, ttl) {
			delete(c.entries, k)
		}
	}
	for len(c.entries) >= authCacheMaxSize {
		oldest, oldestSeq := "", ^uint64(0)
		for k, e := range c.entries {
			if e.seq < oldestSeq {
				oldest, oldestSeq = k, e.seq
			}
		}
		delete(c.entries, oldest)
	}
	c.seq++
	c.entries[key] = authCacheEntry{value: value, writtenAt: now, expiresAt: now.Add(ttl), seq: c.seq}
}

// Retrieve returns the value cached under key while it is valid under the
// TTL configured now. An entry no longer valid is deleted.
func (c *AuthenticationCache) Retrieve(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ttl, ok := c.currentTTLOrClearLocked()
	if !ok {
		return nil, false
	}
	e, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if validEntry(e, nowFunc(), ttl) {
		return e.value, true
	}
	delete(c.entries, key)
	return nil, false
}

// Exists reports whether a valid entry exists for key (see Retrieve).
func (c *AuthenticationCache) Exists(key string) bool {
	_, ok := c.Retrieve(key)
	return ok
}

// Remove deletes the entry for key and returns its value, if there was one.
func (c *AuthenticationCache) Remove(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	delete(c.entries, key)
	return e.value, ok
}

// Clear empties the cache.
func (c *AuthenticationCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]authCacheEntry{}
}

// Size is the number of entries held, including any no longer valid.
func (c *AuthenticationCache) Size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// Keys returns the keys held, including any no longer valid (as Python's
// keys()). A key embeds the caller's raw Authorization header, so treat the
// result as a credential: do not log it.
func (c *AuthenticationCache) Keys() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := make([]string, 0, len(c.entries))
	for k := range c.entries {
		keys = append(keys, k)
	}
	return keys
}
