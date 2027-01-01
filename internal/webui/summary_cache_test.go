package webui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/monitor"
)

func TestSummaryCacheCoalescesRealConcurrentReadsAndResets(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err = writer.LogEvent(&db.EventRecord{Command: "private synthetic", Source: "hook", Decision: "SAFE"}); err != nil {
		t.Fatal(err)
	}
	reader := monitor.NewReader(path, filepath.Join(dir, "key"))
	var calls atomic.Int32
	cache := newSummaryCache(ctx, func(ctx context.Context, w db.ReadWindow) (db.ReadSummary, error) {
		calls.Add(1)
		return reader.Summary(ctx, w)
	}, nil)
	defer cache.close()
	now := time.Now()
	w := db.ReadWindow{From: now.Add(-time.Hour), Until: now}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			result, err := cache.get(ctx, w, true)
			if err != nil || result.Total != 1 || result.Stale {
				t.Errorf("summary %+v %v", result, err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("identical reads invoked %d DB summaries", calls.Load())
	}
	if err = writer.LogEvent(&db.EventRecord{Command: "second", Decision: "APPROVAL"}); err != nil {
		t.Fatal(err)
	}
	cache.reset()
	now = time.Now()
	result, err := cache.get(ctx, db.ReadWindow{From: now.Add(-time.Hour), Until: now}, true)
	if err != nil || result.Total != 2 || calls.Load() != 2 {
		t.Fatalf("reset stale: total=%d reads=%d err=%v", result.Total, calls.Load(), err)
	}
}

func TestSummaryCacheEvictsInactiveRangeAndRecovers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	database, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err = database.LogEvent(&db.EventRecord{Command: "synthetic fixture", Decision: "SAFE", Source: "hook"}); err != nil {
		t.Fatal(err)
	}
	reader := monitor.NewReader(path, filepath.Join(dir, "key"))
	var calls atomic.Int32
	cache := newSummaryCache(ctx, func(ctx context.Context, w db.ReadWindow) (db.ReadSummary, error) {
		calls.Add(1)
		return reader.Summary(ctx, w)
	}, nil)
	defer cache.close()
	now := time.Now().Add(time.Second)
	var first db.ReadWindow
	for i := 1; i <= summaryMaxEntries+1; i++ {
		w := db.ReadWindow{From: now.Add(-time.Duration(i) * time.Hour), Until: now}
		if i == 1 {
			first = w
		}
		got, err := cache.get(ctx, w, false)
		if err != nil || got.Total != 1 || got.Stale {
			t.Fatalf("range %d: %+v %v", i, got, err)
		}
	}
	cache.mu.Lock()
	_, kept := cache.entries[cacheKey(first, false)]
	size := len(cache.entries)
	cache.mu.Unlock()
	if kept || size != summaryMaxEntries {
		t.Fatalf("oldest inactive window retained: %v size=%d", kept, size)
	}
	before := calls.Load()
	got, err := cache.get(ctx, first, false)
	if err != nil || got.Total != 1 || calls.Load() <= before {
		t.Fatalf("evicted range did not reload: %+v %v", got, err)
	}
}

func TestSummaryCacheReportsUnavailableAndRecoversRealState(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	reader := monitor.NewReader(path, filepath.Join(dir, "key"))
	if err := os.WriteFile(path, []byte("incomplete state"), 0o600); err != nil {
		t.Fatal(err)
	}
	cache := newSummaryCache(ctx, reader.Summary, nil)
	now := time.Now()
	w := db.ReadWindow{From: now.Add(-time.Hour), Until: now.Add(time.Hour)}
	if result, err := cache.get(ctx, w, false); err == nil || result.Total != 0 {
		t.Fatalf("invalid state %+v %v", result, err)
	}
	// A failed refresh must not be presented as a verified empty summary.
	if _, err := cache.get(ctx, w, false); err == nil {
		t.Fatal("failed cache returned empty success")
	}
	if _, err := cache.get(ctx, db.ReadWindow{}, false); err == nil {
		t.Fatal("invalid range accepted")
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, err := cache.get(canceled, w, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writer, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := writer.LogEvent(&db.EventRecord{Command: "echo synthetic", Decision: "SAFE", Source: "hook"}); err != nil {
		t.Fatal(err)
	}
	cache.reset()
	if result, err := cache.get(ctx, w, false); err != nil || result.Total != 1 || result.Stale {
		t.Fatalf("recovery %+v %v", result, err)
	}
	cache.close()
	if _, err := cache.get(ctx, w, false); !errors.Is(err, errSummaryUnavailable) {
		t.Fatal(err)
	}
}
