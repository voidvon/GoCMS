package generator

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gocms/internal/db"
)

type generatorBenchFixture struct {
	publisher       Publisher
	sampleContentID int64
}

func newGeneratorBenchFixture(b *testing.B, contentCount int) *generatorBenchFixture {
	b.Helper()
	ctx := context.Background()

	root := b.TempDir()
	dbPath := filepath.Join(root, "generator-bench.db")
	database, err := db.Open(dbPath)
	if err != nil {
		b.Fatalf("open bench db: %v", err)
	}
	if err := db.CreateSchema(ctx, database); err != nil {
		_ = database.Close()
		b.Fatalf("create schema: %v", err)
	}

	if _, err := database.ExecContext(ctx, `
		UPDATE gocms_site SET domain = 'bench.example.test' WHERE id = 1;
		INSERT INTO "gocms_site_setting" ("site_id", "key", "value") VALUES
			(1, 'site_name', 'Benchmark Portal'),
			(1, 'site_copyright', 'Copyright 2026'),
			(1, 'html_minify', '1');
		INSERT INTO "gocms_language" ("site_id", "code", "name", "is_default", "is_fallback", "is_enabled", "sort_order", "path_prefix", "site_mode")
		VALUES (1, 'en', 'English', 0, 0, 1, 10, 'en', 'subdir');
		INSERT INTO "gocms_template_label" ("site_id", "key", "name", "context", "content") VALUES
			(1, 'site-header', 'Header Label', 'global', '<header><h1>{{.site_name}}</h1></header>'),
			(1, 'entry-badge', 'Card Badge', 'list', '<span class="badge">#{{.ID}}</span>');
	`); err != nil {
		_ = database.Close()
		b.Fatalf("seed site settings & languages: %v", err)
	}

	// Generic configured categories: 4 paginated list categories + 1 cover with child list.
	if _, err := database.ExecContext(ctx, `
		INSERT INTO "gocms_category"
			("id", "site_id", "name", "parent_id", "order_id", "list_page_size", "page_type", "route_id",
			 "list_path", "list_file_pattern", "list_template", "cover_template", "detail_path",
			 "detail_file_pattern", "detail_template")
		VALUES
			(1, 1, '栏目甲', 0, 1, 20, 'list', 1, 'channel-a', '{id}.html', 'lists/channel.html', '', 'records-a', '{id}.html', 'details/record.html'),
			(2, 1, '栏目乙', 0, 2, 20, 'list', 2, 'channel-b', '{id}.html', 'lists/channel.html', '', 'records-b', 'item-{id}.html', 'details/record.html'),
			(3, 1, '栏目丙', 0, 3, 20, 'list', 3, 'channel-c', '{id}.html', 'lists/channel.html', '', 'records-c', '{id}.html', 'details/record.html'),
			(4, 1, '栏目丁', 0, 4, 20, 'list', 4, 'channel-d', '{id}.html', 'lists/channel.html', '', 'records-d', '{id}.html', 'details/record.html'),
			(5, 1, '概览封面', 0, 5, 20, 'cover', 5, 'overview', 'index.html', 'lists/channel.html', 'covers/overview.html', 'overview-items', '{id}.html', 'details/record.html'),
			(6, 1, '概览子栏目', 5, 1, 20, 'list', 6, 'overview-sub', '{id}.html', 'lists/channel.html', '', 'overview-items', '{id}.html', 'details/record.html');
		INSERT INTO "gocms_category_translation" ("category_id", "lang", "name") VALUES
			(1, 'en', 'Channel A'),
			(2, 'en', 'Channel B'),
			(3, 'en', 'Channel C'),
			(4, 'en', 'Channel D'),
			(5, 'en', 'Overview'),
			(6, 'en', 'Overview Subchannel');
	`); err != nil {
		_ = database.Close()
		b.Fatalf("seed categories: %v", err)
	}

	listCats := []int{1, 2, 3, 4, 6}
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		_ = database.Close()
		b.Fatalf("begin content tx: %v", err)
	}
	cStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO "gocms_content"
			("site_id", "category_id", "route_key", "title", "code", "summary", "body", "extra_data", "sort_order", "visible")
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, 1)`)
	if err != nil {
		_ = tx.Rollback()
		_ = database.Close()
		b.Fatalf("prepare content insert: %v", err)
	}
	tStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO "gocms_content_translation" ("content_id", "lang", "title", "summary", "body")
		VALUES (?, 'en', ?, ?, ?)`)
	if err != nil {
		_ = cStmt.Close()
		_ = tx.Rollback()
		_ = database.Close()
		b.Fatalf("prepare translation insert: %v", err)
	}

	var sampleID int64
	extraJSON := `{"pictures":[{"url":"/assets/sample-1.webp","title":"View 1"},{"url":"/assets/sample-2.webp","title":"View 2"}]}`
	for i := 1; i <= contentCount; i++ {
		catID := listCats[(i-1)%len(listCats)]
		routeKey := fmt.Sprintf("rec-%05d.html", i)
		if catID == 2 {
			routeKey = fmt.Sprintf("item-rec-%05d.html", i)
		}
		res, err := cStmt.ExecContext(ctx,
			catID,
			routeKey,
			fmt.Sprintf("结构化条目 %05d", i),
			fmt.Sprintf("REC-%05d", i),
			fmt.Sprintf("第 %05d 条公开内容摘要，用于评估模板渲染与压缩吞吐。", i),
			fmt.Sprintf("<article><h2>章节 %05d</h2><p>用于静态生成基准测试的标准 HTML 正文段落，验证分页构建、相关推荐与 HTML Minify 性能。</p></article>", i),
			extraJSON,
			i,
		)
		if err != nil {
			_ = cStmt.Close()
			_ = tStmt.Close()
			_ = tx.Rollback()
			_ = database.Close()
			b.Fatalf("insert content %d: %v", i, err)
		}
		cid, _ := res.LastInsertId()
		if sampleID == 0 {
			sampleID = cid
		}
		// Translate 80% of entries; leave 20% untranslated to exercise fallback logic.
		if i%5 != 0 {
			if _, err := tStmt.ExecContext(ctx,
				cid,
				fmt.Sprintf("Structured Record %05d", i),
				fmt.Sprintf("Summary for structured record %05d.", i),
				fmt.Sprintf("<article><h2>Section %05d</h2><p>English body content for static site generator benchmark.</p></article>", i),
			); err != nil {
				_ = cStmt.Close()
				_ = tStmt.Close()
				_ = tx.Rollback()
				_ = database.Close()
				b.Fatalf("insert translation %d: %v", i, err)
			}
		}
	}
	_ = cStmt.Close()
	_ = tStmt.Close()
	if err := tx.Commit(); err != nil {
		_ = database.Close()
		b.Fatalf("commit contents: %v", err)
	}

	reader, err := db.OpenReader(ctx, database, 0)
	if err != nil {
		_ = database.Close()
		b.Fatalf("open reader pool: %v", err)
	}
	b.Cleanup(func() {
		if reader != nil {
			_ = reader.Close()
		}
		_ = database.Close()
	})

	templatesDir := filepath.Join(root, "templates")
	writeBenchTemplate := func(rel, body string) {
		full := filepath.Join(templatesDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			b.Fatalf("mkdir template %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			b.Fatalf("write template %s: %v", rel, err)
		}
	}

	writeBenchTemplate("index.html", `<!doctype html><html lang="{{.lang}}"><head><meta charset="utf-8"><title>{{setting "site_name"}}</title></head><body>{{label "site-header" .}}<nav>{{range navigation .}}<a href="{{.URL}}">{{.Name}}</a>{{end}}</nav><footer>{{setting "site_copyright"}}</footer></body></html>`)
	writeBenchTemplate("msg.html", `<!doctype html><html><body><h1>Feedback</h1></body></html>`)
	writeBenchTemplate("search.html", `<!doctype html><html><body><h1>Search</h1></body></html>`)
	writeBenchTemplate("404.html", `<!doctype html><html><head><meta name="robots" content="{{.seo_robots}}"><title>{{.seo_title}}</title></head><body>Not Found</body></html>`)
	writeBenchTemplate("lists/channel.html", `<!doctype html><html lang="{{.lang}}"><head><title>{{.category_name}} - P{{.list_page}}</title></head><body>{{label "site-header" .}}<h2>{{.category_name}} ({{.content_count}})</h2><ul>{{range listItems .}}<li>{{label "entry-badge" .}}<a href="{{.URL}}">{{.Title}}</a><p>{{index .Fields "summary"}}</p></li>{{end}}</ul>{{with listPagination .}}<div class="pager">{{.Page}}/{{.Pages}}</div>{{end}}</body></html>`)
	writeBenchTemplate("details/record.html", `<!doctype html><html lang="{{.lang}}"><head><title>{{.title}} - {{.category_name}}</title></head><body>{{label "site-header" .}}<main><h1>{{.title}}</h1><div class="body">{{.body}}</div><div class="gallery">{{range morepic .pictures}}<img src="{{.URL}}" alt="{{.Title}}">{{end}}</div><aside>{{range relatedItems . 3}}<a href="{{.URL}}">{{.Title}}</a>{{end}}</aside><nav><a href="{{.previous_url}}">Prev</a><a href="{{.next_url}}">Next</a></nav></main></body></html>`)
	writeBenchTemplate("covers/overview.html", `<!doctype html><html lang="{{.lang}}"><head><title>{{.category_name}}</title></head><body><h1>{{.category_name}}</h1><ul>{{range listChildren .}}<li><a href="{{.URL}}">{{.Name}}</a></li>{{end}}</ul></body></html>`)

	pubDB := database
	if reader != nil {
		pubDB = reader
	}
	pub := Publisher{
		DB:        pubDB,
		Web:       filepath.Join(root, "web"),
		Templates: templatesDir,
		Data:      filepath.Join(root, "data"),
		SiteID:    1,
	}

	return &generatorBenchFixture{
		publisher:       pub,
		sampleContentID: sampleID,
	}
}

