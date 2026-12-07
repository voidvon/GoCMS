package site

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gocms/internal/auth"
	"gocms/internal/db"
	"gocms/internal/member"
)

const (
	benchMemberCount  = 512
	benchMemberPass   = "bench-password-2026"
	benchContentCount = 2000
	benchProductCount = 12
)

type benchBuyer struct {
	id       int64
	username string
	token    string
	cookie   *http.Cookie
}

type benchFixture struct {
	server        *Server
	handler       http.Handler
	database      *sql.DB
	adminToken    string
	buyers        []benchBuyer
	offerID       int64
	sampleContent int64
	ipSeq         atomic.Uint64
}

func newBenchFixture(b *testing.B, withPublishedSite bool) *benchFixture {
	b.Helper()
	b.Setenv("GOCMS_PAYMENT_KEY", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("b", 32))))

	tmpDir := b.TempDir()
	dbPath := filepath.Join(tmpDir, "bench.db")
	webRoot := filepath.Join(tmpDir, "web")
	dataDir := filepath.Join(tmpDir, "data")
	templatesDir := filepath.Clean("../../templates")

	database, err := db.Open(dbPath)
	if err != nil {
		b.Fatalf("open bench db: %v", err)
	}
	ctx := context.Background()
	if err := db.CreateSchema(ctx, database); err != nil {
		database.Close()
		b.Fatalf("create schema: %v", err)
	}

	server, err := New(database, webRoot)
	if err != nil {
		database.Close()
		b.Fatalf("new server: %v", err)
	}
	server.ConfigurePublishing(templatesDir, dataDir, "", "", "")
	if err := server.StartReadPool(ctx); err != nil {
		database.Close()
		b.Fatalf("start read pool: %v", err)
	}
	if err := server.StartAccessLogWriter(ctx); err != nil {
		_ = server.CloseReadPool()
		database.Close()
		b.Fatalf("start access log writer: %v", err)
	}

	b.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.CloseAccessLogWriter(shutdownCtx)
		_ = server.CloseReadPool()
		_ = database.Close()
	})

	seedBenchAdmin(b, server)
	adminToken, err := server.createSession("gocms")
	if err != nil {
		b.Fatalf("create admin session: %v", err)
	}

	fixture := &benchFixture{
		server:     server,
		handler:    server.Handler(),
		database:   database,
		adminToken: adminToken,
	}

	fixture.seedCatalogAndContents(b)
	fixture.seedMembers(b)

	if withPublishedSite {
		pub := server.publicationForSite(ctx, 1)
		if pub == nil {
			b.Fatal("missing site publication")
		}
		if _, err := pub.publisherSnapshot().Generate(ctx); err != nil {
			b.Fatalf("generate initial site: %v", err)
		}
	}

	return fixture
}

func seedBenchAdmin(b *testing.B, server *Server) {
	b.Helper()
	hash, err := auth.HashPassword("admin-bench-pass")
	if err != nil {
		b.Fatalf("hash admin password: %v", err)
	}
	if _, err := server.database.Exec(`
		INSERT INTO gocms_admin_user (username, password_hash, is_super, disabled)
		VALUES ('gocms', ?, 1, 0)
		ON CONFLICT(username) DO UPDATE SET password_hash = excluded.password_hash, is_super = 1, disabled = 0`, hash); err != nil {
		b.Fatalf("seed admin user: %v", err)
	}
}

func (f *benchFixture) adminJSON(b *testing.B, method, target, payload string, wantStatus int) []byte {
	b.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "gocms_admin", Value: f.adminToken})
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		b.Fatalf("%s %s status=%d want=%d body=%s", method, target, rec.Code, wantStatus, rec.Body.String())
	}
	return rec.Body.Bytes()
}

