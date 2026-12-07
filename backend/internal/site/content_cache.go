package site

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gocms/internal/routing"
)

const (
	publicContentCacheTTL      = 5 * time.Second
	publicContentMaxEntries    = 512
	publicContentMaxPayloadLen = 256 * 1024
	maxPublicContentPageSize   = 100
)

type publicQueryKey struct {
	version  uint64
	siteID   int64
	endpoint string
	lang     string
	query    string
	page     int
	pageSize int
}

type cachedJSONPayload struct {
	data      []byte
	expiresAt time.Time
}

type inflightJSONCall struct {
	done chan struct{}
	data []byte
	err  error
}

type langDefaultsPair struct {
	defaultCode  string
	fallbackCode string
}

type categoryDetailRoute struct {
	directory string
	pattern   string
}

type contentQueryCache struct {
	version  atomic.Uint64
	mu       sync.RWMutex
	entries  map[publicQueryKey]cachedJSONPayload
	inflight map[publicQueryKey]*inflightJSONCall
	models   map[int64]map[string]bool
	langs    map[int64]langDefaultsPair
	routes   map[int64]categoryDetailRoute
}

func newContentQueryCache() *contentQueryCache {
	c := &contentQueryCache{
		entries:  make(map[publicQueryKey]cachedJSONPayload),
		inflight: make(map[publicQueryKey]*inflightJSONCall),
		models:   make(map[int64]map[string]bool),
		langs:    make(map[int64]langDefaultsPair),
		routes:   make(map[int64]categoryDetailRoute),
	}
	c.version.Store(1)
	return c
}

func (c *contentQueryCache) invalidate() {
	if c == nil {
		return
	}
	c.version.Add(1)
	c.mu.Lock()
	clear(c.entries)
	clear(c.models)
	clear(c.langs)
	clear(c.routes)
	c.mu.Unlock()
}

func (s *Server) invalidateContentCache() {
	if s == nil || s.contentCache == nil {
		return
	}
	s.contentCache.invalidate()
}

// serveCachedPublicJSON deduplicates concurrent identical public list/search
// queries (singleflight) and caches the serialized JSON response briefly when
// the server runs with an active read pool. Any admin mutation increments the
// cache version and invalidates cached entries immediately.
func (s *Server) serveCachedPublicJSON(
	w http.ResponseWriter,
	ctx context.Context,
	siteID int64,
	endpoint, lang, query string,
	page, pageSize int,
	compute func() (ContentPage, error),
) error {
	if s.readDatabase == nil || s.contentCache == nil {
		result, err := compute()
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, result)
		return nil
	}

	cache := s.contentCache
	key := publicQueryKey{
		version:  cache.version.Load(),
		siteID:   siteID,
		endpoint: endpoint,
		lang:     lang,
		query:    query,
		page:     page,
		pageSize: pageSize,
	}

	now := time.Now()
	cache.mu.RLock()
	if hit, ok := cache.entries[key]; ok && now.Before(hit.expiresAt) {
		payload := hit.data
		cache.mu.RUnlock()
		writeRawJSON(w, http.StatusOK, payload)
		return nil
	}
	cache.mu.RUnlock()

	cache.mu.Lock()
	if hit, ok := cache.entries[key]; ok && time.Now().Before(hit.expiresAt) {
		payload := hit.data
		cache.mu.Unlock()
		writeRawJSON(w, http.StatusOK, payload)
		return nil
	}
	if call, waiting := cache.inflight[key]; waiting {
		cache.mu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return call.err
			}
			writeRawJSON(w, http.StatusOK, call.data)
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	call := &inflightJSONCall{done: make(chan struct{})}
	cache.inflight[key] = call
	cache.mu.Unlock()

	result, err := compute()
	var encoded []byte
	if err == nil {
		encoded, err = json.Marshal(result)
	}

	cache.mu.Lock()
	delete(cache.inflight, key)
	if err == nil && len(encoded) <= publicContentMaxPayloadLen && cache.version.Load() == key.version {
		if len(cache.entries) >= publicContentMaxEntries {
			cutoff := time.Now()
			for k, v := range cache.entries {
				if !cutoff.Before(v.expiresAt) {
					delete(cache.entries, k)
				}
			}
			if len(cache.entries) >= publicContentMaxEntries {
				clear(cache.entries)
			}
		}
		cache.entries[key] = cachedJSONPayload{
			data:      encoded,
			expiresAt: time.Now().Add(publicContentCacheTTL),
		}
	}
	call.data = encoded
	call.err = err
	close(call.done)
	cache.mu.Unlock()

	if err != nil {
		return err
	}
	writeRawJSON(w, http.StatusOK, encoded)
	return nil
}

