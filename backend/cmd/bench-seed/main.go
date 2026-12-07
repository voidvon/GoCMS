package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gocms/internal/auth"
	"gocms/internal/db"
	"gocms/internal/embedded"
	"gocms/internal/generator"
	"gocms/internal/member"
	"gocms/internal/site"
	"gocms/internal/theme"
)

type scalePreset struct {
	contents   int
	accessLogs int
	redirects  int
	sites      int
	members    int
}

var scalePresets = map[string]scalePreset{
	"small": {
		contents:   2000,
		accessLogs: 10000,
		redirects:  20,
		sites:      2,
		members:    512,
	},
	"medium": {
		contents:   20000,
		accessLogs: 100000,
		redirects:  100,
		sites:      3,
		members:    512,
	},
	"large": {
		contents:   50000,
		accessLogs: 200000,
		redirects:  200,
		sites:      5,
		members:    512,
	},
}

type memberEntry struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Password string `json:"password"`
	Cookie   string `json:"cookie"`
}

type manifest struct {
	Scale               string        `json:"scale"`
	SandboxDir          string        `json:"sandbox_dir"`
	DatabasePath        string        `json:"database_path"`
	WebRoot             string        `json:"web_root"`
	DataDir             string        `json:"data_dir"`
	TemplatesDir        string        `json:"templates_dir"`
	AssetsDir           string        `json:"assets_dir"`
	PaymentKey          string        `json:"payment_key"`
	AdminCookie         string        `json:"admin_cookie"`
	AdminPassword       string        `json:"admin_password"`
	OfferID             int64         `json:"offer_id"`
	ContentCount        int           `json:"content_count"`
	AccessLogCount      int           `json:"access_log_count"`
	RedirectCount       int           `json:"redirect_count"`
	SiteCount           int           `json:"site_count"`
	GeneratedFiles      int           `json:"generated_files"`
	GenerateDurationMs  int64         `json:"generate_duration_ms"`
	SampleExactRedirect string        `json:"sample_exact_redirect"`
	SampleRegexProbe    string        `json:"sample_regex_probe"`
	SearchTerms         []string      `json:"search_terms"`
	Members             []memberEntry `json:"members"`
}

