package webui

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/php-workx/fuse/internal/db"
)

const (
	summaryInterval   = 3 * time.Second
	summaryStaleAfter = 5 * time.Second
	summaryDemandTTL  = 30 * time.Second
	summaryMaxEntries = 8
)

var errSummaryUnavailable = errors.New("summary unavailable")

type summarySnapshot struct {
	db.ReadSummary
	From  time.Time `json:"from"`
	Until time.Time `json:"until"`
	AsOf  time.Time `json:"as_of"`
	Stale bool      `json:"stale"`
}

type (
	summaryKey struct {
		duration    time.Duration
		from, until string
	}
	summaryEntry struct {
		window               db.ReadWindow
		relative             bool
		lastUse, lastAttempt time.Time
		result               *summarySnapshot
		failed, loading      bool
		ready                chan struct{}
	}
)

type summaryCache struct {
	mu        sync.Mutex
	entries   map[summaryKey]*summaryEntry
	read      func(context.Context, db.ReadWindow) (db.ReadSummary, error)
	onRefresh func()
	wake      chan struct{}
	done      chan struct{}
	cancel    context.CancelFunc
	closed    bool
}

// A single bounded worker coalesces expensive summaries from multiple tabs.
// A relative range is recomputed at refresh time; explicit windows remain fixed.
func newSummaryCache(parent context.Context, read func(context.Context, db.ReadWindow) (db.ReadSummary, error), onRefresh func()) *summaryCache {
	ctx, cancel := context.WithCancel(parent)
	cache := &summaryCache{
		entries: map[summaryKey]*summaryEntry{}, read: read, onRefresh: onRefresh,
		wake: make(chan struct{}, 1), done: make(chan struct{}), cancel: cancel,
	}
	go cache.run(ctx)
	return cache
}

func cacheKey(w db.ReadWindow, relative bool) summaryKey {
	if relative {
		return summaryKey{duration: w.Until.Sub(w.From)}
	}
	return summaryKey{from: w.From.UTC().Format(time.RFC3339Nano), until: w.Until.UTC().Format(time.RFC3339Nano)}
}

func (c *summaryCache) get(ctx context.Context, w db.ReadWindow, relative bool) (summarySnapshot, error) {
	if err := w.Validate(); err != nil {
		return summarySnapshot{}, err
	}
	if err := ctx.Err(); err != nil {
		return summarySnapshot{}, err
	}
	key := cacheKey(w, relative)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return summarySnapshot{}, errSummaryUnavailable
	}
	entry := c.entries[key]
	if entry == nil {
		if len(c.entries) >= summaryMaxEntries {
			c.evict()
		}
		entry = &summaryEntry{window: w, relative: relative, ready: make(chan struct{})}
		c.entries[key] = entry
		c.signal()
	}
	entry.lastUse = time.Now()
	if entry.result != nil {
		snapshot := copySummary(entry)
		c.mu.Unlock()
		return snapshot, nil
	}
	ready := entry.ready
	c.mu.Unlock()
	if ready == nil {
		return summarySnapshot{}, errSummaryUnavailable
	}
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	select {
	case <-wait.Done():
		return summarySnapshot{}, wait.Err()
	case <-ready:
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries[key] != entry || entry.result == nil {
		return summarySnapshot{}, errSummaryUnavailable
	}
	return copySummary(entry), nil
}

func copySummary(entry *summaryEntry) summarySnapshot {
	// The maps/slices in a completed result are immutable until the whole result
	// is replaced by the worker, so concurrent response encoding is safe.
	snapshot := *entry.result
	snapshot.Stale = entry.failed || time.Since(snapshot.AsOf) > summaryStaleAfter
	return snapshot
}

func (c *summaryCache) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *summaryCache) evict() {
	var oldest *summaryEntry
	var key summaryKey
	for k, e := range c.entries {
		if e.loading {
			continue
		}
		if oldest == nil || e.lastUse.Before(oldest.lastUse) {
			oldest = e
			key = k
		}
	}
	if oldest != nil {
		delete(c.entries, key)
		completeWaiters(oldest)
	}
}

func completeWaiters(e *summaryEntry) {
	if e.ready != nil {
		close(e.ready)
		e.ready = nil
	}
}

func (c *summaryCache) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, e := range c.entries {
		completeWaiters(e)
		delete(c.entries, key)
	}
}

func (c *summaryCache) close() { c.cancel(); <-c.done }

func (c *summaryCache) next(now time.Time) (summaryKey, *summaryEntry, db.ReadWindow) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var entry *summaryEntry
	var key summaryKey
	for k, e := range c.entries {
		if e.loading || now.Sub(e.lastUse) > summaryDemandTTL || (!e.lastAttempt.IsZero() && now.Sub(e.lastAttempt) < summaryInterval) {
			continue
		}
		if entry == nil || e.lastAttempt.Before(entry.lastAttempt) {
			entry = e
			key = k
		}
	}
	if entry == nil {
		return key, nil, db.ReadWindow{}
	}
	entry.loading = true
	entry.lastAttempt = now
	w := entry.window
	if entry.relative {
		w = db.ReadWindow{From: now.Add(-key.duration), Until: now}
	}
	return key, entry, w
}

func (c *summaryCache) run(ctx context.Context) {
	defer close(c.done)
	defer func() {
		c.mu.Lock()
		c.closed = true
		for _, e := range c.entries {
			completeWaiters(e)
		}
		c.mu.Unlock()
	}()
	ticker := time.NewTicker(summaryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-c.wake:
		}
		key, entry, window := c.next(time.Now().UTC())
		if entry == nil {
			continue
		}
		data, err := c.read(ctx, window)
		c.mu.Lock()
		current := c.entries[key] == entry
		if current {
			entry.loading = false
			entry.failed = err != nil
			if err == nil {
				entry.result = &summarySnapshot{ReadSummary: data, From: window.From, Until: window.Until, AsOf: time.Now().UTC()}
			}
			completeWaiters(entry)
		}
		c.mu.Unlock()
		if current && c.onRefresh != nil {
			c.onRefresh()
		}
		// Additional requested ranges are processed serially, never per tab.
		c.signal()
	}
}
