package generator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/template"

	"gocms/internal/db"
)

func TestContentProtectionPublishesOnlyOnDetails(t *testing.T) {
	p := incrementalFixture(t)
	ctx := context.Background()
	if _, err := p.DB.Exec(`
		UPDATE gocms_site SET domain = 'example.test' WHERE id = 1;
		UPDATE gocms_content SET body = '<p>受保护正文</p><pre>可复制代码</pre>';
		INSERT INTO gocms_language (code, name, path_prefix, site_mode, domain, output_dir) VALUES
		('fr', 'Français', 'bonjour', 'subdir', '', ''), ('de', 'Deutsch', '', 'standalone', 'de.example.test', 'german')
	`); err != nil {
		t.Fatal(err)
	}
	writeTemplate(t, p.Templates, "custom/detail.html", `<!doctype html><html><head><title>{{.title}}</title></head><body><main>{{.body}}</main><footer>页脚</footer></body></html>`)
	writeTemplate(t, p.Templates, "custom/other.html", `<main>{{.content}}</main>`)
	detail := "entries/selected/index.html"
	asset := filepath.Join(p.Web, contentProtectionAsset)
	assertProtected := func(root, page string, want bool) string {
		t.Helper()
		body := readGenerated(t, root, page)
		for _, marker := range []string{protectedBodyStart, protectedBodyEnd, "/" + contentProtectionAsset} {
			if strings.Contains(body, marker) != want {
				t.Errorf("%s: expected presence of %s to be %t, got %s", page, marker, want, body)
			}
		}
		return body
	}
	setProtection := func(value string) {
		t.Helper()
		if err := db.SaveSiteSettingsForSite(ctx, p.DB, 1, map[string]string{db.ContentCopyProtectionSetting: value}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Generate(ctx); err != nil {
		t.Fatal(err)
	}
	assertProtected(p.Web, detail, false)
	if _, err := os.Stat(asset); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected asset with the default settings: %v", err)
	}

	setProtection("true")
	if _, err := p.GenerateContent(ctx, 301); err != nil {
		t.Fatal(err)
	}
	assertProtected(p.Web, detail, true)
	assertProtected(p.Web, "other/unrelated.html", false)
	if script := readGenerated(t, p.Web, contentProtectionAsset); script != contentProtectionJS {
		t.Fatal("partial publication did not write the standalone script")
	}

	if _, err := p.Generate(ctx); err != nil {
		t.Fatal(err)
	}
	previous := assertProtected(p.Web, detail, true)
	assertProtected(p.Web, "other/unrelated.html", true)
	assertProtected(p.Web, "bonjour/"+detail, true)
	standalone := p.LanguageTargetWeb(LanguageInfo{Code: "de", SiteMode: "standalone", OutputDir: "german"})
	assertProtected(standalone, detail, true)
	if script := readGenerated(t, standalone, contentProtectionAsset); script != contentProtectionJS {
		t.Fatal("standalone language did not receive the script")
	}
	for _, page := range []string{"index.html", "feed/p-930-2.html", "search.html", "sitemap.html", "sitemap.xml", "llms.txt"} {
		assertProtected(p.Web, page, false)
	}

	writeTemplate(t, p.Templates, "custom/list.html", `{{include "missing.html" .}}`)
	if _, err := p.Generate(ctx); err == nil {
		t.Fatal("expected the broken list template to fail publication")
	}
	if after := readGenerated(t, p.Web, detail); after != previous {
		t.Fatal("failed publication replaced the live detail page")
	}
	writeTemplate(t, p.Templates, "custom/list.html", `{{with listPagination .}}{{.Page}}/{{.Pages}}{{end}}`)

	setProtection("false")
	if _, err := p.Generate(ctx); err != nil {
		t.Fatal(err)
	}
	assertProtected(p.Web, detail, false)
	if _, err := os.Stat(asset); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disabling protection left the asset in the published directory: %v", err)
	}
}

func TestContentProtectionMarksOnlyTheRenderedBody(t *testing.T) {
	for _, tc := range []struct {
		name     string
		markup   string
		wantBody bool
	}{
		{"same title", `<h1>{{.title}}</h1><main>{{.body}}</main>`, true},
		{"body absent", `<h1>{{.title}}</h1>`, false},
		{"attribute", `<main data-text="{{.body}}"></main>`, false},
		{"script", `<script>const text = "{{.body}}"</script>`, false},
		{"inert template", `<template>{{.body}}</template>`, false},
		{"filtered output", `<main>{{printf "%.4s" .body}}</main>`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmpl := template.Must(template.New("detail").Parse(tc.markup))
			row := Row{"title": "正文内容", "body": "正文内容", "content": "正文内容"}
			var out strings.Builder
			if err := tmpl.Execute(&out, row); err != nil {
				t.Fatal(err)
			}
			page := out.String()
			got := markProtectedBody(tmpl, row, page)
			if !tc.wantBody {
				if got != page {
					t.Fatalf("modified an ambiguous page: %s", got)
				}
				return
			}
			want := "<h1>正文内容</h1><main>" + protectedBodyStart + "正文内容" + protectedBodyEnd + "</main>"
			if got != want {
				t.Fatalf("got %s, want %s", got, want)
			}
		})
	}
}

