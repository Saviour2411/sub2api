package admin

import (
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSnapshotCacheBoundsAndExpiredRanges(t *testing.T) {
	cache := newSnapshotCache(time.Minute)
	for i := 0; i < snapshotCacheMaxEntries; i++ {
		cache.Set(strconv.Itoa(i), i)
	}
	cache.Set("new-second-range", 1)
	require.Len(t, cache.items, snapshotCacheMaxEntries)
	cache.Set("new-second-range", 2)
	require.Len(t, cache.items, snapshotCacheMaxEntries)
	for key, item := range cache.items {
		item.ExpiresAt = time.Now().Add(-time.Second)
		cache.items[key] = item
	}
	cache.Set("fresh", 3)
	require.Len(t, cache.items, 1)
	entry, ok := cache.Get("fresh")
	require.True(t, ok)
	require.Equal(t, 3, entry.Payload)
}

func TestSnapshotCacheConcurrentBoundedRanges(t *testing.T) {
	cache := newSnapshotCache(time.Minute)
	var workers sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		workers.Add(1)
		go func(worker int) {
			defer workers.Done()
			for i := 0; i < 200; i++ {
				key := strconv.Itoa(worker*200 + i)
				cache.Set(key, i)
				cache.Get(key)
			}
		}(worker)
	}
	workers.Wait()
	require.LessOrEqual(t, len(cache.items), snapshotCacheMaxEntries)
}
