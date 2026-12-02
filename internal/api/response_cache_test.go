package api

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeResponseCacheBackend struct {
	mu      sync.Mutex
	entries map[string]fakeResponseCacheEntry
	loads   int
	stores  int
	deletes int
}

type fakeResponseCacheEntry struct {
	response cachedResponse
	ttl      time.Duration
}

func newFakeResponseCacheBackend() *fakeResponseCacheBackend {
	return &fakeResponseCacheBackend{
		entries: make(map[string]fakeResponseCacheEntry),
	}
}

func (f *fakeResponseCacheBackend) Load(
	_ context.Context,
	key string,
) (cachedResponse, time.Duration, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loads++
	entry, ok := f.entries[key]
	return cloneCachedResponse(entry.response), entry.ttl, ok
}

func (f *fakeResponseCacheBackend) Store(
	_ context.Context,
	key string,
	response cachedResponse,
	ttl time.Duration,
) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stores++
	f.entries[key] = fakeResponseCacheEntry{
		response: cloneCachedResponse(response),
		ttl:      ttl,
	}
}

func (f *fakeResponseCacheBackend) DeleteMatching(
	_ context.Context,
	pattern string,
) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes++
	match := cacheGlob(pattern)
	for key := range f.entries {
		if match.MatchString(key) {
			delete(f.entries, key)
		}
	}
}

func TestResponseCacheWritesThroughAndServesL1First(t *testing.T) {
	shared := newFakeResponseCacheBackend()
	cache := newResponseCache(shared, 1024)
	entry := cachedResponse{
		ContentType: "application/json",
		Body:        []byte(`{"source":"database"}`),
	}

	cache.Store(context.Background(), "response", entry, time.Minute)
	got, ok := cache.Load(context.Background(), "response")
	if !ok || string(got.Body) != string(entry.Body) {
		t.Fatalf("L1 response = %q, %v", got.Body, ok)
	}
	if shared.stores != 1 {
		t.Fatalf("L2 stores = %d, want 1", shared.stores)
	}
	if shared.loads != 0 {
		t.Fatalf("L2 loads = %d, want 0 for an L1 hit", shared.loads)
	}
}

func TestResponseCacheMutableEntriesInvalidateAcrossReplicas(t *testing.T) {
	for _, key := range []string{"shrike:api:build:/coalitions", "shrike:web-api:build:battle:123", "shrike:web-api:build:announcements:canonical", "shrike:api:build:/user/announcements/active"} {
		t.Run(key, func(t *testing.T) {
			shared := newFakeResponseCacheBackend()
			first := newResponseCache(shared, 4096)
			second := newResponseCache(shared, 4096)
			ctx := context.Background()
			first.Store(ctx, key, cachedResponse{Body: []byte("old")}, time.Minute)
			if _, ok := second.Load(ctx, key); !ok {
				t.Fatal("second replica did not warm its cache")
			}
			first.DeleteMatching(ctx, key)
			if _, ok := second.Load(ctx, key); ok {
				t.Fatal("second replica retained invalidated data")
			}
		})
	}
}

func TestBattleInvalidationCoversAllCacheNamespaces(t *testing.T) {
	shared := newFakeResponseCacheBackend()
	writer := newResponseCache(shared, 4096)
	reader := newResponseCache(shared, 4096)
	ctx := context.Background()
	keys := []string{
		"shrike:homepage:v1:build:killmail-battle-range:456",
		"shrike:homepage:v1:build:killmail-battle-summary:1:2:3:4:5:6",
		"shrike:homepage:v1:build:killmail-battle-core:1:2:3:4:5:6",
		"shrike:homepage:v1:build:killmail-battle-detail:1:2:3:4:5:6:123",
		"shrike:homepage:v1:build:battle-losses:1:2:3:123",
		"shrike:web-api:build:battle:123",
		"shrike:api:build:/battles/123",
		"web:shrike:api:build:/battles",
	}
	for _, key := range keys {
		writer.Store(ctx, key, cachedResponse{Body: []byte("old")}, time.Minute)
		if _, ok := reader.Load(ctx, key); !ok {
			t.Fatalf("warm %s", key)
		}
	}
	invalidateConflictBattleCache(ctx, Options{responseCache: writer})
	for _, key := range keys {
		if _, ok := reader.Load(ctx, key); ok {
			t.Fatalf("stale battle survived: %s", key)
		}
	}
}

func TestResponseCachePromotesL2HitIntoL1(t *testing.T) {
	shared := newFakeResponseCacheBackend()
	shared.entries["response"] = fakeResponseCacheEntry{
		response: cachedResponse{
			ContentType: "application/json",
			Body:        []byte(`{"source":"valkey"}`),
		},
		ttl: time.Minute,
	}
	cache := newResponseCache(shared, 1024)

	for i := range 2 {
		got, ok := cache.Load(context.Background(), "response")
		if !ok || string(got.Body) != `{"source":"valkey"}` {
			t.Fatalf("load %d = %q, %v", i, got.Body, ok)
		}
	}
	if shared.loads != 1 {
		t.Fatalf("L2 loads = %d, want 1 after promotion", shared.loads)
	}
}