func TestDevToolsDetectionPublishesAcrossTheSite(t *testing.T) {
	p := incrementalFixture(t)
	ctx := context.Background()
	if _, err := p.DB.Exec(`
		UPDATE gocms_site SET domain = 'example.test' WHERE id = 1;
		INSERT INTO gocms_language (code, name, path_prefix, site_mode, domain, output_dir) VALUES
		('fr', 'Français', 'bonjour', 'subdir', '', ''), ('de', 'Deutsch', '', 'standalone', 'de.example.test', 'german')
	`); err != nil {
		t.Fatal(err)
	}
	writeTemplate(t, p.Templates, "404.html", `<main>Not found</main>`)
	if err := db.SaveSiteSettingsForSite(ctx, p.DB, 1, map[string]string{db.DevToolsDetectionSetting: "true"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Generate(ctx); err != nil {
		t.Fatal(err)
	}
	if script := readGenerated(t, p.Web, devToolsDetectorAsset); script != devToolsDetectorJS {
		t.Fatal("published detector bundle differs from the embedded file")
	}
	assertDetection := func(root, name, language string) {
		t.Helper()
		page := readGenerated(t, root, name)
		detectorIndex := strings.Index(page, "/"+devToolsDetectorAsset)
		protectionIndex := strings.Index(page, "/"+contentProtectionAsset)
		hasLanguage := strings.Contains(page, `data-gocms-devtools-lang="`+language+`"`) || strings.Contains(page, `data-gocms-devtools-lang=`+language+`>`)
		if detectorIndex < 0 || protectionIndex <= detectorIndex || !hasLanguage {
			t.Fatalf("%s: missing or incorrectly ordered detector scripts: %s", name, page)
		}
		if strings.Contains(page, protectedBodyStart) {
			t.Fatal("enabling developer tools detection also enabled copy protection")
		}
		if !strings.Contains(page, "data-gocms-devtools-only") {
			t.Fatalf("%s: missing detector-only flag: %s", name, page)
		}
	}
	for _, name := range []string{"index.html", "portal/index.html", "feed/p-930-2.html", "entries/selected/index.html", "search.html", "msg.html", "404.html", "sitemap.html"} {
		assertDetection(p.Web, name, "zh-CN")
	}
	assertDetection(p.Web, "bonjour/index.html", "fr")
	standalone := p.LanguageTargetWeb(LanguageInfo{Code: "de", SiteMode: "standalone", OutputDir: "german"})
	assertDetection(standalone, "index.html", "de")
	assertDetection(standalone, "sitemap.html", "de")
	if _, err := p.GenerateSitemap(ctx, SitemapHTML); err != nil {
		t.Fatal(err)
	}
	assertDetection(p.Web, "sitemap.html", "zh-CN")
	for _, name := range []string{"Sitemap.xml", "llms.txt", "robots.txt"} {
		if page := readGenerated(t, p.Web, name); strings.Contains(page, devToolsDetectorAsset) {
			t.Errorf("unexpected detector reference in %s", name)
		}
	}
	if _, err := p.DB.Exec(`UPDATE gocms_content SET body = '<p>Protected text</p>' WHERE id = 301`); err != nil {
		t.Fatal(err)
	}
	writeTemplate(t, p.Templates, "custom/detail.html", `<main>{{.body}}</main>`)
	if err := db.SaveSiteSettingsForSite(ctx, p.DB, 1, map[string]string{db.ContentCopyProtectionSetting: "true"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.GenerateContent(ctx, 301); err != nil {
		t.Fatal(err)
	}
	detail := readGenerated(t, p.Web, "entries/selected/index.html")
	if !strings.Contains(detail, devToolsDetectorAsset) || !strings.Contains(detail, protectedBodyStart) || strings.Contains(detail, "data-gocms-devtools-only") {
		t.Fatalf("updated detail does not have both protection features: %s", detail)
	}
	assertDetection(p.Web, "index.html", "zh-CN")
	if err := db.SaveSiteSettingsForSite(ctx, p.DB, 1, map[string]string{db.DevToolsDetectionSetting: "false"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Generate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.Web, devToolsDetectorAsset)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disable and republish should remove the browser bundle: %v", err)
	}
	if page := readGenerated(t, p.Web, "index.html"); strings.Contains(page, devToolsDetectorAsset) {
		t.Fatal("disabling detection left a script reference on the homepage")
	}
}
