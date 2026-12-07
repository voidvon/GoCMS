package site

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"gocms/internal/db"
)

const (
	siteLookupCacheTTL     = 2 * time.Second
	siteLookupMaxHostItems = 256
)

type cachedSiteResult struct {
	site     *db.Site
	notFound bool
}

type siteLookupCache struct {
	mu          sync.RWMutex
	refreshedAt time.Time
	byHost      map[string]cachedSiteResult
	byID        map[int64]cachedSiteResult
	hasDefault  bool
	defaultSite cachedSiteResult
}

func newSiteLookupCache() *siteLookupCache {
	return &siteLookupCache{
		byHost: make(map[string]cachedSiteResult),
		byID:   make(map[int64]cachedSiteResult),
	}
}

func cloneSite(src *db.Site) *db.Site {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

func (c *siteLookupCache) invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	clear(c.byHost)
	clear(c.byID)
	c.hasDefault = false
	c.defaultSite = cachedSiteResult{}
	c.refreshedAt = time.Time{}
	c.mu.Unlock()
}

func (c *siteLookupCache) resetIfExpiredLocked(now time.Time) {
	if c.refreshedAt.IsZero() || now.Sub(c.refreshedAt) >= siteLookupCacheTTL || len(c.byHost) >= siteLookupMaxHostItems {
		clear(c.byHost)
		clear(c.byID)
		c.hasDefault = false
		c.defaultSite = cachedSiteResult{}
		c.refreshedAt = now
	}
}

type requestSiteMemoKey struct{}

type requestSiteMemo struct {
	byHost      map[string]cachedSiteResult
	byID        map[int64]cachedSiteResult
	hasDefault  bool
	defaultSite cachedSiteResult
}

func withRequestSiteMemo(ctx context.Context) context.Context {
	if _, ok := ctx.Value(requestSiteMemoKey{}).(*requestSiteMemo); ok {
		return ctx
	}
	return context.WithValue(ctx, requestSiteMemoKey{}, &requestSiteMemo{
		byHost: make(map[string]cachedSiteResult, 2),
		byID:   make(map[int64]cachedSiteResult, 2),
	})
}

func (s *Server) invalidateSiteCache() {
	if s == nil {
		return
	}
	if s.siteCache != nil {
		s.siteCache.invalidate()
	}
	if s.security != nil {
		s.security.Invalidate()
	}
}

func unpackCachedSite(entry cachedSiteResult) (*db.Site, error) {
	if entry.notFound {
		return nil, sql.ErrNoRows
	}
	return cloneSite(entry.site), nil
}

func (s *Server) lookupSiteByHost(ctx context.Context, rawHost string) (*db.Site, error) {
	if s.database == nil {
		return nil, sql.ErrNoRows
	}
	key := db.NormalizeDomain(rawHost)

	if s.readDatabase != nil && s.siteCache != nil {
		s.siteCache.mu.RLock()
		fresh := !s.siteCache.refreshedAt.IsZero() && time.Since(s.siteCache.refreshedAt) < siteLookupCacheTTL
		entry, ok := s.siteCache.byHost[key]
		s.siteCache.mu.RUnlock()
		if fresh && ok {
			return unpackCachedSite(entry)
		}
	} else if memo, ok := ctx.Value(requestSiteMemoKey{}).(*requestSiteMemo); ok {
		if entry, exists := memo.byHost[key]; exists {
			return unpackCachedSite(entry)
		}
	}

	matched, err := db.GetSiteByHost(ctx, s.readDB(), rawHost)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	res := cachedSiteResult{site: cloneSite(matched), notFound: errors.Is(err, sql.ErrNoRows) || matched == nil}

	if s.readDatabase != nil && s.siteCache != nil {
		now := time.Now()
		s.siteCache.mu.Lock()
		s.siteCache.resetIfExpiredLocked(now)
		s.siteCache.byHost[key] = res
		s.siteCache.mu.Unlock()
	} else if memo, ok := ctx.Value(requestSiteMemoKey{}).(*requestSiteMemo); ok {
		memo.byHost[key] = res
	}
	return unpackCachedSite(res)
}

func (s *Server) lookupSiteByID(ctx context.Context, id int64) (*db.Site, error) {
	if s.database == nil {
		return nil, sql.ErrNoRows
	}

	if s.readDatabase != nil && s.siteCache != nil {
		s.siteCache.mu.RLock()
		fresh := !s.siteCache.refreshedAt.IsZero() && time.Since(s.siteCache.refreshedAt) < siteLookupCacheTTL
		entry, ok := s.siteCache.byID[id]
		s.siteCache.mu.RUnlock()
		if fresh && ok {
			return unpackCachedSite(entry)
		}
	} else if memo, ok := ctx.Value(requestSiteMemoKey{}).(*requestSiteMemo); ok {
		if entry, exists := memo.byID[id]; exists {
			return unpackCachedSite(entry)
		}
	}

	matched, err := db.GetSiteByID(ctx, s.readDB(), id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	res := cachedSiteResult{site: cloneSite(matched), notFound: errors.Is(err, sql.ErrNoRows) || matched == nil}

	if s.readDatabase != nil && s.siteCache != nil {
		now := time.Now()
		s.siteCache.mu.Lock()
		s.siteCache.resetIfExpiredLocked(now)
		s.siteCache.byID[id] = res
		s.siteCache.mu.Unlock()
	} else if memo, ok := ctx.Value(requestSiteMemoKey{}).(*requestSiteMemo); ok {
		memo.byID[id] = res
	}
	return unpackCachedSite(res)
}

func (s *Server) lookupDefaultSite(ctx context.Context) (*db.Site, error) {
	if s.database == nil {
		return nil, sql.ErrNoRows
	}

	if s.readDatabase != nil && s.siteCache != nil {
		s.siteCache.mu.RLock()
		fresh := !s.siteCache.refreshedAt.IsZero() && time.Since(s.siteCache.refreshedAt) < siteLookupCacheTTL
		ok := s.siteCache.hasDefault
		entry := s.siteCache.defaultSite
		s.siteCache.mu.RUnlock()
		if fresh && ok {
			return unpackCachedSite(entry)
		}
	} else if memo, ok := ctx.Value(requestSiteMemoKey{}).(*requestSiteMemo); ok && memo.hasDefault {
		return unpackCachedSite(memo.defaultSite)
	}

	matched, err := db.GetDefaultSite(ctx, s.readDB())
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	res := cachedSiteResult{site: cloneSite(matched), notFound: errors.Is(err, sql.ErrNoRows) || matched == nil}

	if s.readDatabase != nil && s.siteCache != nil {
		now := time.Now()
		s.siteCache.mu.Lock()
		s.siteCache.resetIfExpiredLocked(now)
		s.siteCache.defaultSite = res
		s.siteCache.hasDefault = true
		s.siteCache.mu.Unlock()
	} else if memo, ok := ctx.Value(requestSiteMemoKey{}).(*requestSiteMemo); ok {
		memo.defaultSite = res
		memo.hasDefault = true
	}
	return unpackCachedSite(res)
}
