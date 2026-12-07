package main

import (
	"context"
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

type memberEntry struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Password string `json:"password"`
	Cookie   string `json:"cookie"`
}

type manifest struct {
	SandboxDir   string        `json:"sandbox_dir"`
	DatabasePath string        `json:"database_path"`
	WebRoot      string        `json:"web_root"`
	DataDir      string        `json:"data_dir"`
	TemplatesDir string        `json:"templates_dir"`
	AssetsDir    string        `json:"assets_dir"`
	PaymentKey   string        `json:"payment_key"`
	AdminCookie  string        `json:"admin_cookie"`
	OfferID      int64         `json:"offer_id"`
	ContentCount int           `json:"content_count"`
	SearchTerms  []string      `json:"search_terms"`
	Members      []memberEntry `json:"members"`
}

func main() {
	sandboxDir := flag.String("dir", "", "target sandbox directory (required)")
	contentCount := flag.Int("contents", 2000, "number of published content rows to seed")
	memberCount := flag.Int("members", 256, "number of active member accounts to seed")
	productCount := flag.Int("products", 12, "number of sellable catalog products to seed")
	flag.Parse()

	if strings.TrimSpace(*sandboxDir) == "" {
		log.Fatal("-dir is required")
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
	for i := 1; i <= *contentCount; i++ {
		catID := categoryIDs[(i-1)%len(categoryIDs)]
		kw := keywords[i%len(keywords)]
		res, err := contentStmt.ExecContext(ctx,
			catID,
			fmt.Sprintf("entry-%05d", i),
			fmt.Sprintf("条目文档 %05d %s 规范", i, kw),
			fmt.Sprintf("DOC-%05d", i),
			fmt.Sprintf("摘要说明 %05d，检索关键字 %s。", i, kw),
			fmt.Sprintf("<p>正文内容 %05d：用于端到端压测的标准测试文档（%s）。</p>", i, kw),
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
	members := make([]memberEntry, 0, *memberCount)
	for i := 0; i < *memberCount; i++ {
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

	pub := generator.Publisher{
		DB:        database,
		Web:       webRoot,
		Templates: templatesDir,
		Data:      dataDir,
		Assets:    assetsDir,
		SiteID:    1,
	}
	if _, err := pub.Generate(ctx); err != nil {
		log.Fatalf("generate static site: %v", err)
	}

	out := manifest{
		SandboxDir:   absDir,
		DatabasePath: dbPath,
		WebRoot:      webRoot,
		DataDir:      dataDir,
		TemplatesDir: templatesDir,
		AssetsDir:    assetsDir,
		PaymentKey:   paymentKey,
		AdminCookie:  "gocms_admin=" + adminCookie.Value,
		OfferID:      offerID,
		ContentCount: *contentCount,
		SearchTerms:  keywords,
		Members:      members,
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