func (f *benchFixture) seedCatalogAndContents(b *testing.B) {
	b.Helper()
	ctx := context.Background()

	// Configure English secondary language via admin API.
	f.adminJSON(b, http.MethodPost, "/api/admin/languages", `{"code":"en","name":"English","is_enabled":1,"path_prefix":"en","site_mode":"subdir"}`, http.StatusCreated)

	// Configure sandbox payment channel.
	f.adminJSON(b, http.MethodPost, "/api/admin/payments/accounts",
		`{"name":"Card Gateway","provider":"pingpong","environment":"sandbox","client_id":"bench-client","merchant_id":"bench-shop","secret":"bench-secret","currency":"USD","public_url":"https://example.test","return_path":"/","enabled":true}`,
		http.StatusCreated)

	// Create general content categories and one commerce-enabled category.
	categoryIDs := make([]int64, 0, 6)
	for i := 1; i <= 5; i++ {
		name := fmt.Sprintf("Section %02d", i)
		f.adminJSON(b, http.MethodPost, "/api/admin/categories", fmt.Sprintf(`{"name":%q,"slug":"section-%02d"}`, name, i), http.StatusOK)
		var cid int64
		if err := f.database.QueryRowContext(ctx, `SELECT id FROM gocms_category WHERE name = ?`, name).Scan(&cid); err != nil {
			b.Fatalf("query category %s: %v", name, err)
		}
		categoryIDs = append(categoryIDs, cid)
	}

	f.adminJSON(b, http.MethodPost, "/api/admin/categories", `{"name":"Storefront Catalog","slug":"catalog","commerce_enabled":true}`, http.StatusOK)
	var commerceCatID int64
	if err := f.database.QueryRowContext(ctx, `SELECT id FROM gocms_category WHERE name = 'Storefront Catalog'`).Scan(&commerceCatID); err != nil {
		b.Fatalf("query commerce category: %v", err)
	}

	// Create sellable items via admin API so product/offer metadata is complete.
	for i := 1; i <= benchProductCount; i++ {
		payload := fmt.Sprintf(`{
			"title":"Catalog Item %02d",
			"category_id":%d,
			"cover_image":"https://example.test/item-%02d.png",
			"summary":"Standard catalog item %02d summary",
			"body":"<p>Detailed specification for catalog item %02d.</p>",
			"visible":1,
			"commerce":{
				"enabled":true,
				"kind":"physical",
				"currency":"USD",
				"variants":[
					{"id":0,"sku":"SKU-%02d-STD","specifications":[],"amount":%d,"enabled":true}
				]
			}
		}`, i, commerceCatID, i, i, i, i, 1200+i*100)
		f.adminJSON(b, http.MethodPost, "/api/admin/content", payload, http.StatusOK)
	}

	offers, err := f.server.commerce.Offers(ctx, 1, true, 1)
	if err != nil || len(offers) == 0 {
		b.Fatalf("load seeded offers: %v (count=%d)", err, len(offers))
	}
	f.offerID = offers[0].ID

	// Bulk insert 2,000 published contents + English translations in a single transaction.
	tx, err := f.database.BeginTx(ctx, nil)
	if err != nil {
		b.Fatalf("begin seed content tx: %v", err)
	}
	contentStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO "gocms_content" ("site_id", "category_id", "route_key", "title", "code", "summary", "body", "visible", "sort_order")
		VALUES (1, ?, ?, ?, ?, ?, ?, 1, ?)`)
	if err != nil {
		_ = tx.Rollback()
		b.Fatalf("prepare content insert: %v", err)
	}
	defer contentStmt.Close()

	transStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO "gocms_content_translation" ("content_id", "lang", "title", "summary", "body")
		VALUES (?, 'en', ?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		b.Fatalf("prepare translation insert: %v", err)
	}
	defer transStmt.Close()

	keywords := []string{"alpha", "beta", "gamma", "delta", "omega"}
	for i := 1; i <= benchContentCount; i++ {
		catID := categoryIDs[(i-1)%len(categoryIDs)]
		kw := keywords[i%len(keywords)]
		routeKey := fmt.Sprintf("entry-%04d", i)
		title := fmt.Sprintf("文档条目 %04d %s 技术规范", i, kw)
		code := fmt.Sprintf("DOC-%04d", i)
		summary := fmt.Sprintf("这是第 %04d 篇公开内容的摘要说明，包含检索词 %s。", i, kw)
		body := fmt.Sprintf("<p>正文段落 %04d：用于基准测试的标准结构化内容正文，关键字 %s，支持分页、全文匹配与静态化渲染。</p>", i, kw)

		res, err := contentStmt.ExecContext(ctx, catID, routeKey, title, code, summary, body, i)
		if err != nil {
			_ = tx.Rollback()
			b.Fatalf("insert content %d: %v", i, err)
		}
		cid, err := res.LastInsertId()
		if err != nil {
			_ = tx.Rollback()
			b.Fatalf("last insert id %d: %v", i, err)
		}
		if f.sampleContent == 0 {
			f.sampleContent = cid
		}
		enTitle := fmt.Sprintf("Document Entry %04d %s module specification", i, kw)
		enSummary := fmt.Sprintf("Summary for entry %04d covering %s module metrics.", i, kw)
		enBody := fmt.Sprintf("<p>Body content %04d for multilingual search benchmark (%s module).</p>", i, kw)
		if _, err := transStmt.ExecContext(ctx, cid, enTitle, enSummary, enBody); err != nil {
			_ = tx.Rollback()
			b.Fatalf("insert translation %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatalf("commit content seed: %v", err)
	}
}

func (f *benchFixture) seedMembers(b *testing.B) {
	b.Helper()
	ctx := context.Background()

	passHash, err := auth.HashPassword(benchMemberPass)
	if err != nil {
		b.Fatalf("hash member password: %v", err)
	}

	tx, err := f.database.BeginTx(ctx, nil)
	if err != nil {
		b.Fatalf("begin member seed tx: %v", err)
	}
	userStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO gocms_user (site_id, site_ids, username, email, password_hash, display_name, status, max_sessions)
		VALUES (1, '[1]', ?, ?, ?, ?, 'active', 100)`)
	if err != nil {
		_ = tx.Rollback()
		b.Fatalf("prepare user insert: %v", err)
	}
	defer userStmt.Close()

	sessStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO gocms_user_session (token_hash, user_id, expires_at, ip, user_agent)
		VALUES (?, ?, ?, '127.0.0.1', 'gocms-bench')`)
	if err != nil {
		_ = tx.Rollback()
		b.Fatalf("prepare session insert: %v", err)
	}
	defer sessStmt.Close()

	expiresAt := time.Now().Add(24 * time.Hour).Unix()
	buyers := make([]benchBuyer, 0, benchMemberCount)

	for i := 0; i < benchMemberCount; i++ {
		username := fmt.Sprintf("member_%04d", i)
		email := fmt.Sprintf("member_%04d@example.test", i)
		displayName := fmt.Sprintf("Member %04d", i)
		res, err := userStmt.ExecContext(ctx, username, email, passHash, displayName)
		if err != nil {
			_ = tx.Rollback()
			b.Fatalf("insert member %d: %v", i, err)
		}
		uid, err := res.LastInsertId()
		if err != nil {
			_ = tx.Rollback()
			b.Fatalf("member id %d: %v", i, err)
		}
		rawToken := fmt.Sprintf("bench-session-token-%04d-secret-value", i)
		if _, err := sessStmt.ExecContext(ctx, member.TokenHash(rawToken), uid, expiresAt); err != nil {
			_ = tx.Rollback()
			b.Fatalf("insert member session %d: %v", i, err)
		}
		buyers = append(buyers, benchBuyer{
			id:       uid,
			username: username,
			token:    rawToken,
			cookie:   &http.Cookie{Name: memberCookieName, Value: rawToken},
		})
	}
	if err := tx.Commit(); err != nil {
		b.Fatalf("commit member seed: %v", err)
	}
	f.buyers = buyers
}

// nextPublicRemoteAddr returns a distinct non-loopback public test IP per call
// so per-IP business rate limiters (e.g. 20 orders / 15m per IP) do not throttle
// multi-tenant / multi-visitor concurrency benchmarks.
func (f *benchFixture) nextPublicRemoteAddr() string {
	n := f.ipSeq.Add(1)
	b1 := byte(198)
	b2 := byte(18 + ((n >> 16) & 1))
	b3 := byte((n >> 8) & 0xff)
	b4 := byte((n & 0xfe) | 1)
	return fmt.Sprintf("%d.%d.%d.%d:44321", b1, b2, b3, b4)
}

type latencyRecorder struct {
	mu      sync.Mutex
	samples []time.Duration
}

func (r *latencyRecorder) merge(local []time.Duration) {
	if len(local) == 0 {
		return
	}
	r.mu.Lock()
	r.samples = append(r.samples, local...)
	r.mu.Unlock()
}

func (r *latencyRecorder) report(b *testing.B, elapsed time.Duration) {
	b.Helper()
	if elapsed > 0 && b.N > 0 {
		b.ReportMetric(float64(b.N)/elapsed.Seconds(), "req/s")
	}
	if len(r.samples) == 0 {
		return
	}
	slices.Sort(r.samples)
	b.ReportMetric(percentileMillis(r.samples, 0.50), "p50-ms")
	b.ReportMetric(percentileMillis(r.samples, 0.95), "p95-ms")
	b.ReportMetric(percentileMillis(r.samples, 0.99), "p99-ms")
}

func percentileMillis(sorted []time.Duration, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * q)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return float64(sorted[idx].Microseconds()) / 1000.0
}

func runSerialHTTPBench(b *testing.B, handler http.Handler, makeReq func(i int) *http.Request, checkStatus func(code int) bool) {
	b.Helper()
	var rec latencyRecorder
	local := make([]time.Duration, 0, b.N)

	b.ReportAllocs()
	b.ResetTimer()
	start := time.Now()
	for i := 0; i < b.N; i++ {
		req := makeReq(i)
		w := httptest.NewRecorder()
		t0 := time.Now()
		handler.ServeHTTP(w, req)
		local = append(local, time.Since(t0))
		if !checkStatus(w.Code) {
			b.Fatalf("unexpected status %d on %s %s: %s", w.Code, req.Method, req.URL.String(), w.Body.String())
		}
	}
	elapsed := time.Since(start)
	b.StopTimer()

	rec.merge(local)
	rec.report(b, elapsed)
}

func runParallelHTTPBench(b *testing.B, handler http.Handler, makeReq func(seq uint64) *http.Request, checkStatus func(code int) bool) {
	b.Helper()
	var rec latencyRecorder
	var seq atomic.Uint64
	var failOnce sync.Once
	var failMsg string

	b.ReportAllocs()
	b.ResetTimer()
	start := time.Now()
	b.RunParallel(func(pb *testing.PB) {
		local := make([]time.Duration, 0, 256)
		for pb.Next() {
			id := seq.Add(1)
			req := makeReq(id)
			w := httptest.NewRecorder()
			t0 := time.Now()
			handler.ServeHTTP(w, req)
			local = append(local, time.Since(t0))
			if !checkStatus(w.Code) {
				failOnce.Do(func() {
					failMsg = fmt.Sprintf("unexpected status %d on %s %s: %s", w.Code, req.Method, req.URL.String(), w.Body.String())
				})
				return
			}
		}
		rec.merge(local)
	})
	elapsed := time.Since(start)
	b.StopTimer()

	if failMsg != "" {
		b.Fatal(failMsg)
	}
	rec.report(b, elapsed)
}

func expectOK(code int) bool { return code == http.StatusOK }

// BenchmarkAPIRead compares single-goroutine latency against multi-goroutine
// concurrent throughput & tail latency across core read endpoints.
func BenchmarkAPIRead(b *testing.B) {
	fixture := newBenchFixture(b, true)

	cases := []struct {
		name string
		req  func(seq uint64) *http.Request
	}{
		{
			name: "Health",
			req: func(uint64) *http.Request {
				return httptest.NewRequest(http.MethodGet, "/api/health", nil)
			},
		},
		{
			name: "StaticHome",
			req: func(uint64) *http.Request {
				return httptest.NewRequest(http.MethodGet, "/", nil)
			},
		},
		{
			name: "ContentList",
			req: func(seq uint64) *http.Request {
				page := (seq % 10) + 1
				return httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/content?page=%d&page_size=20", page), nil)
			},
		},
		{
			name: "SearchKeyword",
			req: func(seq uint64) *http.Request {
				terms := []string{"alpha", "beta", "gamma", "delta", "DOC-01"}
				q := terms[seq%uint64(len(terms))]
				return httptest.NewRequest(http.MethodGet, "/api/search?q="+q+"&page=1&page_size=20", nil)
			},
		},
		{
			name: "SearchColdUncached",
			req: func(seq uint64) *http.Request {
				// 2,000 distinct code terms exceed the 512-entry cache, measuring pure uncached SQL latency.
				q := fmt.Sprintf("DOC-%04d", (seq%benchContentCount)+1)
				return httptest.NewRequest(http.MethodGet, "/api/search?q="+q+"&page=1&page_size=20", nil)
			},
		},
		{
			name: "SearchTranslation",
			req: func(seq uint64) *http.Request {
				terms := []string{"alpha", "beta", "module", "specification"}
				q := terms[seq%uint64(len(terms))]
				return httptest.NewRequest(http.MethodGet, "/api/search?q="+q+"&lang=en&page=1&page_size=20", nil)
			},
		},
		{
			name: "CommerceCatalog",
			req: func(uint64) *http.Request {
				return httptest.NewRequest(http.MethodGet, "/api/commerce/catalog?page=1", nil)
			},
		},
		{
			name: "MemberProfile",
			req: func(seq uint64) *http.Request {
				buyer := fixture.buyers[seq%uint64(len(fixture.buyers))]
				r := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
				r.AddCookie(buyer.cookie)
				return r
			},
		},
	}

	for _, tc := range cases {
		b.Run(tc.name+"/Serial", func(b *testing.B) {
			runSerialHTTPBench(b, fixture.handler, func(i int) *http.Request {
				return tc.req(uint64(i))
			}, expectOK)
		})
		b.Run(tc.name+"/Parallel", func(b *testing.B) {
			runParallelHTTPBench(b, fixture.handler, tc.req, expectOK)
		})
	}
}

// BenchmarkAPICPUAndAuth measures CPU-heavy endpoints (image captcha synthesis
// and password hash verification + session transaction under concurrency).
func BenchmarkAPICPUAndAuth(b *testing.B) {
	fixture := newBenchFixture(b, false)

	b.Run("CaptchaSlide/Parallel", func(b *testing.B) {
		runParallelHTTPBench(b, fixture.handler, func(uint64) *http.Request {
			return httptest.NewRequest(http.MethodGet, "/api/captcha/slide", nil)
		}, expectOK)
	})

	b.Run("MemberLogin/Parallel", func(b *testing.B) {
		// Track the latest session token per account with a per-account mutex so
		// concurrent logins rotate sessions cleanly without hitting max_sessions.
		type loginSlot struct {
			mu       sync.Mutex
			username string
			cookie   *http.Cookie
		}
		slots := make([]loginSlot, len(fixture.buyers))
		for i, buyer := range fixture.buyers {
			slots[i] = loginSlot{username: buyer.username, cookie: buyer.cookie}
		}

		var rec latencyRecorder
		var seq atomic.Uint64
		var failOnce sync.Once
		var failMsg string

		b.ReportAllocs()
		b.ResetTimer()
		start := time.Now()
		b.RunParallel(func(pb *testing.PB) {
			local := make([]time.Duration, 0, 64)
			for pb.Next() {
				idx := seq.Add(1) % uint64(len(slots))
				slot := &slots[idx]
				slot.mu.Lock()
				payload := fmt.Sprintf(`{"username":%q,"password":%q}`, slot.username, benchMemberPass)
				req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				req.RemoteAddr = fixture.nextPublicRemoteAddr()
				if slot.cookie != nil {
					req.AddCookie(slot.cookie)
				}
				w := httptest.NewRecorder()
				t0 := time.Now()
				fixture.handler.ServeHTTP(w, req)
				local = append(local, time.Since(t0))
				if w.Code == http.StatusOK {
					for _, c := range w.Result().Cookies() {
						if c.Name == memberCookieName {
							slot.cookie = c
							break
						}
					}
				} else {
					code := w.Code
					body := w.Body.String()
					failOnce.Do(func() {
						failMsg = fmt.Sprintf("login status=%d body=%s", code, body)
					})
					slot.mu.Unlock()
					return
				}
				slot.mu.Unlock()
			}
			rec.merge(local)
		})
		elapsed := time.Since(start)
		b.StopTimer()

		if failMsg != "" {
			b.Fatal(failMsg)
		}
		rec.report(b, elapsed)
	})
}

// BenchmarkConcurrentWrite stresses SQLite write serialization, background
// goroutine contention, order creation transactions, and idempotency safety.
func BenchmarkConcurrentWrite(b *testing.B) {
	fixture := newBenchFixture(b, false)

	b.Run("FeedbackSubmit/Parallel", func(b *testing.B) {
		runParallelHTTPBench(b, fixture.handler, func(seq uint64) *http.Request {
			form := url.Values{
				"title":   {fmt.Sprintf("Benchmark Inquiry %d", seq)},
				"name":    {"Visitor"},
				"phone":   {"13800000000"},
				"email":   {"visitor@example.test"},
				"content": {"Concurrent feedback write throughput check."},
			}
			req := httptest.NewRequest(http.MethodPost, "/api/messages", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.RemoteAddr = fixture.nextPublicRemoteAddr()
			return req
		}, func(code int) bool {
			return code == http.StatusCreated
		})
	})

	b.Run("CommerceCreateOrder/Parallel", func(b *testing.B) {
		// Reset rate-limit event rows before running order write benchmark.
		_, _ = fixture.database.Exec(`DELETE FROM gocms_user_event`)
		var userOrderCounts [benchMemberCount]atomic.Uint64

		runParallelHTTPBench(b, fixture.handler, func(seq uint64) *http.Request {
			buyerIdx := seq % benchMemberCount
			// Keep per-account rate limit window clear when b.N exceeds 15*benchMemberCount.
			if userOrderCounts[buyerIdx].Add(1)%15 == 0 {
				_, _ = fixture.database.Exec(`DELETE FROM gocms_user_event WHERE action LIKE 'rate:commerce-order:%'`)
			}
			buyer := fixture.buyers[buyerIdx]
			body := fmt.Sprintf(`{"offer_id":%d,"quantity":1,"email":"%s@example.test","customer_name":"Buyer %d","address":{"street":"100 Main St","city":"Austin","state":"TX","postcode":"78701","country":"US"}}`,
				fixture.offerID, buyer.username, buyer.id)
			req := httptest.NewRequest(http.MethodPost, "/api/commerce/orders", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", fmt.Sprintf("benchmark-order-key-%06d-%08d", buyer.id, seq))
			req.RemoteAddr = fixture.nextPublicRemoteAddr()
			req.AddCookie(buyer.cookie)
			return req
		}, func(code int) bool {
			return code == http.StatusCreated
		})
	})

	b.Run("CommerceIdempotentReplay/Parallel", func(b *testing.B) {
		_, _ = fixture.database.Exec(`DELETE FROM gocms_user_event`)
		const poolSize = 128
		payloads := make([][]byte, poolSize)
		keys := make([]string, poolSize)
		for i := 0; i < poolSize; i++ {
			buyer := fixture.buyers[i]
			keys[i] = fmt.Sprintf("shared-idempotency-key-buyer-%04d", buyer.id)
			payloads[i] = []byte(fmt.Sprintf(`{"offer_id":%d,"quantity":2,"email":"%s@example.test","customer_name":"Idem Buyer","address":{"street":"100 Main St","city":"Austin","state":"TX","postcode":"78701","country":"US"}}`, fixture.offerID, buyer.username))
		}

		runParallelHTTPBench(b, fixture.handler, func(seq uint64) *http.Request {
			slot := seq % poolSize
			if seq%512 == 0 {
				_, _ = fixture.database.Exec(`DELETE FROM gocms_user_event WHERE action LIKE 'rate:commerce-order:%'`)
			}
			buyer := fixture.buyers[slot]
			req := httptest.NewRequest(http.MethodPost, "/api/commerce/orders", bytes.NewReader(payloads[slot]))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", keys[slot])
			req.RemoteAddr = fixture.nextPublicRemoteAddr()
			req.AddCookie(buyer.cookie)
			return req
		}, func(code int) bool {
			// Concurrent replay of identical Idempotency-Key must either return the
			// created/existing order (200/201) or cleanly report in-flight conflict (409), never 500.
			return code == http.StatusCreated || code == http.StatusOK || code == http.StatusConflict
		})

		var duplicateKeys int
		if err := fixture.database.QueryRow(`
			SELECT COUNT(*) FROM (
				SELECT buyer_id, idempotency_key, COUNT(*) AS c
				FROM gocms_commerce_order
				WHERE site_id = 1 AND idempotency_key LIKE 'shared-idempotency-key-buyer-%'
				GROUP BY buyer_id, idempotency_key
				HAVING c > 1
			)`).Scan(&duplicateKeys); err != nil {
			b.Fatalf("check duplicate idempotent orders: %v", err)
		}
		if duplicateKeys != 0 {
			b.Fatalf("idempotency invariant violated: %d keys produced multiple orders", duplicateKeys)
		}
	})
}

// BenchmarkMixedWorkload simulates realistic CMS traffic (75% public reads,
// 15% authenticated/storefront reads, 10% writes) with and without concurrent
// background content publishing.
func BenchmarkMixedWorkload(b *testing.B) {
	fixture := newBenchFixture(b, true)

	makeMixedReq := func(seq uint64) (*http.Request, func(int) bool) {
		bucket := seq % 20
		switch {
		case bucket < 6: // 30% static homepage
			return httptest.NewRequest(http.MethodGet, "/", nil), expectOK
		case bucket < 11: // 25% content list
			page := (seq % 10) + 1
			return httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/content?page=%d&page_size=20", page), nil), expectOK
		case bucket < 15: // 20% search
			terms := []string{"alpha", "beta", "gamma", "delta"}
			q := terms[seq%uint64(len(terms))]
			return httptest.NewRequest(http.MethodGet, "/api/search?q="+q+"&page=1&page_size=20", nil), expectOK
		case bucket < 17: // 10% commerce catalog
			return httptest.NewRequest(http.MethodGet, "/api/commerce/catalog?page=1", nil), expectOK
		case bucket == 17: // 5% member profile
			buyer := fixture.buyers[seq%uint64(len(fixture.buyers))]
			r := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
			r.AddCookie(buyer.cookie)
			return r, expectOK
		case bucket == 18: // 5% feedback submit
			form := url.Values{
				"title":   {fmt.Sprintf("Mixed Feedback %d", seq)},
				"name":    {"Visitor"},
				"phone":   {"13900000000"},
				"content": {"Mixed workload inquiry."},
			}
			r := httptest.NewRequest(http.MethodPost, "/api/messages", strings.NewReader(form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.RemoteAddr = fixture.nextPublicRemoteAddr()
			return r, func(code int) bool { return code == http.StatusCreated }
		default: // 5% order creation
			if seq%200 == 19 {
				_, _ = fixture.database.Exec(`DELETE FROM gocms_user_event WHERE action LIKE 'rate:commerce-order:%'`)
			}
			buyer := fixture.buyers[seq%uint64(len(fixture.buyers))]
			body := fmt.Sprintf(`{"offer_id":%d,"quantity":1,"email":"%s@example.test","customer_name":"Buyer","address":{"street":"100 Main St","city":"Austin","state":"TX","postcode":"78701","country":"US"}}`,
				fixture.offerID, buyer.username)
			r := httptest.NewRequest(http.MethodPost, "/api/commerce/orders", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Idempotency-Key", fmt.Sprintf("benchmark-mixed-order-key-%08d", seq))
			r.RemoteAddr = fixture.nextPublicRemoteAddr()
			r.AddCookie(buyer.cookie)
			return r, func(code int) bool { return code == http.StatusCreated }
		}
	}

	runMixed := func(b *testing.B) {
		var rec latencyRecorder
		var seq atomic.Uint64
		var failOnce sync.Once
		var failMsg string

		b.ReportAllocs()
		b.ResetTimer()
		start := time.Now()
		b.RunParallel(func(pb *testing.PB) {
			local := make([]time.Duration, 0, 256)
			for pb.Next() {
				id := seq.Add(1)
				req, check := makeMixedReq(id)
				w := httptest.NewRecorder()
				t0 := time.Now()
				fixture.handler.ServeHTTP(w, req)
				local = append(local, time.Since(t0))
				if !check(w.Code) {
					failOnce.Do(func() {
						failMsg = fmt.Sprintf("mixed status=%d on %s %s: %s", w.Code, req.Method, req.URL.String(), w.Body.String())
					})
					return
				}
			}
			rec.merge(local)
		})
		elapsed := time.Since(start)
		b.StopTimer()

		if failMsg != "" {
			b.Fatal(failMsg)
		}
		rec.report(b, elapsed)
	}

	b.Run("Steady", runMixed)

	b.Run("DuringContentPublish", func(b *testing.B) {
		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		pub := fixture.server.publicationForSite(context.Background(), 1)
		if pub == nil {
			b.Fatal("missing site publication")
		}
		publisher := pub.publisherSnapshot()
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				_, _ = publisher.GenerateContent(ctx, fixture.sampleContent)
			}
		}()

		runMixed(b)

		cancel()
		wg.Wait()
	})

	b.Run("DuringFullSitePublish", func(b *testing.B) {
		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		pub := fixture.server.publicationForSite(context.Background(), 1)
		if pub == nil {
			b.Fatal("missing site publication")
		}
		publisher := pub.publisherSnapshot()
		var fullRuns atomic.Uint64
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				if _, err := publisher.Generate(ctx); err == nil {
					fullRuns.Add(1)
				}
			}
		}()

		runMixed(b)

		cancel()
		wg.Wait()
		b.ReportMetric(float64(fullRuns.Load()), "publishes")
	})

	b.Run("DuringDatabaseSnapshot", func(b *testing.B) {
		ctx, cancel := context.WithCancel(context.Background())
		snapDir := b.TempDir()
		var wg sync.WaitGroup
		var snapRuns atomic.Uint64
		var snapSeq atomic.Uint64
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				target := filepath.Join(snapDir, fmt.Sprintf("snapshot-%d.sqlite3", snapSeq.Add(1)))
				err := db.Snapshot(ctx, fixture.database, target)
				_ = os.Remove(target)
				if err == nil {
					snapRuns.Add(1)
				}
			}
		}()

		runMixed(b)

		cancel()
		wg.Wait()
		b.ReportMetric(float64(snapRuns.Load()), "snapshots")
	})
}

// BenchmarkOverloadIsolation verifies P1 load-shedding (503 Retry-After) and
// fault isolation: saturating Argon2id password verification + slide captcha
// synthesis must stay memory-bounded, shed excess load cleanly without 500s,
// and keep normal public read tail latency responsive. It also benchmarks
// accessLogWriter priority backpressure under extreme request rates.
func BenchmarkOverloadIsolation(b *testing.B) {
	fixture := newBenchFixture(b, true)

	b.Run("PublicReadsDuringAuthAndCaptchaFlood", func(b *testing.B) {
		ctx, cancel := context.WithCancel(context.Background())
		var floodWG sync.WaitGroup
		var floodOK, floodShed atomic.Uint64
		var floodErrOnce sync.Once
		var floodErrMsg string

		recordFloodFault := func(msg string) {
			floodErrOnce.Do(func() {
				floodErrMsg = msg
			})
		}

		// Exceed Argon2id workers + 128 wait queue so 503 load shedding actively engages.
		const loginFloodWorkers = 160
		const loginPayload = `{"username":"gocms","password":"admin-bench-pass"}`
		for w := 0; w < loginFloodWorkers; w++ {
			floodWG.Add(1)
			go func() {
				defer floodWG.Done()
				for ctx.Err() == nil {
					req := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader(loginPayload)).WithContext(ctx)
					req.Header.Set("Content-Type", "application/json")
					req.RemoteAddr = fixture.nextPublicRemoteAddr()
					rec := httptest.NewRecorder()
					fixture.handler.ServeHTTP(rec, req)
					if ctx.Err() != nil {
						return
					}
					switch rec.Code {
					case http.StatusOK:
						floodOK.Add(1)
					case http.StatusServiceUnavailable:
						if strings.TrimSpace(rec.Header().Get("Retry-After")) == "" {
							recordFloodFault("503 on /api/admin/login missing Retry-After header")
							return
						}
						floodShed.Add(1)
					default:
						recordFloodFault(fmt.Sprintf("unexpected login flood status=%d body=%s", rec.Code, rec.Body.String()))
						return
					}
				}
			}()
		}

		// Exceed slide captcha workers + 64 wait queue simultaneously.
		const captchaFloodWorkers = 96
		for w := 0; w < captchaFloodWorkers; w++ {
			floodWG.Add(1)
			go func() {
				defer floodWG.Done()
				for ctx.Err() == nil {
					req := httptest.NewRequest(http.MethodGet, "/api/captcha/slide", nil).WithContext(ctx)
					req.RemoteAddr = fixture.nextPublicRemoteAddr()
					rec := httptest.NewRecorder()
					fixture.handler.ServeHTTP(rec, req)
					if ctx.Err() != nil {
						return
					}
					switch rec.Code {
					case http.StatusOK:
						floodOK.Add(1)
					case http.StatusServiceUnavailable:
						if strings.TrimSpace(rec.Header().Get("Retry-After")) == "" {
							recordFloodFault("503 on /api/captcha/slide missing Retry-After header")
							return
						}
						floodShed.Add(1)
					default:
						recordFloodFault(fmt.Sprintf("unexpected captcha flood status=%d body=%s", rec.Code, rec.Body.String()))
						return
					}
				}
			}()
		}

		// Give flood goroutines a brief head start so queues are actively saturated.
		time.Sleep(30 * time.Millisecond)

		runParallelHTTPBench(b, fixture.handler, func(seq uint64) *http.Request {
			if seq%2 == 0 {
				r := httptest.NewRequest(http.MethodGet, "/", nil)
				r.RemoteAddr = fixture.nextPublicRemoteAddr()
				return r
			}
			page := (seq % 10) + 1
			r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/content?page=%d&page_size=20", page), nil)
			r.RemoteAddr = fixture.nextPublicRemoteAddr()
			return r
		}, expectOK)

		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)

		cancel()
		floodWG.Wait()

		if floodErrMsg != "" {
			b.Fatal(floodErrMsg)
		}
		totalFlood := floodOK.Load() + floodShed.Load()
		if totalFlood > 0 {
			b.ReportMetric(float64(floodShed.Load())*100.0/float64(totalFlood), "shed-%")
		}
		b.ReportMetric(float64(mem.HeapInuse)/(1024*1024), "heap-mib")
	})

	b.Run("AccessLogQueueBackpressure", func(b *testing.B) {
		writer := fixture.server.accessLogWriter
		if writer == nil {
			b.Fatal("accessLogWriter not initialized")
		}
		beforeDrop5xx := writer.dropped[2].Load()

		runParallelHTTPBench(b, fixture.handler, func(seq uint64) *http.Request {
			// 90% normal 200 static page views, 10% 404 probes saturating accessLogWriter.enqueue.
			if seq%10 == 0 {
				r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/missing-probe-%d.html", seq%200), nil)
				r.RemoteAddr = fixture.nextPublicRemoteAddr()
				return r
			}
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = fixture.nextPublicRemoteAddr()
			return r
		}, func(code int) bool {
			return code == http.StatusOK || code == http.StatusNotFound
		})

		afterDrop5xx := writer.dropped[2].Load()
		if afterDrop5xx != beforeDrop5xx {
			b.Fatalf("reserved 5xx access log slots dropped unexpectedly: %d -> %d", beforeDrop5xx, afterDrop5xx)
		}
		b.ReportMetric(float64(writer.written.Load()), "logged")
		b.ReportMetric(float64(writer.dropped[0].Load()), "drop2xx")
	})
}