func writeRawJSON(w http.ResponseWriter, status int, payload []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
	_, _ = w.Write([]byte{'\n'})
}

func (s *Server) batchTranslatableFields(ctx context.Context, modelIDs []int64) map[int64]map[string]bool {
	resolved := make(map[int64]map[string]bool, len(modelIDs))
	if len(modelIDs) == 0 {
		return resolved
	}
	useCache := s.readDatabase != nil && s.contentCache != nil
	if useCache {
		s.contentCache.mu.RLock()
		for _, mid := range modelIDs {
			if cached, ok := s.contentCache.models[mid]; ok {
				resolved[mid] = cached
			}
		}
		s.contentCache.mu.RUnlock()
	}

	for _, mid := range modelIDs {
		if _, ok := resolved[mid]; ok {
			continue
		}
		fields := s.getTranslatableFieldNames(ctx, s.readDB(), mid)
		resolved[mid] = fields
		if useCache {
			s.contentCache.mu.Lock()
			s.contentCache.models[mid] = fields
			s.contentCache.mu.Unlock()
		}
	}
	return resolved
}

func (s *Server) batchCategoryDetailRoutes(ctx context.Context, categoryIDs []int64) (map[int64]categoryDetailRoute, error) {
	routes := make(map[int64]categoryDetailRoute, len(categoryIDs))
	if len(categoryIDs) == 0 {
		return routes, nil
	}

	var missing []int64
	seen := make(map[int64]bool, len(categoryIDs))
	useCache := s.readDatabase != nil && s.contentCache != nil

	if useCache {
		s.contentCache.mu.RLock()
		for _, cid := range categoryIDs {
			if cid <= 0 || seen[cid] {
				continue
			}
			seen[cid] = true
			if cached, ok := s.contentCache.routes[cid]; ok {
				routes[cid] = cached
			} else {
				missing = append(missing, cid)
			}
		}
		s.contentCache.mu.RUnlock()
	} else {
		for _, cid := range categoryIDs {
			if cid > 0 && !seen[cid] {
				seen[cid] = true
				missing = append(missing, cid)
			}
		}
	}

	if len(missing) > 0 {
		placeholders := make([]string, len(missing))
		args := make([]any, len(missing))
		for i, cid := range missing {
			placeholders[i] = "?"
			args[i] = cid
		}
		rows, err := s.readDB().QueryContext(ctx, `
			SELECT "id", COALESCE("detail_path", ''), COALESCE("detail_file_pattern", '')
			FROM "gocms_category"
			WHERE "id" IN (`+strings.Join(placeholders, ",")+`)`, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		fetched := make(map[int64]categoryDetailRoute, len(missing))
		for rows.Next() {
			var cid int64
			var storedDir, storedPattern string
			if err := rows.Scan(&cid, &storedDir, &storedPattern); err != nil {
				return nil, err
			}
			dir := routing.DefaultDetailPath
			if storedDir != "" {
				dir = storedDir
			}
			pat := routing.DefaultDetailPattern
			if storedPattern != "" {
				pat = storedPattern
			}
			normDir, err := routing.NormalizeDirectory(dir)
			if err != nil {
				return nil, err
			}
			route := categoryDetailRoute{directory: normDir, pattern: pat}
			routes[cid] = route
			fetched[cid] = route
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		// Fill default route for any referenced category IDs that no longer exist.
		defaultDir, err := routing.NormalizeDirectory(routing.DefaultDetailPath)
		if err != nil {
			return nil, err
		}
		defaultRoute := categoryDetailRoute{directory: defaultDir, pattern: routing.DefaultDetailPattern}
		for _, cid := range missing {
			if _, ok := routes[cid]; !ok {
				routes[cid] = defaultRoute
				fetched[cid] = defaultRoute
			}
		}

		if useCache && len(fetched) > 0 {
			s.contentCache.mu.Lock()
			for cid, route := range fetched {
				s.contentCache.routes[cid] = route
			}
			s.contentCache.mu.Unlock()
		}
	}

	return routes, nil
}
