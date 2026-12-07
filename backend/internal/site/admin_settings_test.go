package site

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestAdminNameSharedAcrossSites(t *testing.T) {
	server, database, root, _ := newSiteAdminTestServer(t)
	if _, err := database.Exec(`INSERT INTO gocms_site (id, name, code) VALUES (2, '分站', 'other');
		INSERT INTO gocms_admin_group (name, permissions, site_ids) VALUES ('Editors', '["content"]', '[2]');
		INSERT INTO gocms_admin_user (username, group_id) SELECT 'editor', id FROM gocms_admin_group WHERE name='Editors'`); err != nil {
		t.Fatal(err)
	}
	editor, err := server.createSession("editor")
	if err != nil {
		t.Fatal(err)
	}
	call := func(token, method, siteID, payload string, status int) string {
		t.Helper()
		res := siteAdminRequest(server, token, method, adminSettingsRoute, siteID, payload)
		if res.Code != status {
			t.Fatalf("%s for site %s returned %d, want %d: %s", method, siteID, res.Code, status, res.Body.String())
		}
		if status != http.StatusOK {
			return ""
		}
		var data map[string]string
		if err := json.Unmarshal(res.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		name, ok := data["admin_name"]
		if !ok {
			t.Fatalf("missing admin_name: %s", res.Body.String())
		}
		return name
	}
	const name = "统一管理台"
	const payload = `{"admin_name":"  统一管理台  "}`
	call("", http.MethodGet, "2", "", http.StatusUnauthorized)
	call(editor, http.MethodPut, "2", payload, http.StatusForbidden)
	call(root, http.MethodPut, "2", `{}`, http.StatusBadRequest)
	if got := call(root, http.MethodGet, "1", "", http.StatusOK); got != "" {
		t.Fatalf("initial admin name = %q", got)
	}
	if got := call(root, http.MethodPut, "2", payload, http.StatusOK); got != name {
		t.Fatalf("saved admin name = %q", got)
	}
	for _, siteID := range []string{"1", "2", "999"} {
		if got := call(editor, http.MethodGet, siteID, "", http.StatusOK); got != name {
			t.Fatalf("admin name from site selector %s = %q", siteID, got)
		}
	}
	var auditSiteID int64
	if err := database.QueryRow(`SELECT site_id FROM gocms_admin_operation WHERE path = ? AND status = 200`, adminSettingsRoute).Scan(&auditSiteID); err != nil || auditSiteID != 0 {
		t.Fatalf("global settings operation recorded against site %d: %v", auditSiteID, err)
	}
	call(root, http.MethodPut, "1", `{"admin_name":" "}`, http.StatusOK)
	if got := call(editor, http.MethodGet, "2", "", http.StatusOK); got != "" {
		t.Fatalf("cleared admin name = %q", got)
	}
}

func TestCustomAdminPathRoutingAndHiding(t *testing.T) {
	server, database, root, _ := newSiteAdminTestServer(t)
	server.ConfigureEmbeddedFrontend(fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte(`<!doctype html><html><head><title>GoCMS</title></head><body><div id="root"></div></body></html>`)},
		"assets/app.js": &fstest.MapFile{Data: []byte(`console.log("ok")`)},
	})

	// Seed a category, a redirect, and an enabled security scan policy to test conflict checks.
	if _, err := database.Exec(`
		INSERT INTO gocms_category (site_id, name, list_path, detail_path) VALUES (1, '新闻', '/news', '/news-item');
		INSERT INTO gocms_redirect (site_id, match_type, source_path, target_url, status_code, enabled) VALUES (1, 'exact', '/legacy-entry', '/news/', 301, 1);
		INSERT INTO gocms_security_config (scope_id, value) VALUES (1, '{"enabled":true,"window_seconds":300,"threshold":5,"ban_scope":"global","ban_seconds":600,"paths":["/trap-zone*"]}');
	`); err != nil {
		t.Fatal(err)
	}

	// Default /admin/ serves index.html with injected <base> and __GOCMS_ADMIN_BASE__.
	res := httptest.NewRecorder()
	server.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/admin/", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("default /admin/ status = %d", res.Code)
	}
	if !strings.Contains(res.Body.String(), `<base href="/admin/" />`) || !strings.Contains(res.Body.String(), `window.__GOCMS_ADMIN_BASE__="/admin"`) {
		t.Fatalf("default index.html missing injected base: %s", res.Body.String())
	}
	if res.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store on index.html, got %q", res.Header().Get("Cache-Control"))
	}

	// Reject invalid and conflicting paths.
	for _, bad := range []string{"/api", "/a/b", "/news", "/news-item", "/legacy-entry", "/trap-zone"} {
		resp := siteAdminRequest(server, root, http.MethodPut, adminSettingsRoute, "1", `{"admin_path":"`+bad+`"}`)
		if resp.Code != http.StatusBadRequest {
			t.Fatalf("PUT admin_path=%q returned %d, want 400: %s", bad, resp.Code, resp.Body.String())
		}
	}

	// Switch to custom admin path /ops-8x2k.
	saveRes := siteAdminRequest(server, root, http.MethodPut, adminSettingsRoute, "1", `{"admin_path":"Ops-8x2k"}`)
	if saveRes.Code != http.StatusOK {
		t.Fatalf("save custom admin_path returned %d: %s", saveRes.Code, saveRes.Body.String())
	}
	var saved map[string]string
	if err := json.Unmarshal(saveRes.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved["admin_path"] != "/ops-8x2k" {
		t.Fatalf("saved admin_path = %q, want /ops-8x2k", saved["admin_path"])
	}

	// Old /admin pages and /api/admin/* endpoints must return 404 (no redirect or leak).
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/admin"},
		{http.MethodGet, "/admin/"},
		{http.MethodGet, "/admin/traffic"},
		{http.MethodGet, "/api/admin/setup-status"},
		{http.MethodPost, "/api/admin/login"},
		{http.MethodGet, "/api/admin/session"},
		{http.MethodGet, "/api/admin/settings"},
	} {
		rec := siteAdminRequest(server, root, tc.method, tc.path, "1", `{}`)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s after custom path returned %d (location=%q), want 404", tc.method, tc.path, rec.Code, rec.Header().Get("Location"))
		}
	}

	// New custom entry redirects bare path to trailing slash.
	bareRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(bareRec, httptest.NewRequest(http.MethodGet, "/ops-8x2k", nil))
	if bareRec.Code != http.StatusTemporaryRedirect || bareRec.Header().Get("Location") != "/ops-8x2k/" {
		t.Fatalf("GET /ops-8x2k = %d (%q), want 307 /ops-8x2k/", bareRec.Code, bareRec.Header().Get("Location"))
	}

	// New custom entry serves SPA HTML with rewritten base and assets.
	spaRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(spaRec, httptest.NewRequest(http.MethodGet, "/ops-8x2k/traffic", nil))
	if spaRec.Code != http.StatusOK || !strings.Contains(spaRec.Body.String(), `<base href="/ops-8x2k/" />`) || !strings.Contains(spaRec.Body.String(), `window.__GOCMS_ADMIN_BASE__="/ops-8x2k"`) {
		t.Fatalf("GET /ops-8x2k/traffic = %d, body = %s", spaRec.Code, spaRec.Body.String())
	}
	assetRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(assetRec, httptest.NewRequest(http.MethodGet, "/ops-8x2k/assets/app.js", nil))
	if assetRec.Code != http.StatusOK || assetRec.Body.String() != `console.log("ok")` {
		t.Fatalf("GET /ops-8x2k/assets/app.js = %d, body = %q", assetRec.Code, assetRec.Body.String())
	}

	// New custom admin API works for both unauthenticated setup-status and authenticated endpoints.
	setupRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(setupRec, httptest.NewRequest(http.MethodGet, "/ops-8x2k/api/setup-status", nil))
	if setupRec.Code != http.StatusOK || !strings.Contains(setupRec.Body.String(), `"needs_setup"`) {
		t.Fatalf("GET /ops-8x2k/api/setup-status = %d: %s", setupRec.Code, setupRec.Body.String())
	}
	settingsRec := siteAdminRequest(server, root, http.MethodGet, "/ops-8x2k/api/settings", "1", "")
	if settingsRec.Code != http.StatusOK || !strings.Contains(settingsRec.Body.String(), `"/ops-8x2k"`) {
		t.Fatalf("GET /ops-8x2k/api/settings = %d: %s", settingsRec.Code, settingsRec.Body.String())
	}
	catsRec := siteAdminRequest(server, root, http.MethodGet, "/ops-8x2k/api/categories?view=options", "1", "")
	if catsRec.Code != http.StatusOK {
		t.Fatalf("GET /ops-8x2k/api/categories?view=options = %d: %s", catsRec.Code, catsRec.Body.String())
	}

	// Redirect and security rules cannot shadow the active custom admin path.
	redRec := siteAdminRequest(server, root, http.MethodPost, "/ops-8x2k/api/redirects", "1", `{"match_type":"exact","source_path":"/ops-8x2k","target_url":"/news/","status_code":301,"enabled":true}`)
	if redRec.Code != http.StatusBadRequest {
		t.Fatalf("POST redirect shadowing custom admin path = %d, want 400: %s", redRec.Code, redRec.Body.String())
	}
	secRec := siteAdminRequest(server, root, http.MethodPut, "/ops-8x2k/api/security/policy", "1", `{"enabled":true,"window_seconds":300,"threshold":5,"ban_scope":"global","ban_seconds":600,"paths":["/ops-8x2k*"]}`)
	if secRec.Code != http.StatusBadRequest {
		t.Fatalf("PUT security policy covering custom admin path = %d, want 400: %s", secRec.Code, secRec.Body.String())
	}

	// Restarting a fresh Server against the same DB loads /ops-8x2k automatically.
	restarted, err := New(database, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if restarted.AdminBasePath() != "/ops-8x2k" {
		t.Fatalf("restarted AdminBasePath = %q, want /ops-8x2k", restarted.AdminBasePath())
	}

	// Resetting back to empty string restores /admin and /api/admin/*.
	resetRec := siteAdminRequest(server, root, http.MethodPut, "/ops-8x2k/api/settings", "1", `{"admin_path":""}`)
	if resetRec.Code != http.StatusOK {
		t.Fatalf("reset admin_path returned %d: %s", resetRec.Code, resetRec.Body.String())
	}
	afterReset := siteAdminRequest(server, root, http.MethodGet, "/api/admin/settings", "1", "")
	if afterReset.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/settings after reset = %d: %s", afterReset.Code, afterReset.Body.String())
	}
}
