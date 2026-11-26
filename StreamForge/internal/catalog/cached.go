package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"StreamForge/internal/platform/cache"
	"StreamForge/internal/platform/metrics"
	"go.opentelemetry.io/otel"
	"golang.org/x/sync/singleflight"
)

type CachedStore struct {
	next    Store
	cache   cache.Cache
	group   singleflight.Group
	metrics *metrics.Registry
}

func WithCache(next Store, c cache.Cache) *CachedStore { return &CachedStore{next: next, cache: c} }
func WithCacheMetrics(next Store, c cache.Cache, m *metrics.Registry) *CachedStore {
	return &CachedStore{next: next, cache: c, metrics: m}
}

type searchResult struct {
	Items      []Track `json:"items"`
	Total      int     `json:"total"`
	NextCursor string  `json:"next_cursor"`
}

func (s *CachedStore) SearchTracks(ctx context.Context, q, artist, album, genre string, limit int, cursor string) ([]Track, int, string, error) {
	key := searchKey(q, artist, album, genre, limit, cursor)
	result, err := cacheDo(s, ctx, key, 30*time.Second, func() (searchResult, error) {
		items, total, next, e := s.next.SearchTracks(ctx, q, artist, album, genre, limit, cursor)
		return searchResult{items, total, next}, e
	})
	return result.Items, result.Total, result.NextCursor, err
}
func searchKey(q, artist, album, genre string, limit int, cursor string) string {
	query := struct {
		Q, Artist, Album, Genre string
		Limit                   int
		Cursor                  string
	}{q, artist, album, genre, limit, cursor}
	b, _ := json.Marshal(query)
	sum := sha256.Sum256(b)
	return "streamforge:v1:catalog:search:" + hex.EncodeToString(sum[:])
}
func (s *CachedStore) Track(ctx context.Context, id string) (Track, error) {
	return cacheDo(s, ctx, "streamforge:v1:catalog:track:"+id, 5*time.Minute, func() (Track, error) { return s.next.Track(ctx, id) })
}
func (s *CachedStore) Album(ctx context.Context, id string) (Album, error) {
	return cacheDo(s, ctx, "streamforge:v1:catalog:album:"+id, 5*time.Minute, func() (Album, error) { return s.next.Album(ctx, id) })
}
func (s *CachedStore) Artist(ctx context.Context, id string) (Artist, error) {
	return cacheDo(s, ctx, "streamforge:v1:catalog:artist:"+id, 5*time.Minute, func() (Artist, error) { return s.next.Artist(ctx, id) })
}
func cacheDo[T any](s *CachedStore, ctx context.Context, key string, ttl time.Duration, load func() (T, error)) (T, error) {
	ctx, span := otel.Tracer("streamforge/redis").Start(ctx, "cache.get")
	defer span.End()
	if raw, err := s.cache.Get(ctx, key); err == nil {
		var value T
		if json.Unmarshal(raw, &value) == nil {
			if s.metrics != nil {
				s.metrics.Inc("redis_cache_hits")
			}
			return value, nil
		}
	} else if !errors.Is(err, cache.ErrMiss) && s.metrics != nil {
		s.metrics.Inc("redis_cache_errors")
	}
	if s.metrics != nil {
		s.metrics.Inc("redis_cache_misses")
	}
	result, err, _ := s.group.Do(key, func() (any, error) {
		if raw, e := s.cache.Get(ctx, key); e == nil {
			var v T
			if json.Unmarshal(raw, &v) == nil {
				return v, nil
			}
		} else if !errors.Is(e, cache.ErrMiss) && s.metrics != nil {
			s.metrics.Inc("redis_cache_errors")
		}
		v, e := load()
		if e != nil {
			return nil, e
		}
		if raw, e := json.Marshal(v); e == nil {
			if setErr := s.cache.Set(ctx, key, raw, ttl); setErr != nil && s.metrics != nil {
				s.metrics.Inc("redis_cache_errors")
			}
		}
		return v, nil
	})
	if err != nil {
		var zero T
		return zero, err
	}
	value, ok := result.(T)
	if !ok {
		var zero T
		return zero, errors.New("cache returned an unexpected value type")
	}
	return value, nil
}