func TestResponseCacheCollapsesConcurrentLoads(t *testing.T) {
	cache := newResponseCache(nil, 1024)
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	load := func() (any, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return "database", nil
	}

	const requests = 12
	results := make(chan string, requests)
	var ready sync.WaitGroup
	ready.Add(requests)
	for range requests {
		go func() {
			ready.Done()
			value, err, _ := cache.LoadOnce(context.Background(), "same-key", load)
			if err != nil {
				results <- err.Error()
				return
			}
			results <- value.(string)
		}()
	}
	ready.Wait()
	<-started
	// Give every ready goroutine time to join the in-flight singleflight call.
	// The loader remains blocked, so this wait cannot hide duplicate execution.
	time.Sleep(20 * time.Millisecond)
	close(release)
	for range requests {
		if got := <-results; got != "database" {
			t.Fatalf("result = %q, want database", got)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("loader calls = %d, want 1", got)
	}
}

func TestResponseLRUEvictsLeastRecentlyUsed(t *testing.T) {
	now := time.Now()
	response := cachedResponse{
		ContentType: "text/plain",
		Body:        []byte("same-size"),
	}
	size := cachedResponseSize("a", response)
	cache := newResponseLRU(2 * size)

	cache.Put("a", response, time.Minute, now)
	cache.Put("b", response, time.Minute, now)
	if _, ok := cache.Get("a", now); !ok {
		t.Fatal("entry a was not present before eviction")
	}
	cache.Put("c", response, time.Minute, now)

	if _, ok := cache.Get("a", now); !ok {
		t.Error("recently read entry a was evicted")
	}
	if _, ok := cache.Get("b", now); ok {
		t.Error("least recently used entry b survived")
	}
	if _, ok := cache.Get("c", now); !ok {
		t.Error("new entry c was not retained")
	}
}

func TestResponseLRUDoesNotOutliveTTL(t *testing.T) {
	now := time.Now()
	cache := newResponseLRU(1024)
	cache.Put("response", cachedResponse{
		ContentType: "application/json",
		Body:        []byte(`{"fresh":true}`),
	}, time.Minute, now)

	if _, ok := cache.Get("response", now.Add(time.Minute)); ok {
		t.Error("entry survived its time to live")
	}
}

func TestResponseCacheNormalizesContentTypeInBothTiers(t *testing.T) {
	shared := newFakeResponseCacheBackend()
	cache := newResponseCache(shared, 1024)
	cache.Store(context.Background(), "response", cachedResponse{
		Body: []byte(`{"ok":true}`),
	}, time.Minute)

	got, ok := cache.Load(context.Background(), "response")
	if !ok || got.ContentType != "application/json" {
		t.Fatalf("L1 content type = %q, %v", got.ContentType, ok)
	}
	if got := shared.entries["response"].response.ContentType; got !=
		"application/json" {
		t.Fatalf("L2 content type = %q", got)
	}
}

func TestResponseCacheRetainsStaleEntry(t *testing.T) {
	cache := newResponseCache(nil, 1024)
	cache.StoreStale(context.Background(), "response", cachedResponse{
		Body: []byte(`{"ok":true}`),
	}, time.Millisecond, time.Minute)

	time.Sleep(2 * time.Millisecond)
	if _, ok := cache.Load(context.Background(), "response"); ok {
		t.Fatal("stale entry was returned as fresh")
	}
	entry, fresh, ok := cache.LoadState(context.Background(), "response")
	if !ok || fresh || string(entry.Body) != `{"ok":true}` {
		t.Fatalf("stale entry = %q, fresh %v, found %v", entry.Body, fresh, ok)
	}
}

func TestResponseCacheDeleteMatchingInvalidatesBothTiers(t *testing.T) {
	shared := newFakeResponseCacheBackend()
	cache := newResponseCache(shared, 4096)
	for _, key := range []string{
		"shrike:web-api:dev:battles",
		"shrike:web-api:dev:campaigns",
	} {
		cache.Store(context.Background(), key, cachedResponse{
			ContentType: "application/json",
			Body:        []byte(key),
		}, time.Minute)
	}

	cache.DeleteMatching(context.Background(), "shrike:web-api:*:*battle*")
	if _, ok := cache.Load(
		context.Background(),
		"shrike:web-api:dev:battles",
	); ok {
		t.Error("matching entry survived invalidation")
	}
	if _, ok := cache.Load(
		context.Background(),
		"shrike:web-api:dev:campaigns",
	); !ok {
		t.Error("non-matching entry was invalidated")
	}
	if shared.deletes != 1 {
		t.Fatalf("L2 invalidations = %d, want 1", shared.deletes)
	}
}

func TestResponseLRUReplacementAndBodyOwnership(t *testing.T) {
	cache := newResponseLRU(16)
	now := time.Now()
	key := "key"
	body := []byte("first")
	cache.Put(key, cachedResponse{Body: body}, time.Minute, now)
	body[0] = 'x'
	first, ok := cache.Get(key, now)
	if !ok || string(first.Body) != "first" {
		t.Fatal("cache retained the caller's mutable buffer")
	}
	first.Body[0] = 'y'
	second, ok := cache.Get(key, now)
	if !ok || string(second.Body) != "first" {
		t.Fatal("cache exposed its own buffer")
	}
	cache.Put(key, cachedResponse{Body: make([]byte, 17)}, time.Minute, now)
	if _, ok := cache.Get(key, now); ok {
		t.Fatal("oversized replacement left the old response in cache")
	}
}

func BenchmarkResponseLRUOversizedReplacement(b *testing.B) {
	cache := newResponseLRU(1 << 20)
	body := cachedResponse{Body: make([]byte, 2<<20)}
	now := time.Now()
	b.ReportAllocs()
	for b.Loop() {
		cache.Put("response", body, time.Minute, now)
	}
}
