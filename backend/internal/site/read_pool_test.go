package site

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gocms/internal/db"
)

func TestReadPoolServesPublicReadsDuringActiveWriteTx(t *testing.T) {
	t.Setenv("GOCMS_PAYMENT_KEY", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("r", 32))))
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "live.db")

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer database.Close()
	if err := db.CreateSchema(ctx, database); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	server, err := New(database, filepath.Join(tmpDir, "web"))
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	server.ConfigurePublishing(filepath.Clean("../../templates"), filepath.Join(tmpDir, "data"), "", "", "")
	if err := server.StartReadPool(ctx); err != nil {
		t.Fatalf("start read pool: %v", err)
	}
	defer server.CloseReadPool()

	seedTestAdmin(t, server)
	adminToken, err := server.createSession("gocms")
	if err != nil {
		t.Fatalf("create admin session: %v", err)
	}

	// Create a published item before locking the writer.
	createRes := categoryRequest(t, server, adminToken, http.MethodPost, "/api/admin/content",
		`{"title":"Committed Entry","summary":"Visible to readers","body":"<p>Body</p>","visible":1}`)
	if createRes.Code != http.StatusOK {
		t.Fatalf("seed content: %d %s", createRes.Code, createRes.Body.String())
	}

	// Acquire and hold the sole writer connection inside an active transaction.
	writerConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire writer conn: %v", err)
	}
	defer writerConn.Close()
	if _, err := writerConn.ExecContext(ctx, `BEGIN IMMEDIATE; INSERT INTO gocms_content (site_id, title, visible) VALUES (1, 'Uncommitted Draft', 1)`); err != nil {
		t.Fatalf("begin immediate write: %v", err)
	}

	// All public read endpoints and incremental publishing must succeed promptly
	// via the concurrent read pool without waiting on the blocked writer handle.
	handler := server.Handler()
	for _, path := range []string{
		"/api/health",
		"/api/content?page=1&page_size=10",
		"/api/search?q=Committed",
		"/api/commerce/catalog",
	} {
		start := time.Now()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s during writer lock = %d: %s", path, rec.Code, rec.Body.String())
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("GET %s blocked on writer for %s", path, elapsed)
		}
		if strings.Contains(rec.Body.String(), "Uncommitted Draft") {
			t.Fatalf("GET %s leaked uncommitted row", path)
		}
	}

	pub := server.publicationForSite(ctx, 1)
	if _, err := pub.publisherSnapshot().Generate(ctx); err != nil {
		t.Fatalf("publish site during active writer lock failed: %v", err)
	}

	if _, err := writerConn.ExecContext(ctx, `COMMIT`); err != nil {
		t.Fatalf("commit writer: %v", err)
	}

	// Immediately after commit, read pool must see the newly committed row.
	req := httptest.NewRequest(http.MethodGet, "/api/search?q=Uncommitted", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Uncommitted Draft") {
		t.Fatalf("committed row not visible to read pool: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSiteLookupCacheInvalidatedOnAdminMutations(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()
	database, err := db.Open(filepath.Join(tmpDir, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := db.CreateSchema(ctx, database); err != nil {
		t.Fatal(err)
	}

	server, err := New(database, filepath.Join(tmpDir, "web"))
	if err != nil {
		t.Fatal(err)
	}
	if err := server.StartReadPool(ctx); err != nil {
		t.Fatal(err)
	}
	defer server.CloseReadPool()

	seedTestAdmin(t, server)
	adminToken, err := server.createSession("gocms")
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()

	// Create a secondary active site bound to tenant.example.test.
	createSiteRes := categoryRequest(t, server, adminToken, http.MethodPost, "/api/admin/sites",
		`{"name":"Tenant Site","code":"tenant","domain":"tenant.example.test","status":"active"}`)
	if createSiteRes.Code != http.StatusCreated {
		t.Fatalf("create site: %d %s", createSiteRes.Code, createSiteRes.Body.String())
	}

	// Warm up the site lookup cache on public endpoint.
	warmReq := httptest.NewRequest(http.MethodGet, "http://tenant.example.test/api/health", nil)
	warmRec := httptest.NewRecorder()
	handler.ServeHTTP(warmRec, warmReq)
	if warmRec.Code != http.StatusOK {
		t.Fatalf("warm health check = %d: %s", warmRec.Code, warmRec.Body.String())
	}

	// Disable site 2 via admin API and verify cache invalidates immediately (no stale 200 within TTL).
	disableRes := categoryRequest(t, server, adminToken, http.MethodPut, "/api/admin/sites/2",
		`{"name":"Tenant Site","code":"tenant","domain":"tenant.example.test","status":"disabled"}`)
	if disableRes.Code != http.StatusOK {
		t.Fatalf("disable site: %d %s", disableRes.Code, disableRes.Body.String())
	}

	checkReq := httptest.NewRequest(http.MethodGet, "http://tenant.example.test/api/health", nil)
	checkRec := httptest.NewRecorder()
	handler.ServeHTTP(checkRec, checkReq)
	if checkRec.Code != http.StatusForbidden {
		t.Fatalf("expected immediate 403 after disabling cached site, got %d: %s", checkRec.Code, checkRec.Body.String())
	}
}

func TestContentQueryCacheInvalidationAndOverflowPage(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()
	database, err := db.Open(filepath.Join(tmpDir, "content_cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := db.CreateSchema(ctx, database); err != nil {
		t.Fatal(err)
	}

	server, err := New(database, filepath.Join(tmpDir, "web"))
	if err != nil {
		t.Fatal(err)
	}
	if err := server.StartReadPool(ctx); err != nil {
		t.Fatal(err)
	}
	defer server.CloseReadPool()

	seedTestAdmin(t, server)
	adminToken, err := server.createSession("gocms")
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()

	// Create category with custom detail route.
	catRes := categoryRequest(t, server, adminToken, http.MethodPost, "/api/admin/categories",
		`{"name":"Docs","detail_path":"docs","detail_file_pattern":"{id}.html"}`)
	if catRes.Code != http.StatusOK {
		t.Fatalf("create category: %d %s", catRes.Code, catRes.Body.String())
	}
	cid := categoryID(t, database, "Docs")

	c1 := categoryRequest(t, server, adminToken, http.MethodPost, "/api/admin/content",
		`{"title":"Alpha One","route_key":"alpha-1","category_id":`+itoa64(cid)+`,"visible":1}`)
	c2 := categoryRequest(t, server, adminToken, http.MethodPost, "/api/admin/content",
		`{"title":"Alpha Two","route_key":"alpha-2","category_id":`+itoa64(cid)+`,"visible":1}`)
	if c1.Code != http.StatusOK || c2.Code != http.StatusOK {
		t.Fatalf("seed contents failed: %d / %d", c1.Code, c2.Code)
	}

	// Warm search cache and verify custom category URL resolution.
	first := searchRequest(t, server, "/api/search?q=Alpha&page=1&page_size=10")
	if first.Total != 2 || len(first.Items) != 2 {
		t.Fatalf("initial search = %+v, want 2 items", first)
	}
	rawSearch := httptest.NewRecorder()
	handler.ServeHTTP(rawSearch, httptest.NewRequest(http.MethodGet, "/api/search?q=Alpha&page=1&page_size=10", nil))
	if !strings.Contains(rawSearch.Body.String(), `"/docs/alpha-1"`) {
		t.Fatalf("expected custom category route in search JSON, got: %s", rawSearch.Body.String())
	}

	// Overflow page (page=3, page_size=2 for 2 total matches) must still report Total=2 with empty Items.
	overflow := searchRequest(t, server, "/api/search?q=Alpha&page=3&page_size=2")
	if overflow.Total != 2 || len(overflow.Items) != 0 {
		t.Fatalf("overflow search = %+v, want Total=2 Items=[]", overflow)
	}

	// Add a third item via admin API: cached query must invalidate immediately.
	c3 := categoryRequest(t, server, adminToken, http.MethodPost, "/api/admin/content",
		`{"title":"Alpha Three","route_key":"alpha-3","category_id":`+itoa64(cid)+`,"visible":1}`)
	if c3.Code != http.StatusOK {
		t.Fatalf("create third content: %d %s", c3.Code, c3.Body.String())
	}
	afterAdd := searchRequest(t, server, "/api/search?q=Alpha&page=1&page_size=10")
	if afterAdd.Total != 3 || len(afterAdd.Items) != 3 {
		t.Fatalf("stale search cache after content creation: got Total=%d len=%d, want 3", afterAdd.Total, len(afterAdd.Items))
	}

	// Update category detail_path: cached routes and search JSON must update immediately.
	updCat := categoryRequest(t, server, adminToken, http.MethodPut, "/api/admin/categories/"+itoa64(cid),
		`{"name":"Docs","detail_path":"guides","detail_file_pattern":"{id}.html"}`)
	if updCat.Code != http.StatusOK {
		t.Fatalf("update category route: %d %s", updCat.Code, updCat.Body.String())
	}
	rawAfterRoute := httptest.NewRecorder()
	handler.ServeHTTP(rawAfterRoute, httptest.NewRequest(http.MethodGet, "/api/search?q=Alpha&page=1&page_size=10", nil))
	if !strings.Contains(rawAfterRoute.Body.String(), `"/guides/alpha-3"`) {
		t.Fatalf("stale category route after category update: %s", rawAfterRoute.Body.String())
	}
}

func itoa64(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
