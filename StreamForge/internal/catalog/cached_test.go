package catalog

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type memoryCache struct {
	mu     sync.Mutex
	values map[string][]byte
	fail   bool
}

func (c *memoryCache) Get(_ context.Context, key string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail {
		return nil, errors.New("redis unavailable")
	}
	v, ok := c.values[key]
	if !ok {
		return nil, errors.New("miss")
	}
	return v, nil
}
func (c *memoryCache) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail {
		return errors.New("redis unavailable")
	}
	c.values[key] = append([]byte(nil), value...)
	return nil
}
func (*memoryCache) Close() error { return nil }

type countingStore struct{ calls int }

func (s *countingStore) SearchTracks(context.Context, string, string, string, string, int, string) ([]Track, int, string, error) {
	s.calls++
	return []Track{}, 0, "", nil
}
func (s *countingStore) Track(context.Context, string) (Track, error) {
	s.calls++
	return Track{ID: "track"}, nil
}
func (s *countingStore) Album(context.Context, string) (Album, error) {
	s.calls++
	return Album{ID: "album"}, nil
}
func (s *countingStore) Artist(context.Context, string) (Artist, error) {
	s.calls++
	return Artist{ID: "artist"}, nil
}

func TestCatalogDetailsUseCache(t *testing.T) {
	store := &countingStore{}
	c := &memoryCache{values: map[string][]byte{}}
	cached := WithCache(store, c)
	for range 2 {
		if _, err := cached.Track(context.Background(), "id"); err != nil {
			t.Fatal(err)
		}
	}
	if store.calls != 1 {
		t.Fatalf("database calls=%d want 1", store.calls)
	}
}
func TestCatalogCacheFailureFallsBack(t *testing.T) {
	store := &countingStore{}
	cached := WithCache(store, &memoryCache{fail: true})
	got, err := cached.Track(context.Background(), "id")
	if err != nil || got.ID != "track" || store.calls != 1 {
		t.Fatalf("got=%+v err=%v calls=%d", got, err, store.calls)
	}
}
func TestSearchCacheKeyIsStableAndIncludesPagination(t *testing.T) {
	a := searchKey("jazz", "artist", "", "", 25, "")
	if a != searchKey("jazz", "artist", "", "", 25, "") {
		t.Fatal("same query produced different keys")
	}
	if a == searchKey("jazz", "artist", "", "", 25, "cursor") {
		t.Fatal("different page collided")
	}
	if len(a) > 100 {
		t.Fatalf("cache key is not bounded: %d", len(a))
	}
}