func main() {
	sandboxDir := flag.String("dir", "", "target sandbox directory (required)")
	scaleName := flag.String("scale", "small", "dataset scale preset: small | medium | large")
	contentFlag := flag.Int("contents", 0, "number of published content rows to seed (0 uses scale preset)")
	accessLogFlag := flag.Int("access-logs", -1, "number of retained access log rows to seed (-1 uses scale preset)")
	redirectFlag := flag.Int("redirects", -1, "number of redirect rules (50% exact, 50% regex) to seed (-1 uses scale preset)")
	siteFlag := flag.Int("sites", -1, "number of active tenant sites to seed (-1 uses scale preset)")
	memberFlag := flag.Int("members", 0, "number of active member accounts to seed (0 uses scale preset)")
	productCount := flag.Int("products", 12, "number of sellable catalog products to seed")
	skipGenerate := flag.Bool("skip-generate", false, "skip static site HTML generation")
	flag.Parse()

	if strings.TrimSpace(*sandboxDir) == "" {
		log.Fatal("-dir is required")
	}

	normalizedScale := strings.ToLower(strings.TrimSpace(*scaleName))
	preset, ok := scalePresets[normalizedScale]
	if !ok {
		log.Fatalf("unknown -scale %q (supported: small, medium, large)", *scaleName)
	}

	contentCount := preset.contents
	if *contentFlag > 0 {
		contentCount = *contentFlag
	}
	accessLogCount := preset.accessLogs
	if *accessLogFlag >= 0 {
		accessLogCount = *accessLogFlag
	}
	redirectCount := preset.redirects
	if *redirectFlag >= 0 {
		redirectCount = *redirectFlag
	}
	siteCount := preset.sites
	if *siteFlag >= 1 {
		siteCount = *siteFlag
	}
	memberCount := preset.members
	if *memberFlag > 0 {
		memberCount = *memberFlag
	}

	absDir, err := filepath.Abs(*sandboxDir)
	if err != nil {
		log.Fatalf("resolve sandbox dir: %v", err)
	}
	dbPath := filepath.Join(absDir, "db", "bench.db")
	webRoot := filepath.Join(absDir, "web")
	dataDir := filepath.Join(absDir, "data")
	templatesDir := filepath.Join(absDir, "templates")
	assetsDir := filepath.Join(absDir, "assets")

	for _, dir := range []string{filepath.Dir(dbPath), webRoot, dataDir, assetsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	if err := embedded.EnsureTemplates(templatesDir); err != nil {
		log.Fatalf("prepare templates: %v", err)
	}

	paymentKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("b", 32)))
	if err := os.Setenv("GOCMS_PAYMENT_KEY", paymentKey); err != nil {
		log.Fatalf("set payment key env: %v", err)
	}

	database, err := db.Open(dbPath)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer database.Close()

	ctx := context.Background()
	if err := db.CreateSchema(ctx, database); err != nil {
		log.Fatalf("create schema: %v", err)
	}

	themeDir := filepath.Join(assetsDir, "1", "themes")
	themeDef, err := theme.Resolve(themeDir, dataDir, "", templatesDir)
	if err != nil {
		log.Fatalf("resolve default theme: %v", err)
	}

	server, err := site.New(database, webRoot)
	if err != nil {
		log.Fatalf("init site server: %v", err)
	}
	server.ConfigurePublishing(themeDef.TemplatesRoot, dataDir, "", assetsDir, themeDef.AssetsRoot)
	server.ConfigureThemeCatalog(themeDir, dataDir, themeDef)
	handler := server.Handler()

	adminPass := "BenchAdmin#2026"
	adminHash, err := auth.HashPassword(adminPass)
	if err != nil {
		log.Fatalf("hash admin password: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
		INSERT INTO gocms_admin_user (username, password_hash, is_super, disabled)
		VALUES ('gocms', ?, 1, 0)
		ON CONFLICT(username) DO UPDATE SET password_hash = excluded.password_hash, is_super = 1, disabled = 0`, adminHash); err != nil {
		log.Fatalf("seed admin user: %v", err)
	}

	loginReq := httptest.NewRequest(http.MethodPost, "/api/admin/login",
		strings.NewReader(fmt.Sprintf(`{"username":"gocms","password":%q}`, adminPass)))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	handler.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		log.Fatalf("admin login failed (%d): %s", loginRec.Code, loginRec.Body.String())
	}
	var adminCookie *http.Cookie
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == "gocms_admin" {
			adminCookie = c
			break
		}
	}
	if adminCookie == nil {
		log.Fatal("missing gocms_admin cookie after login")
	}

	callAdmin := func(method, target, payload string, want int) []byte {
		req := httptest.NewRequest(method, target, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != want {
			log.Fatalf("%s %s = %d (want %d): %s", method, target, rec.Code, want, rec.Body.String())
		}
		return rec.Body.Bytes()
	}

	seedSites(ctx, database, siteCount)

	callAdmin(http.MethodPost, "/api/admin/languages",
		`{"code":"en","name":"English","is_enabled":1,"path_prefix":"en","site_mode":"subdir"}`, http.StatusCreated)

	callAdmin(http.MethodPost, "/api/admin/payments/accounts",
		`{"name":"Card Gateway","provider":"pingpong","environment":"sandbox","client_id":"bench-client","merchant_id":"bench-shop","secret":"bench-secret","currency":"USD","public_url":"https://example.test","return_path":"/","enabled":true}`,
		http.StatusCreated)

	categoryIDs := make([]int64, 0, 5)
	for i := 1; i <= 5; i++ {
		name := fmt.Sprintf("Section %02d", i)
		callAdmin(http.MethodPost, "/api/admin/categories", fmt.Sprintf(`{"name":%q,"slug":"section-%02d"}`, name, i), http.StatusOK)
		var cid int64
		if err := database.QueryRowContext(ctx, `SELECT id FROM gocms_category WHERE name = ?`, name).Scan(&cid); err != nil {
			log.Fatalf("query category %s: %v", name, err)
		}
		categoryIDs = append(categoryIDs, cid)
	}

	callAdmin(http.MethodPost, "/api/admin/categories",
		`{"name":"Storefront Catalog","slug":"catalog","commerce_enabled":true}`, http.StatusOK)
	var commerceCatID int64
	if err := database.QueryRowContext(ctx, `SELECT id FROM gocms_category WHERE name = 'Storefront Catalog'`).Scan(&commerceCatID); err != nil {
		log.Fatalf("query commerce category: %v", err)
	}

	for i := 1; i <= *productCount; i++ {
		payload := fmt.Sprintf(`{
			"title":"Catalog Item %02d",
			"category_id":%d,
			"cover_image":"https://example.test/item-%02d.png",
			"summary":"Standard catalog item %02d summary",
			"body":"<p>Specification for catalog item %02d.</p>",
			"visible":1,
			"commerce":{
				"enabled":true,
				"kind":"physical",
				"currency":"USD",
				"variants":[{"id":0,"sku":"SKU-%02d-STD","specifications":[],"amount":%d,"enabled":true}]
			}
		}`, i, commerceCatID, i, i, i, i, 1500+i*100)
		callAdmin(http.MethodPost, "/api/admin/content", payload, http.StatusOK)
	}

	var offerID int64
	if err := database.QueryRowContext(ctx, `SELECT id FROM gocms_commerce_offer WHERE site_id = 1 AND enabled = 1 ORDER BY id LIMIT 1`).Scan(&offerID); err != nil {
		log.Fatalf("query seeded offer: %v", err)
	}

	keywords := []string{"alpha", "beta", "gamma", "delta", "omega"}
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		log.Fatalf("begin content tx: %v", err)
	}
	contentStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO "gocms_content" ("site_id", "category_id", "route_key", "title", "code", "summary", "body", "visible", "sort_order")
		VALUES (1, ?, ?, ?, ?, ?, ?, 1, ?)`)
	if err != nil {
		log.Fatalf("prepare content stmt: %v", err)
	}
	transStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO "gocms_content_translation" ("content_id", "lang", "title", "summary", "body")
		VALUES (?, 'en', ?, ?, ?)`)
	if err != nil {
		log.Fatalf("prepare translation stmt: %v", err)
	}
	for i := 1; i <= contentCount; i++ {
		catID := categoryIDs[(i-1)%len(categoryIDs)]
		kw := keywords[i%len(keywords)]
		res, err := contentStmt.ExecContext(ctx,
			catID,
			fmt.Sprintf("entry-%05d", i),
			fmt.Sprintf("条目文档 %05d %s 规范", i, kw),
			fmt.Sprintf("DOC-%05d", i),
			fmt.Sprintf("摘要说明 %05d，检索关键字 %s。", i, kw),
			fmt.Sprintf("<p>正文内容 %05d：用于端到端压测的标准测试文档（%s），支持多语言回退与索引延迟物化。</p>", i, kw),
			i,
		)
		if err != nil {
			log.Fatalf("insert content %d: %v", i, err)
		}
		cid, _ := res.LastInsertId()
		if _, err := transStmt.ExecContext(ctx,
			cid,
			fmt.Sprintf("Document Entry %05d %s specification", i, kw),
			fmt.Sprintf("English summary %05d (%s).", i, kw),
			fmt.Sprintf("<p>English body %05d (%s).</p>", i, kw),
		); err != nil {
			log.Fatalf("insert translation %d: %v", i, err)
		}
	}
	_ = contentStmt.Close()
	_ = transStmt.Close()
	if err := tx.Commit(); err != nil {
		log.Fatalf("commit contents: %v", err)
	}

	sampleExact, sampleRegex := seedRedirects(ctx, database, redirectCount)
	seedAccessLogs(ctx, database, accessLogCount)

	memberPass := "BenchMember#2026"
	memberHash, err := auth.HashPassword(memberPass)
	if err != nil {
		log.Fatalf("hash member password: %v", err)
	}

	mtx, err := database.BeginTx(ctx, nil)
	if err != nil {
		log.Fatalf("begin member tx: %v", err)
	}
	uStmt, err := mtx.PrepareContext(ctx, `
		INSERT INTO gocms_user (site_id, site_ids, username, email, password_hash, display_name, status, max_sessions)
		VALUES (1, '[1]', ?, ?, ?, ?, 'active', 100)`)
	if err != nil {
		log.Fatalf("prepare member stmt: %v", err)
	}
	sStmt, err := mtx.PrepareContext(ctx, `
		INSERT INTO gocms_user_session (token_hash, user_id, expires_at, ip, user_agent)
		VALUES (?, ?, ?, '127.0.0.1', 'gocms-e2e-bench')`)
	if err != nil {
		log.Fatalf("prepare session stmt: %v", err)
	}
	expiresAt := time.Now().Add(24 * time.Hour).Unix()
	members := make([]memberEntry, 0, memberCount)
	for i := 0; i < memberCount; i++ {
		username := fmt.Sprintf("member_%04d", i)
		email := fmt.Sprintf("member_%04d@example.test", i)
		res, err := uStmt.ExecContext(ctx, username, email, memberHash, fmt.Sprintf("Member %04d", i))
		if err != nil {
			log.Fatalf("insert member %d: %v", i, err)
		}
		uid, _ := res.LastInsertId()
		token := fmt.Sprintf("e2e-bench-token-%04d-secret-value", i)
		if _, err := sStmt.ExecContext(ctx, member.TokenHash(token), uid, expiresAt); err != nil {
			log.Fatalf("insert session %d: %v", i, err)
		}
		members = append(members, memberEntry{
			ID:       uid,
			Username: username,
			Password: memberPass,
			Cookie:   "gocms_user=" + token,
		})
	}
	_ = uStmt.Close()
	_ = sStmt.Close()
	if err := mtx.Commit(); err != nil {
		log.Fatalf("commit members: %v", err)
	}

	var generatedFiles int
	var generateDurationMs int64
	if !*skipGenerate {
		genStart := time.Now()
		pub := generator.Publisher{
			DB:        database,
			Web:       webRoot,
			Templates: templatesDir,
			Data:      dataDir,
			Assets:    assetsDir,
			SiteID:    1,
		}
		rep, err := pub.Generate(ctx)
		if err != nil {
			log.Fatalf("generate static site: %v", err)
		}
		generatedFiles = rep.Files
		generateDurationMs = time.Since(genStart).Milliseconds()
	}

	out := manifest{
		Scale:               normalizedScale,
		SandboxDir:          absDir,
		DatabasePath:        dbPath,
		WebRoot:             webRoot,
		DataDir:             dataDir,
		TemplatesDir:        templatesDir,
		AssetsDir:           assetsDir,
		PaymentKey:          paymentKey,
		AdminCookie:         "gocms_admin=" + adminCookie.Value,
		AdminPassword:       adminPass,
		OfferID:             offerID,
		ContentCount:        contentCount,
		AccessLogCount:      accessLogCount,
		RedirectCount:       redirectCount,
		SiteCount:           siteCount,
		GeneratedFiles:      generatedFiles,
		GenerateDurationMs:  generateDurationMs,
		SampleExactRedirect: sampleExact,
		SampleRegexProbe:    sampleRegex,
		SearchTerms:         keywords,
		Members:             members,
	}
	manifestBytes, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		log.Fatalf("marshal manifest: %v", err)
	}
	manifestPath := filepath.Join(absDir, "bench-manifest.json")
	if err := os.WriteFile(manifestPath, manifestBytes, 0o600); err != nil {
		log.Fatalf("write manifest: %v", err)
	}
	fmt.Println(manifestPath)
}

func seedSites(ctx context.Context, database *sql.DB, siteCount int) {
	if _, err := database.ExecContext(ctx, `
		UPDATE gocms_site
		SET domain = 'site-01.example.test', aliases = '["www.site-01.example.test"]', redirect_aliases = 1
		WHERE id = 1`); err != nil {
		log.Fatalf("update primary site domain: %v", err)
	}
	for i := 2; i <= siteCount; i++ {
		code := fmt.Sprintf("tenant-%02d", i)
		name := fmt.Sprintf("Tenant Site %02d", i)
		domain := fmt.Sprintf("site-%02d.example.test", i)
		aliases := fmt.Sprintf(`["www.site-%02d.example.test"]`, i)
		outDir := fmt.Sprintf("tenant_%02d", i)
		if _, err := database.ExecContext(ctx, `
			INSERT INTO gocms_site (name, code, domain, aliases, redirect_aliases, output_dir, is_default, status)
			VALUES (?, ?, ?, ?, 1, ?, 0, 'active')`,
			name, code, domain, aliases, outDir); err != nil {
			log.Fatalf("insert site %d: %v", i, err)
		}
	}
}

func seedRedirects(ctx context.Context, database *sql.DB, redirectCount int) (sampleExact, sampleRegex string) {
	if redirectCount <= 0 {
		return "", ""
	}
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		log.Fatalf("begin redirect tx: %v", err)
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO gocms_redirect (site_id, match_type, source_path, target_url, status_code, enabled, preserve_query, note)
		VALUES (1, ?, ?, ?, 301, 1, 1, 'bench-seed')`)
	if err != nil {
		log.Fatalf("prepare redirect stmt: %v", err)
	}
	defer stmt.Close()

	exactCount := (redirectCount + 1) / 2
	regexCount := redirectCount - exactCount

	for i := 1; i <= exactCount; i++ {
		src := fmt.Sprintf("/legacy/entry-%04d", i)
		if sampleExact == "" {
			sampleExact = src
		}
		if _, err := stmt.ExecContext(ctx, "exact", src, "/"); err != nil {
			log.Fatalf("insert exact redirect %d: %v", i, err)
		}
	}
	for i := 1; i <= regexCount; i++ {
		pattern := fmt.Sprintf(`^/old-archive-%04d/([a-z0-9-]+)$`, i)
		// Pick the last regex rule as probe so regex matching traverses all preceding rules.
		sampleRegex = fmt.Sprintf("/old-archive-%04d/item-probe", i)
		if _, err := stmt.ExecContext(ctx, "regex", pattern, "/"); err != nil {
			log.Fatalf("insert regex redirect %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		log.Fatalf("commit redirects: %v", err)
	}
	return sampleExact, sampleRegex
}

func seedAccessLogs(ctx context.Context, businessDB *sql.DB, count int) {
	if count <= 0 {
		return
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -3).Format("2006-01-02 15:04:05")
	logDB, err := db.OpenAccessLogs(ctx, businessDB, cutoff)
	if err != nil {
		log.Fatalf("open access log db: %v", err)
	}
	defer logDB.Close()

	// Mark crawler migration as complete since seeded rows already carry classified agent_kind.
	if _, err := logDB.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS gocms_schema_migration (name TEXT PRIMARY KEY);
		INSERT OR IGNORE INTO gocms_schema_migration (name) VALUES ('access-log-named-crawlers');
	`); err != nil {
		log.Fatalf("mark access log migration: %v", err)
	}

	tx, err := logDB.BeginTx(ctx, nil)
	if err != nil {
		log.Fatalf("begin access log seed tx: %v", err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO "`+db.AccessLogTable+`" (`+db.AccessLogColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		log.Fatalf("prepare access log insert: %v", err)
	}
	defer stmt.Close()

	now := time.Now()
	countries := []string{"CN", "US", "DE", "JP", "GB", ""}
	okPaths := []string{
		"/", "/en/", "/section-01/1.html", "/section-02/1.html", "/section-03/1.html",
		"/catalog/1.html", "/search", "/en/section-01/1.html",
	}

	// Spread rows across the past 23 hours so 24h / today / yesterday dashboard windows all hit rich distributions.
	stepSec := max(1, (23*3600)/max(1, count))
	for i := 0; i < count; i++ {
		offset := time.Duration((i*stepSec)%(23*3600)) * time.Second
		visited := now.Add(-offset)
		dayKey := visited.In(time.Local).Format("2006-01-02")
		visitedUTC := visited.UTC().Format("2006-01-02 15:04:05")

		status := 200
		reqPath := okPaths[i%len(okPaths)]
		switch {
		case i%33 == 0:
			status = 500
			reqPath = fmt.Sprintf("/api/fault-probe-%02d", i%15)
		case i%8 == 0:
			status = 404
			reqPath = fmt.Sprintf("/missing-doc-%03d.html", i%120)
		}

		ip := fmt.Sprintf("198.18.%d.%d", (i>>8)&0xff, (i&0xfe)|1)
		country := countries[i%len(countries)]

		ua := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/131.0"
		agentKind := "browser"
		agentLabel := "Chrome"
		deviceKind := "desktop"
		if i%5 == 0 {
			ua = "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
			agentKind = "crawler"
			agentLabel = "Googlebot"
			deviceKind = "other"
		} else if i%17 == 0 {
			ua = "Mozilla/5.0 (compatible; GPTBot/1.0; +https://openai.com/gptbot)"
			agentKind = "ai_crawler"
			agentLabel = "GPTBot"
			deviceKind = "other"
		} else if i%3 == 0 {
			deviceKind = "mobile"
		}

		referer := ""
		refererHost := ""
		refererKind := "direct"
		if i%4 == 1 {
			referer = "https://www.google.com/search?q=gocms"
			refererHost = "www.google.com"
			refererKind = "external"
		} else if i%4 == 2 {
			referer = "https://site-01.example.test/"
			refererHost = "site-01.example.test"
			refererKind = "internal"
		}

		if _, err := stmt.ExecContext(ctx,
			1, "site-01.example.test", dayKey, reqPath, "", "GET", status, "page", "text/html; charset=utf-8", ip,
			country, "", "",
			referer, refererHost, refererKind, ua, agentKind, agentLabel, deviceKind, visitedUTC,
		); err != nil {
			log.Fatalf("insert access log %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		log.Fatalf("commit access logs: %v", err)
	}
}