// BenchmarkGenerateFullSite measures full static site generation throughput
// (template rendering, multilingual fallback, pagination, HTML minification,
// sitemap output, and atomic staging swap).
func BenchmarkGenerateFullSite(b *testing.B) {
	for _, count := range []int{500, 2000} {
		b.Run(fmt.Sprintf("Contents%d_Bilingual", count), func(b *testing.B) {
			fixture := newGeneratorBenchFixture(b, count)
			ctx := context.Background()

			var totalFiles int64
			b.ReportAllocs()
			b.ResetTimer()
			start := time.Now()
			for i := 0; i < b.N; i++ {
				report, err := fixture.publisher.Generate(ctx)
				if err != nil {
					b.Fatalf("full generate failed: %v", err)
				}
				totalFiles += int64(report.Files)
			}
			elapsed := time.Since(start)
			b.StopTimer()

			if b.N > 0 {
				b.ReportMetric(float64(totalFiles)/float64(b.N), "files/op")
				b.ReportMetric(float64(elapsed.Milliseconds())/float64(b.N), "ms/op")
			}
			if elapsed > 0 {
				b.ReportMetric(float64(totalFiles)/elapsed.Seconds(), "files/s")
			}
		})
	}
}

// BenchmarkGenerateIncremental measures targeted single-content incremental
// publishing (hard-link staging + ancestor pagination rebuild), sitemap-only,
// and llms.txt-only regeneration on an already published 2,000-entry bilingual site.
func BenchmarkGenerateIncremental(b *testing.B) {
	fixture := newGeneratorBenchFixture(b, 2000)
	ctx := context.Background()
	if _, err := fixture.publisher.Generate(ctx); err != nil {
		b.Fatalf("initial full publish failed: %v", err)
	}

	b.Run("SingleContent", func(b *testing.B) {
		var totalFiles int64
		b.ReportAllocs()
		b.ResetTimer()
		start := time.Now()
		for i := 0; i < b.N; i++ {
			report, err := fixture.publisher.GenerateContent(ctx, fixture.sampleContentID)
			if err != nil {
				b.Fatalf("incremental generate failed: %v", err)
			}
			totalFiles += int64(report.Files)
		}
		elapsed := time.Since(start)
		b.StopTimer()
		if b.N > 0 {
			b.ReportMetric(float64(totalFiles)/float64(b.N), "files/op")
			b.ReportMetric(float64(elapsed.Milliseconds())/float64(b.N), "ms/op")
		}
	})

	b.Run("SitemapXML", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := fixture.publisher.GenerateSitemap(ctx, "xml"); err != nil {
				b.Fatalf("generate sitemap failed: %v", err)
			}
		}
	})

	b.Run("LLMSTxt", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := fixture.publisher.GenerateLLMS(ctx); err != nil {
				b.Fatalf("generate llms.txt failed: %v", err)
			}
		}
	})
}
