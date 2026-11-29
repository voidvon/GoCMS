package site

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"gocms/internal/db"
	"gocms/internal/generator"
)

func TestStorefrontUsesPublishedDevToolsDetectionForItsSite(t *testing.T) {
	server, database, _ := newLanguageTestServer(t)
	ctx := context.Background()
	if _, err := database.Exec(`UPDATE gocms_site SET domain = 'main.example.test' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateSite(ctx, database, &db.Site{Name: "Other", Code: "other", Domain: "other.example.test"}); err != nil {
		t.Fatal(err)
	}
	if err := server.ConfigureStorefront("", "", fstest.MapFS{
		"index.html":     {Data: []byte(`<!doctype html><html><head><title>Shop</title></head><body></body></html>`)},
		"assets/main.js": {Data: []byte(`console.log("shop")`)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveSiteSettingsForSite(ctx, database, 1, map[string]string{db.DevToolsDetectionSetting: "true"}); err != nil {
		t.Fatal(err)
	}
	searchDomain := ""
	assertPage := func(host, route string, want bool) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "http://"+host+route, nil)
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "data-gocms-devtools-lang") != want {
			t.Fatalf("%s%s: expected detection %t, got %d %s", host, route, want, w.Code, w.Body.String())
		}
		if want && searchDomain != "" {
			if !strings.Contains(w.Body.String(), `data-gocms-devtools-search-domain="`+searchDomain+`"`) {
				t.Fatalf("%s%s: missing primary domain in detector script: %s", host, route, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), `data-gocms-devtools-debug-shortcut="testkey"`) {
				t.Fatalf("%s%s: missing published debug shortcut: %s", host, route, w.Body.String())
			}
		} else if strings.Contains(w.Body.String(), "data-gocms-devtools-search-domain") {
			t.Fatalf("%s%s: unexpected Google search: %s", host, route, w.Body.String())
		}
	}
	assertPage("main.example.test", "/shop/cart", false)
	templates := t.TempDir()
	for _, name := range []string{"index.html", "msg.html", "search.html"} {
		if err := os.WriteFile(filepath.Join(templates, name), []byte(`<html><body>Public page</body></html>`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	publisher := generator.Publisher{DB: database, SiteID: 1, Web: server.siteRoot, Data: t.TempDir(), Templates: templates}
	if _, err := publisher.Generate(ctx); err != nil {
		t.Fatal(err)
	}
	assertPage("main.example.test", "/shop/", true)
	assertPage("main.example.test", "/shop/cart", true)
	assertPage("main.example.test", "/shop/assets/main.js", false)
	assertPage("other.example.test", "/shop/cart", false)
	if err := db.SaveSiteSettingsForSite(ctx, database, 1, map[string]string{
		db.DevToolsGoogleSearchSetting:  "true",
		db.DevToolsDebugShortcutSetting: "testkey",
	}); err != nil {
		t.Fatal(err)
	}
	assertPage("main.example.test", "/shop/cart", true)
	if _, err := publisher.Generate(ctx); err != nil {
		t.Fatal(err)
	}
	searchDomain = "main.example.test"
	assertPage("main.example.test", "/shop/cart", true)
	assertPage("other.example.test", "/shop/cart", false)
}
