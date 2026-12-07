package site

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gocms/internal/apikey"
	"gocms/internal/auth"
	"gocms/internal/db"
	"gocms/internal/routing"
	"gocms/internal/templateconfig"
	"gocms/internal/translation"
)

type adminCredentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type AdminUser struct {
	CategoryIDs     []int64            `json:"category_ids"`
	SiteIDs         []int64            `json:"site_ids"`
	SitePermissions map[int64][]string `json:"site_permissions,omitempty"`
	ID              int64              `json:"id"`
	Username        string             `json:"username"`
	Flags           string             `json:"flags"`
	IsSuper         bool               `json:"is_super"`
	GroupID         int64              `json:"group_id"`
	Permissions     []string           `json:"permissions"`
}

func (u *AdminUser) PermissionsForSite(siteID int64) []string {
	if u == nil {
		return nil
	}
	if u.IsSuper {
		return []string{"*"}
	}
	if len(u.SitePermissions) > 0 {
		if perms, ok := u.SitePermissions[siteID]; ok {
			return perms
		}
		return nil
	}
	return u.Permissions
}

func (u *AdminUser) HasPermissionInSite(siteID int64, perm string) bool {
	if u == nil {
		return false
	}
	if u.IsSuper {
		return true
	}
	perms := u.PermissionsForSite(siteID)
	for _, p := range perms {
		if p == perm || p == "*" {
			return true
		}
	}
	return false
}

func (u *AdminUser) CanManageSite(siteID int64) bool {
	if u == nil {
		return false
	}
	if u.IsSuper {
		return true
	}
	if len(u.SitePermissions) > 0 {
		_, ok := u.SitePermissions[siteID]
		return ok
	}
	if u.SiteIDs == nil {
		return true
	}
	for _, id := range u.SiteIDs {
		if id == siteID {
			return true
		}
	}
	return false
}

type AdminStats struct {
	Contents        int64 `json:"contents"`
	VisibleContents int64 `json:"visible_contents"`
	Messages        int64 `json:"messages"`
	PendingMessages int64 `json:"pending_messages"`
	// Access carries the per-site public traffic and error statistics.
	Access AccessLogSummary `json:"access"`
}

type CategoryOption struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	ParentID        int64  `json:"parent_id"`
	OrderID         int64  `json:"order_id"`
	PageType        string `json:"page_type"`
	ModelID         int64  `json:"model_id"`
	CommerceEnabled bool   `json:"commerce_enabled"`
}

type CategoryItem struct {
	CommerceEnabled   bool                               `json:"commerce_enabled"`
	ID                int64                              `json:"id"`
	Name              string                             `json:"name"`
	ParentID          int64                              `json:"parent_id"`
	OrderID           int64                              `json:"order_id"`
	ListPageSize      int64                              `json:"list_page_size"`
	PageType          string                             `json:"page_type"`
	RouteID           int64                              `json:"route_id"`
	ContentCount      int64                              `json:"content_count"`
	ListPath          string                             `json:"list_path"`
	ListFilePattern   string                             `json:"list_file_pattern"`
	ListTemplate      string                             `json:"list_template"`
	CoverTemplate     string                             `json:"cover_template"`
	DetailPath        string                             `json:"detail_path"`
	DetailFilePattern string                             `json:"detail_file_pattern"`
	DetailTemplate    string                             `json:"detail_template"`
	SEOTitle          string                             `json:"seo_title,omitempty"`
	Description       string                             `json:"description,omitempty"`
	CoverContent      string                             `json:"cover_content,omitempty"`
	ModelID           int64                              `json:"model_id"`
	LinkURL           string                             `json:"link_url,omitempty"`
	NavPosition       string                             `json:"nav_position"`
	Lang              string                             `json:"lang,omitempty"`
	IsFallback        bool                               `json:"is_fallback,omitempty"`
	FallbackLang      string                             `json:"fallback_lang,omitempty"`
	Translations      map[string]CategoryTranslationItem `json:"translations,omitempty"`
}

type categoryPayload struct {
	CommerceEnabled   *bool                              `json:"commerce_enabled,omitempty"`
	Lang              string                             `json:"lang,omitempty"`
	Translations      map[string]CategoryTranslationItem `json:"translations,omitempty"`
	Name              string                             `json:"name"`
	ParentID          int64                              `json:"parent_id"`
	OrderID           int64                              `json:"order_id"`
	RouteID           int64                              `json:"route_id,omitempty"`
	ListPageSize      int64                              `json:"list_page_size"`
	PageType          string                             `json:"page_type"`
	ListPath          string                             `json:"list_path"`
	ListFilePattern   string                             `json:"list_file_pattern"`
	ListTemplate      string                             `json:"list_template"`
	CoverTemplate     string                             `json:"cover_template"`
	DetailPath        string                             `json:"detail_path"`
	DetailFilePattern string                             `json:"detail_file_pattern"`
	DetailTemplate    string                             `json:"detail_template"`
	SEOTitle          string                             `json:"seo_title"`
	Description       string                             `json:"description"`
	CoverContent      string                             `json:"cover_content"`
	ModelID           int64                              `json:"model_id"`
	LinkURL           string                             `json:"link_url,omitempty"`
	NavPosition       string                             `json:"nav_position,omitempty"`
}

func (s *Server) adminSetupStatus(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(response)
		return
	}
	var count int
	if err := s.database.QueryRowContext(request.Context(), `SELECT COUNT(*) FROM "gocms_admin_user"`).Scan(&count); err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"needs_setup": count == 0})
}

func (s *Server) adminLogin(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		methodNotAllowed(response)
		return
	}
	var credentials adminCredentials
	if err := decodeRequest(request, &credentials); err != nil {
		http.Error(response, "invalid login payload", http.StatusBadRequest)
		return
	}
	credentials.Username = strings.TrimSpace(credentials.Username)

	var adminCount int
	if err := s.database.QueryRowContext(request.Context(), `SELECT COUNT(*) FROM "gocms_admin_user"`).Scan(&adminCount); err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	if adminCount == 0 {
		if credentials.Username == "" {
			writeJSON(response, http.StatusBadRequest, map[string]string{"error": "用户名不能为空"})
			return
		}
		if len(credentials.Password) < 8 || len(credentials.Password) > 256 {
			writeJSON(response, http.StatusBadRequest, map[string]string{"error": "管理员密码长度需在 8 到 256 位之间"})
			return
		}
		hash, err := auth.HashPasswordContext(request.Context(), credentials.Password)
		if err != nil {
			if errors.Is(err, auth.ErrBusy) {
				response.Header().Set("Retry-After", "3")
				writeJSON(response, http.StatusServiceUnavailable, map[string]string{"error": "登录验证繁忙，请稍后重试"})
				return
			}
			http.Error(response, "password hashing error", http.StatusInternalServerError)
			return
		}
		tx, err := s.database.BeginTx(request.Context(), nil)
		if err != nil {
			http.Error(response, "transaction error", http.StatusInternalServerError)
			return
		}
		defer tx.Rollback()

		var doubleCheck int
		if err := tx.QueryRowContext(request.Context(), `SELECT COUNT(*) FROM "gocms_admin_user"`).Scan(&doubleCheck); err != nil {
			http.Error(response, "database error", http.StatusInternalServerError)
			return
		}
		if doubleCheck == 0 {
			if _, err := tx.ExecContext(request.Context(), `
				INSERT INTO "gocms_admin_user" ("username", "password_hash", "is_super", "disabled", "category_ids")
				VALUES (?, ?, 1, 0, 'null')`, credentials.Username, hash); err != nil {
				writeJSON(response, http.StatusInternalServerError, map[string]string{"error": "初始化超级管理员失败"})
				return
			}
			if err := tx.Commit(); err != nil {
				http.Error(response, "commit error", http.StatusInternalServerError)
				return
			}
			user, err := s.loadAdmin(request.Context(), credentials.Username)
			if err != nil {
				http.Error(response, "load user error", http.StatusInternalServerError)
				return
			}
			token, err := s.createSession(credentials.Username)
			if err != nil {
				http.Error(response, "session error", http.StatusInternalServerError)
				return
			}
			http.SetCookie(response, sessionCookie(token, int(adminSessionIdleTimeout/time.Second)))
			_, _ = s.database.ExecContext(request.Context(), `INSERT INTO gocms_admin_login (username, success, ip) VALUES (?, 1, ?)`, credentials.Username, clientIP(request))
			writeJSON(response, http.StatusOK, map[string]any{"user": *user})
			return
		}
	}

	var recentFailures int
	if err := s.database.QueryRowContext(request.Context(), `SELECT COUNT(*) FROM gocms_admin_login WHERE success = 0 AND created_at >= datetime('now','-15 minutes') AND (username = ? OR ip = ?)`, credentials.Username, clientIP(request)).Scan(&recentFailures); err != nil {
		http.Error(response, "login temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	if recentFailures >= 5 {
		response.Header().Set("Retry-After", "900")
		writeJSON(response, http.StatusTooManyRequests, map[string]string{"error": "登录失败次数过多，请 15 分钟后重试"})
		return
	}
	var user AdminUser
	var storedPassword string
	scanErr := s.readDB().QueryRowContext(request.Context(), `
		SELECT "id", COALESCE("username", ''), COALESCE("flags", ''), COALESCE("password_hash", '')
		FROM "gocms_admin_user" WHERE "username" = ?`, credentials.Username).
		Scan(&user.ID, &user.Username, &user.Flags, &storedPassword)
	var passwordMatched bool
	if scanErr == nil {
		var cmpErr error
		passwordMatched, cmpErr = auth.ComparePasswordContext(request.Context(), credentials.Password, storedPassword)
		if cmpErr != nil {
			if errors.Is(cmpErr, auth.ErrBusy) {
				response.Header().Set("Retry-After", "3")
				writeJSON(response, http.StatusServiceUnavailable, map[string]string{"error": "登录验证繁忙，请稍后重试"})
				return
			}
			http.Error(response, "login temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	if scanErr != nil || !passwordMatched {
		_, _ = s.database.ExecContext(request.Context(), `INSERT INTO gocms_admin_login (username, success, ip) VALUES (?, 0, ?)`, credentials.Username, clientIP(request))
		writeJSON(response, http.StatusUnauthorized, map[string]string{"error": "用户名或密码不正确"})
		return
	}
	loaded, err := s.loadAdmin(request.Context(), user.Username)
	if err != nil {
		_, _ = s.database.ExecContext(request.Context(), `INSERT INTO gocms_admin_login (username, success, ip) VALUES (?, 0, ?)`, user.Username, clientIP(request))
		writeJSON(response, http.StatusUnauthorized, map[string]string{"error": "用户名或密码不正确，或账号已停用"})
		return
	}
	user = *loaded
	token, err := s.createSession(user.Username)
	if err != nil {
		http.Error(response, "session error", http.StatusInternalServerError)
		return
	}
	http.SetCookie(response, sessionCookie(token, int(adminSessionIdleTimeout/time.Second)))
	_, _ = s.database.ExecContext(request.Context(), `INSERT INTO gocms_admin_login (username, success, ip) VALUES (?, 1, ?)`, user.Username, clientIP(request))
	writeJSON(response, http.StatusOK, map[string]any{"user": user})
}

func (s *Server) adminLogout(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		methodNotAllowed(response)
		return
	}
	if cookie, err := request.Cookie("gocms_admin"); err == nil {
		_, _ = s.database.ExecContext(request.Context(), `DELETE FROM "gocms_admin_session" WHERE "token" = ?`, cookie.Value)
	}
	http.SetCookie(response, sessionCookie("", -1))
	writeJSON(response, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) adminSession(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(response)
		return
	}
	user := s.currentAdmin(request)
	if user == nil {
		writeJSON(response, http.StatusUnauthorized, map[string]string{"error": "未登录"})
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"user": *user})
}

func (s *Server) adminStats(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet || !s.requireAdmin(response, request) {
		return
	}
	started := time.Now()
	window := strings.TrimSpace(request.URL.Query().Get("window"))
	if window != "" && window != "24h" && window != "today" && window != "yesterday" {
		writeJSON(response, http.StatusBadRequest, map[string]string{"error": "不支持的统计时间范围"})
		return
	}
	user := s.currentAdmin(request)
	siteID, err := s.resolveSiteID(request, user)
	if err != nil {
		writeJSON(response, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	var stats AdminStats
	queries := []struct {
		destination *int64
		query       string
	}{
		{&stats.Contents, `SELECT COUNT(*) FROM "gocms_content" WHERE "site_id" = ?`},
		{&stats.VisibleContents, `SELECT COUNT(*) FROM "gocms_content" WHERE "site_id" = ? AND "visible" = 1`},
		{&stats.Messages, `SELECT COUNT(*) FROM "gocms_message" WHERE "site_id" = ?`},
		{&stats.PendingMessages, `SELECT COUNT(*) FROM "gocms_message" WHERE "site_id" = ? AND COALESCE("state", 0) = 0`},
	}
	for _, item := range queries {
		if err := s.readDB().QueryRowContext(request.Context(), item.query, siteID).Scan(item.destination); err != nil {
			http.Error(response, "database error", http.StatusInternalServerError)
			return
		}
	}
	var summary AccessLogSummary
	if boolQuery(request.URL.Query().Get("refresh")) {
		s.dashboardStats.invalidate(siteID)
	}
	if request.URL.Query().Get("include_top") == "false" {
		summary, err = s.dashboardAccessSummaryForWindow(request.Context(), siteID, window)
	} else {
		// Keep the existing API's full, fresh snapshot for integrations.
		summary, err = s.accessLogSummaryForWindow(request.Context(), siteID, true, window)
	}
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, map[string]string{"error": "访问统计加载失败，请重试"})
		return
	}
	summary.Metrics.RetentionDays = s.accessLogs.retention()
	summary.Metrics.DayKey = s.accessLogs.dayKey(time.Now())
	stats.Access = summary
	response.Header().Set("Cache-Control", "private, no-store")
	response.Header().Set("Server-Timing", fmt.Sprintf("stats;dur=%.1f", float64(time.Since(started))/float64(time.Millisecond)))
	writeJSON(response, http.StatusOK, stats)
}

func (s *Server) adminCategories(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet && request.Method != http.MethodPost {
		methodNotAllowed(response)
		return
	}
	if !s.requireAdmin(response, request) {
		return
	}
	if request.Method == http.MethodPost {
		s.saveCategory(response, request, 0)
		return
	}
	user := s.currentAdmin(request)
	siteID, err := s.resolveSiteID(request, user)
	if err != nil {
		http.Error(response, err.Error(), http.StatusForbidden)
		return
	}

	requestedLang := strings.TrimSpace(request.URL.Query().Get("lang"))
	defaultLang, fallbackLang := s.getDefaultAndFallbackLang(request.Context(), siteID)
	if requestedLang == "" {
		requestedLang = defaultLang
	}

	if strings.EqualFold(strings.TrimSpace(request.URL.Query().Get("view")), "options") {
		s.writeCategoryOptions(response, request.Context(), siteID, requestedLang, defaultLang, fallbackLang)
		return
	}

	rows, err := s.readDB().QueryContext(request.Context(), `
		SELECT c."id", c."name", c."parent_id", c."order_id", c."list_page_size", c."page_type", c."route_id",
		       COALESCE(cc."cnt", 0),
		       c."list_path", c."list_file_pattern", c."list_template", c."cover_template", c."detail_path",
		       c."detail_file_pattern", c."detail_template",
		       COALESCE(c."model_id", 1), COALESCE(c."link_url", ''),
		       COALESCE(c."nav_position", 'main'), COALESCE(c."commerce_enabled", 0)
		FROM "gocms_category" c
		LEFT JOIN (
			SELECT "category_id", COUNT(*) AS "cnt"
			FROM "gocms_content"
			WHERE "site_id" = ?
			GROUP BY "category_id"
		) cc ON cc."category_id" = c."id"
		WHERE c."site_id" = ?
		ORDER BY c."parent_id", c."order_id", c."id"`, siteID, siteID)
	if err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	items := make([]CategoryItem, 0)
	for rows.Next() {
		var item CategoryItem
		if err := rows.Scan(&item.ID, &item.Name, &item.ParentID, &item.OrderID, &item.ListPageSize, &item.PageType, &item.RouteID,
			&item.ContentCount, &item.ListPath, &item.ListFilePattern, &item.ListTemplate,
			&item.CoverTemplate, &item.DetailPath, &item.DetailFilePattern, &item.DetailTemplate,
			&item.ModelID, &item.LinkURL, &item.NavPosition, &item.CommerceEnabled); err != nil {
			http.Error(response, "database error", http.StatusInternalServerError)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	_ = rows.Close()

	allTranslations, _ := s.loadSiteCategoryListTranslations(request.Context(), siteID)
	for i := range items {
		translations := allTranslations[items[i].ID]
		if len(translations) == 0 {
			translations = map[string]categoryListTranslation{
				defaultLang: {
					name:    items[i].Name,
					linkURL: items[i].LinkURL,
				},
			}
		}

		trans := translations[requestedLang]
		fallbackTrans := translations[fallbackLang]
		items[i].Name = translation.Text(trans.name, fallbackTrans.name)
		items[i].LinkURL = translation.Text(trans.linkURL, fallbackTrans.linkURL)
		items[i].IsFallback = requestedLang != fallbackLang && strings.TrimSpace(trans.name) == "" && strings.TrimSpace(fallbackTrans.name) != ""
		if items[i].IsFallback {
			items[i].FallbackLang = fallbackLang
		}
		items[i].Lang = requestedLang
	}
	writeJSON(response, http.StatusOK, items)
}

func (s *Server) writeCategoryOptions(response http.ResponseWriter, ctx context.Context, siteID int64, requestedLang, defaultLang, fallbackLang string) {
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT c."id", c."name", c."parent_id", c."order_id", c."page_type",
		       COALESCE(c."model_id", 1), COALESCE(c."commerce_enabled", 0)
		FROM "gocms_category" c
		WHERE c."site_id" = ?
		ORDER BY c."parent_id", c."order_id", c."id"`, siteID)
	if err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	items := make([]CategoryOption, 0)
	for rows.Next() {
		var item CategoryOption
		if err := rows.Scan(&item.ID, &item.Name, &item.ParentID, &item.OrderID, &item.PageType, &item.ModelID, &item.CommerceEnabled); err != nil {
			http.Error(response, "database error", http.StatusInternalServerError)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	_ = rows.Close()

	allTranslations, _ := s.loadSiteCategoryListTranslations(ctx, siteID)
	for i := range items {
		translations := allTranslations[items[i].ID]
		if len(translations) == 0 {
			translations = map[string]categoryListTranslation{
				defaultLang: {name: items[i].Name},
			}
		}
		trans := translations[requestedLang]
		fallbackTrans := translations[fallbackLang]
		items[i].Name = translation.Text(trans.name, fallbackTrans.name)
	}
	writeJSON(response, http.StatusOK, items)
}

func (s *Server) adminCategoryDetail(response http.ResponseWriter, request *http.Request, id int64) {
	user := s.currentAdmin(request)
	siteID, err := s.resolveSiteID(request, user)
	if err != nil {
		http.Error(response, err.Error(), http.StatusForbidden)
		return
	}

	requestedLang := strings.TrimSpace(request.URL.Query().Get("lang"))
	defaultLang, fallbackLang := s.getDefaultAndFallbackLang(request.Context(), siteID)
	if requestedLang == "" {
		requestedLang = defaultLang
	}

	var item CategoryItem
	err = s.readDB().QueryRowContext(request.Context(), `
		SELECT c."id", c."name", c."parent_id", c."order_id", c."list_page_size", c."page_type", c."route_id",
		       (SELECT COUNT(*) FROM "gocms_content" content WHERE content."category_id" = c."id"),
		       c."list_path", c."list_file_pattern", c."list_template", c."cover_template", c."detail_path",
		       c."detail_file_pattern", c."detail_template", COALESCE(c."seo_title", ''), COALESCE(c."description", ''),
		       COALESCE(c."cover_content", ''), COALESCE(c."model_id", 1), COALESCE(c."link_url", ''),
		       COALESCE(c."nav_position", 'main'), COALESCE(c."commerce_enabled", 0)
		FROM "gocms_category" c
		WHERE c."id" = ? AND c."site_id" = ?`, id, siteID).Scan(
		&item.ID, &item.Name, &item.ParentID, &item.OrderID, &item.ListPageSize, &item.PageType, &item.RouteID,
		&item.ContentCount, &item.ListPath, &item.ListFilePattern, &item.ListTemplate,
		&item.CoverTemplate, &item.DetailPath, &item.DetailFilePattern, &item.DetailTemplate,
		&item.SEOTitle, &item.Description, &item.CoverContent, &item.ModelID, &item.LinkURL, &item.NavPosition, &item.CommerceEnabled,
	)
	if err == sql.ErrNoRows {
		http.Error(response, "category not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}

	translations, err := s.loadCategoryTranslations(request.Context(), item.ID)
	if err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	if len(translations) == 0 {
		translations[defaultLang] = CategoryTranslationItem{
			Name:         item.Name,
			SEOTitle:     item.SEOTitle,
			Description:  item.Description,
			CoverContent: item.CoverContent,
			LinkURL:      item.LinkURL,
		}
	}

	trans := translations[requestedLang]
	fallbackTrans := translations[fallbackLang]
	item.Name = translation.Text(trans.Name, fallbackTrans.Name)
	item.SEOTitle = translation.Text(trans.SEOTitle, fallbackTrans.SEOTitle)
	item.Description = translation.Text(trans.Description, fallbackTrans.Description)
	item.CoverContent = translation.Text(trans.CoverContent, fallbackTrans.CoverContent)
	item.LinkURL = translation.Text(trans.LinkURL, fallbackTrans.LinkURL)
	item.IsFallback = requestedLang != fallbackLang && strings.TrimSpace(trans.Name) == "" && strings.TrimSpace(fallbackTrans.Name) != ""
	if item.IsFallback {
		item.FallbackLang = fallbackLang
	}
	item.Lang = requestedLang
	item.Translations = translations

	writeJSON(response, http.StatusOK, item)
}

func (s *Server) adminCategory(response http.ResponseWriter, request *http.Request, rawID string) {
	if request.Method != http.MethodGet && request.Method != http.MethodPut && request.Method != http.MethodPatch && request.Method != http.MethodDelete {
		methodNotAllowed(response)
		return
	}
	if !s.requireAdmin(response, request) {
		return
	}
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id < 1 {
		http.Error(response, "invalid category id", http.StatusBadRequest)
		return
	}
	if request.Method == http.MethodGet {
		s.adminCategoryDetail(response, request, id)
		return
	}
	if request.Method == http.MethodDelete {
		s.deleteCategory(response, request, id)
		return
	}
	s.saveCategory(response, request, id)
}

func (s *Server) saveCategory(response http.ResponseWriter, request *http.Request, id int64) {
	user := s.currentAdmin(request)
	siteID, err := s.resolveSiteID(request, user)
	if err != nil {
		http.Error(response, err.Error(), http.StatusForbidden)
		return
	}

	targetSiteID := siteID
	if id != 0 {
		var existingSiteID int64
		if err := s.database.QueryRowContext(request.Context(), `SELECT "site_id" FROM "gocms_category" WHERE "id" = ?`, id).Scan(&existingSiteID); err != nil {
			if err == sql.ErrNoRows {
				http.Error(response, "category not found", http.StatusNotFound)
			} else {
				http.Error(response, "database error", http.StatusInternalServerError)
			}
			return
		}
		if user != nil && !user.CanManageSite(existingSiteID) {
			http.Error(response, "无权管理该站点的栏目", http.StatusForbidden)
			return
		}
		targetSiteID = existingSiteID
	}

	var payload categoryPayload
	if err := decodeRequest(request, &payload); err != nil {
		http.Error(response, "invalid category payload", http.StatusBadRequest)
		return
	}
	if payload.CommerceEnabled != nil && !s.authorizeContentCommerce(response, request, targetSiteID) {
		return
	}
	payload.Name = strings.TrimSpace(payload.Name)
	payload.LinkURL = strings.TrimSpace(payload.LinkURL)
	if payload.Name == "" && payload.Translations != nil {
		defaultLang, _ := s.getDefaultAndFallbackLang(request.Context(), targetSiteID)
		if def, ok := payload.Translations[defaultLang]; ok && strings.TrimSpace(def.Name) != "" {
			payload.Name = strings.TrimSpace(def.Name)
			payload.SEOTitle = def.SEOTitle
			payload.Description = def.Description
			payload.CoverContent = def.CoverContent
			if def.LinkURL != "" {
				payload.LinkURL = strings.TrimSpace(def.LinkURL)
			}
		}
	}
	if payload.Name == "" {
		http.Error(response, "category name is required", http.StatusBadRequest)
		return
	}
	if payload.ParentID < 0 {
		payload.ParentID = 0
	}
	if payload.OrderID < 0 {
		payload.OrderID = 0
	}
	if payload.ModelID < 1 {
		payload.ModelID = 1
	}

	if err := s.normalizeCategoryRoutes(request.Context(), targetSiteID, id, &payload); err != nil {
		http.Error(response, err.Error(), http.StatusBadRequest)
		return
	}

	if err := s.validateCategoryParent(request.Context(), targetSiteID, id, payload.ParentID); err != nil {
		http.Error(response, err.Error(), http.StatusBadRequest)
		return
	}

	requestedLang := strings.TrimSpace(payload.Lang)
	if requestedLang == "" {
		requestedLang = strings.TrimSpace(request.URL.Query().Get("lang"))
	}
	defaultLang, _ := s.getDefaultAndFallbackLang(request.Context(), targetSiteID)
	if requestedLang == "" {
		requestedLang = defaultLang
	}

	if id == 0 {
		if err := s.nextCategoryOrder(request.Context(), siteID, payload.ParentID, &payload.OrderID); err != nil {
			commerceError(response, err)
			return
		}
	}
	transaction, err := s.database.BeginTx(request.Context(), nil)
	if err != nil {
		commerceError(response, err)
		return
	}
	defer transaction.Rollback()
	savedID := id

	if id == 0 {
		result, err := transaction.ExecContext(request.Context(), `
			INSERT INTO "gocms_category"
			("site_id", "name", "parent_id", "order_id", "list_page_size", "page_type", "route_id", "list_path", "list_file_pattern", "list_template", "cover_template", "detail_path", "detail_file_pattern", "detail_template", "seo_title", "description", "cover_content", "model_id", "link_url", "nav_position")
			VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			siteID, payload.Name, payload.ParentID, payload.OrderID, payload.ListPageSize, payload.PageType, payload.ListPath, payload.ListFilePattern, payload.ListTemplate, payload.CoverTemplate, payload.DetailPath, payload.DetailFilePattern, payload.DetailTemplate, payload.SEOTitle, payload.Description, payload.CoverContent, payload.ModelID, payload.LinkURL, payload.NavPosition)
		if err != nil {
			http.Error(response, "database error", http.StatusInternalServerError)
			return
		}
		newID, err := result.LastInsertId()
		if err != nil {
			http.Error(response, "database error", http.StatusInternalServerError)
			return
		}
		savedID = newID
		routeID := payload.RouteID
		if routeID <= 0 {
			routeID = newID
		}
		if _, err := transaction.ExecContext(request.Context(), `UPDATE "gocms_category" SET "route_id" = ? WHERE "id" = ?`, routeID, newID); err != nil {
			http.Error(response, "database error", http.StatusInternalServerError)
			return
		}
		if payload.Translations != nil && len(payload.Translations) > 0 {
			if err := s.saveCategoryTranslations(request.Context(), transaction, newID, payload.Translations); err != nil {
				commerceError(response, err)
				return
			}
		} else {
			if err := s.saveCategoryTranslations(request.Context(), transaction, newID, map[string]CategoryTranslationItem{
				requestedLang: {Name: payload.Name, SEOTitle: payload.SEOTitle, Description: payload.Description, CoverContent: payload.CoverContent, LinkURL: payload.LinkURL},
			}); err != nil {
				commerceError(response, err)
				return
			}
		}
	} else {
		if payload.Translations != nil && len(payload.Translations) > 0 {
			if err := s.saveCategoryTranslations(request.Context(), transaction, id, payload.Translations); err != nil {
				commerceError(response, err)
				return
			}
			if def, ok := payload.Translations[defaultLang]; ok && strings.TrimSpace(def.Name) != "" {
				payload.Name = def.Name
				payload.SEOTitle = def.SEOTitle
				payload.Description = def.Description
				payload.CoverContent = def.CoverContent
				if def.LinkURL != "" {
					payload.LinkURL = strings.TrimSpace(def.LinkURL)
				}
			}
		} else {
			if err := s.saveCategoryTranslations(request.Context(), transaction, id, map[string]CategoryTranslationItem{
				requestedLang: {Name: payload.Name, SEOTitle: payload.SEOTitle, Description: payload.Description, CoverContent: payload.CoverContent, LinkURL: payload.LinkURL},
			}); err != nil {
				commerceError(response, err)
				return
			}
		}

		routeID := payload.RouteID
		if routeID <= 0 {
			routeID = id
		}

		if requestedLang == defaultLang || payload.Translations != nil {
			result, err := transaction.ExecContext(request.Context(), `
				UPDATE "gocms_category" SET "name" = ?, "parent_id" = ?, "order_id" = ?, "route_id" = ?, "list_page_size" = ?, "page_type" = ?,
				"list_path" = ?, "list_file_pattern" = ?, "list_template" = ?, "cover_template" = ?, "detail_path" = ?, "detail_file_pattern" = ?, "detail_template" = ?, "seo_title" = ?, "description" = ?, "cover_content" = ?, "model_id" = ?, "link_url" = ?, "nav_position" = ? WHERE "id" = ?`,
				payload.Name, payload.ParentID, payload.OrderID, routeID, payload.ListPageSize, payload.PageType, payload.ListPath, payload.ListFilePattern, payload.ListTemplate, payload.CoverTemplate, payload.DetailPath, payload.DetailFilePattern, payload.DetailTemplate, payload.SEOTitle, payload.Description, payload.CoverContent, payload.ModelID, payload.LinkURL, payload.NavPosition, id)
			if err != nil {
				http.Error(response, "database error", http.StatusInternalServerError)
				return
			}
			affected, err := result.RowsAffected()
			if err != nil || affected == 0 {
				http.Error(response, "category not found", http.StatusNotFound)
				return
			}
		} else {
			result, err := transaction.ExecContext(request.Context(), `
				UPDATE "gocms_category" SET "parent_id" = ?, "order_id" = ?, "route_id" = ?, "list_page_size" = ?, "page_type" = ?,
				"list_path" = ?, "list_file_pattern" = ?, "list_template" = ?, "cover_template" = ?, "detail_path" = ?, "detail_file_pattern" = ?, "detail_template" = ?, "model_id" = ?, "link_url" = ?, "nav_position" = ? WHERE "id" = ?`,
				payload.ParentID, payload.OrderID, routeID, payload.ListPageSize, payload.PageType, payload.ListPath, payload.ListFilePattern, payload.ListTemplate, payload.CoverTemplate, payload.DetailPath, payload.DetailFilePattern, payload.DetailTemplate, payload.ModelID, payload.LinkURL, payload.NavPosition, id)
			if err != nil {
				http.Error(response, "database error", http.StatusInternalServerError)
				return
			}
			affected, err := result.RowsAffected()
			if err != nil || affected == 0 {
				http.Error(response, "category not found", http.StatusNotFound)
				return
			}
		}
	}
	if payload.CommerceEnabled != nil {
		if _, err := transaction.ExecContext(request.Context(), `UPDATE gocms_category SET commerce_enabled=? WHERE id=? AND site_id=?`, *payload.CommerceEnabled, savedID, targetSiteID); err != nil {
			commerceError(response, err)
			return
		}
	}
	if err := transaction.Commit(); err != nil {
		commerceError(response, err)
		return
	}
	s.respondAfterSave(response, request, 0)
}

func (s *Server) normalizeCategoryRoutes(ctx context.Context, siteID, id int64, payload *categoryPayload) error {
	var current categoryPayload
	if id > 0 {
		err := s.database.QueryRowContext(ctx, `
			SELECT "list_page_size", "page_type", "list_path", "list_file_pattern", "list_template", "cover_template", "detail_path", "detail_file_pattern", "detail_template", COALESCE("model_id", 1), COALESCE("link_url", ''), COALESCE("nav_position", 'main'), COALESCE("route_id", 0)
			FROM "gocms_category" WHERE "id" = ?`, id).
			Scan(&current.ListPageSize, &current.PageType, &current.ListPath, &current.ListFilePattern, &current.ListTemplate, &current.CoverTemplate, &current.DetailPath, &current.DetailFilePattern, &current.DetailTemplate, &current.ModelID, &current.LinkURL, &current.NavPosition, &current.RouteID)
		if err == sql.ErrNoRows {
			return fmt.Errorf("分类不存在")
		}
		if err != nil {
			return fmt.Errorf("读取分类路由失败: %w", err)
		}
		if id > 0 && current.ModelID > 0 {
			payload.ModelID = current.ModelID
		} else if payload.ModelID < 1 {
			payload.ModelID = current.ModelID
		}
		if payload.RouteID <= 0 {
			payload.RouteID = current.RouteID
		}
		if payload.ListPath == "" {
			payload.ListPath = current.ListPath
		}
		if payload.ListPageSize <= 0 {
			payload.ListPageSize = current.ListPageSize
		}
		if payload.PageType == "" {
			payload.PageType = current.PageType
		}
		if payload.ListFilePattern == "" {
			payload.ListFilePattern = current.ListFilePattern
		}
		if payload.ListTemplate == "" {
			payload.ListTemplate = current.ListTemplate
		}
		if payload.CoverTemplate == "" {
			payload.CoverTemplate = current.CoverTemplate
		}
		if payload.DetailPath == "" {
			payload.DetailPath = current.DetailPath
		}
		if payload.DetailFilePattern == "" {
			payload.DetailFilePattern = current.DetailFilePattern
		}
		if payload.DetailTemplate == "" {
			payload.DetailTemplate = current.DetailTemplate
		}
		if payload.LinkURL == "" {
			payload.LinkURL = current.LinkURL
		}
		if payload.NavPosition == "" {
			payload.NavPosition = current.NavPosition
		}
	}
	parts := strings.Split(strings.ToLower(strings.TrimSpace(payload.NavPosition)), ",")
	valid := map[string]bool{"main": true, "top": true, "footer": true, "none": true}
	hasNone := false
	out := make([]string, 0, 3)
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "none" {
			hasNone = true
		} else if valid[p] {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		if hasNone {
			out = []string{"none"}
		} else {
			out = []string{"main"}
		}
	}
	payload.NavPosition = strings.Join(out, ",")
	if payload.ListPageSize <= 0 {
		payload.ListPageSize = 14
	}
	if payload.ListPageSize > 200 {
		payload.ListPageSize = 200
	}
	var err error
	if payload.PageType, err = routing.NormalizePageType(payload.PageType); err != nil {
		return err
	}
	if payload.PageType == routing.PageTypeLink {
		if payload.ListPath == "" {
			payload.ListPath = routing.DefaultListPath()
		}
		if payload.ListFilePattern == "" {
			payload.ListFilePattern = routing.DefaultListPattern
		}
		if payload.ListTemplate == "" {
			payload.ListTemplate = templateconfig.DefaultListTemplate
		}
		if payload.DetailPath == "" {
			payload.DetailPath = routing.DefaultDetailPath
		}
		if payload.DetailFilePattern == "" {
			payload.DetailFilePattern = routing.DefaultDetailPattern
		}
		if payload.DetailTemplate == "" {
			payload.DetailTemplate = templateconfig.DefaultDetailTemplate
		}
		return nil
	}
	if payload.ListPath == "" && payload.PageType != routing.PageTypeCover {
		payload.ListPath = routing.DefaultListPath()
		if payload.ParentID > 0 {
			var parentPath string
			if err := s.database.QueryRowContext(ctx, `SELECT COALESCE("list_path", '') FROM "gocms_category" WHERE "id" = ? AND "site_id" = ?`, payload.ParentID, siteID).Scan(&parentPath); err == nil && parentPath != "" {
				payload.ListPath = parentPath
			}
		}
	}
	if payload.ListFilePattern == "" {
		payload.ListFilePattern = routing.DefaultListPattern
	}
	if payload.ListTemplate == "" {
		payload.ListTemplate = templateconfig.DefaultListTemplate
	}
	if payload.CoverTemplate == "" && payload.PageType == routing.PageTypeCover {
		payload.CoverTemplate = payload.ListTemplate
	}
	if payload.DetailPath == "" {
		if payload.ParentID > 0 {
			var parentPath string
			if err := s.database.QueryRowContext(ctx, `SELECT COALESCE("detail_path", '') FROM "gocms_category" WHERE "id" = ? AND "site_id" = ?`, payload.ParentID, siteID).Scan(&parentPath); err == nil && parentPath != "" {
				payload.DetailPath = parentPath
			}
		}
		if payload.DetailPath == "" {
			payload.DetailPath = routing.DefaultDetailPath
		}
	}
	if payload.DetailFilePattern == "" {
		payload.DetailFilePattern = routing.DefaultDetailPattern
	}
	if payload.DetailTemplate == "" {
		payload.DetailTemplate = templateconfig.DefaultDetailTemplate
	}
	if payload.PageType == routing.PageTypeCover {
		if payload.ListPath, err = routing.NormalizeOptionalDirectory(payload.ListPath); err != nil {
			return fmt.Errorf("栏目目录无效: %w", err)
		}
	} else if payload.ListPath, err = routing.NormalizeDirectory(payload.ListPath); err != nil {
		return fmt.Errorf("列表目录无效: %w", err)
	}
	if payload.PageType == routing.PageTypeCover {
		if payload.ListFilePattern == "" {
			payload.ListFilePattern = routing.DefaultCoverPattern
		}
		if payload.ListFilePattern, err = routing.NormalizeCoverFilePattern(payload.ListFilePattern); err != nil {
			return fmt.Errorf("封面文件名规则无效: %w", err)
		}
	} else if payload.ListFilePattern, err = routing.NormalizeListFilePattern(payload.ListFilePattern); err != nil {
		return fmt.Errorf("列表文件名规则无效: %w", err)
	}
	if payload.DetailPath, err = routing.NormalizeDirectory(payload.DetailPath); err != nil {
		return fmt.Errorf("详情目录无效: %w", err)
	}
	if payload.DetailFilePattern, err = routing.NormalizeDetailFilePattern(payload.DetailFilePattern); err != nil {
		return fmt.Errorf("详情文件名规则无效: %w", err)
	}
	if payload.ListTemplate, err = templateconfig.NormalizePath(payload.ListTemplate); err != nil {
		return fmt.Errorf("列表模板无效: %w", err)
	}
	if payload.DetailTemplate, err = templateconfig.NormalizePath(payload.DetailTemplate); err != nil {
		return fmt.Errorf("详情模板无效: %w", err)
	}
	if payload.CoverTemplate != "" {
		if payload.CoverTemplate, err = templateconfig.NormalizePath(payload.CoverTemplate); err != nil {
			return fmt.Errorf("封面模板无效: %w", err)
		}
	}
	if payload.PageType == routing.PageTypeCover && payload.CoverTemplate == "" {
		return fmt.Errorf("封面模板不能为空")
	}
	_, templateRoot, _, _, _ := s.siteThemePaths(ctx, siteID)
	if templateRoot == "" {
		_, templateRoot = s.themePaths()
	}
	if templateRoot != "" {
		templates := map[string]string{"详情": payload.DetailTemplate}
		if payload.PageType == routing.PageTypeCover {
			templates["封面"] = payload.CoverTemplate
		} else {
			templates["列表"] = payload.ListTemplate
		}
		for label, templatePath := range templates {
			if _, _, err := readThemeFile(templateRoot, ".html", templatePath); err != nil {
				return fmt.Errorf("%s模板不可用: %w", label, err)
			}
		}
	}
	return nil
}

func (s *Server) deleteCategory(response http.ResponseWriter, request *http.Request, id int64) {
	var catSiteID int64
	if err := s.database.QueryRowContext(request.Context(), `SELECT "site_id" FROM "gocms_category" WHERE "id" = ?`, id).Scan(&catSiteID); err != nil {
		if err == sql.ErrNoRows {
			http.Error(response, "category not found", http.StatusNotFound)
		} else {
			http.Error(response, "database error", http.StatusInternalServerError)
		}
		return
	}
	user := s.currentAdmin(request)
	if user != nil && !user.CanManageSite(catSiteID) {
		http.Error(response, "无权管理该站点的栏目", http.StatusForbidden)
		return
	}

	var children, content int64
	if err := s.database.QueryRowContext(request.Context(), `SELECT COUNT(*) FROM "gocms_category" WHERE "parent_id" = ?`, id).Scan(&children); err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	if children > 0 {
		http.Error(response, "分类下还有子分类，请先移动或删除子分类", http.StatusConflict)
		return
	}
	if err := s.database.QueryRowContext(request.Context(), `
		SELECT COUNT(*) FROM "gocms_content" WHERE "category_id" = ?`, id).Scan(&content); err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	if content > 0 {
		http.Error(response, "栏目下还有内容，请先调整内容所属栏目", http.StatusConflict)
		return
	}
	if _, err := s.database.ExecContext(request.Context(), `DELETE FROM "gocms_category" WHERE "id" = ?`, id); err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	_, _ = s.database.ExecContext(request.Context(), `DELETE FROM "`+db.CategoryTranslationTable+`" WHERE "category_id" = ?`, id)
	s.respondAfterSave(response, request, 0)
}

func (s *Server) nextCategoryOrder(ctx context.Context, siteID, parentID int64, orderID *int64) error {
	if *orderID != 0 {
		return nil
	}
	var maxOrder sql.NullInt64
	if err := s.database.QueryRowContext(ctx, `SELECT MAX("order_id") FROM "gocms_category" WHERE "site_id" = ? AND "parent_id" = ?`, siteID, parentID).Scan(&maxOrder); err != nil {
		return err
	}
	if maxOrder.Valid {
		*orderID = maxOrder.Int64 + 1
	}
	return nil
}

func (s *Server) validateCategoryParent(ctx context.Context, siteID, id, parentID int64) error {
	if id > 0 && id == parentID {
		return fmt.Errorf("分类不能设置自己为父分类")
	}
	seen := make(map[int64]bool)
	for current := parentID; current > 0; {
		if current == id {
			return fmt.Errorf("分类不能移动到自己的子分类下")
		}
		if seen[current] {
			return fmt.Errorf("分类层级存在循环引用")
		}
		seen[current] = true
		var parent, parentSiteID int64
		if err := s.database.QueryRowContext(ctx, `SELECT COALESCE("parent_id", 0), "site_id" FROM "gocms_category" WHERE "id" = ?`, current).Scan(&parent, &parentSiteID); err != nil {
			if err == sql.ErrNoRows {
				return fmt.Errorf("父分类不存在")
			}
			return fmt.Errorf("读取父分类失败: %w", err)
		}
		if siteID > 0 && parentSiteID != siteID {
			return fmt.Errorf("父分类属于其他站点，不可跨站点关联")
		}
		current = parent
	}
	return nil
}

func (s *Server) validateContentCategory(ctx context.Context, id int64) error {
	if id == 0 {
		return nil
	}
	var exists int64
	if err := s.database.QueryRowContext(ctx, `SELECT COUNT(*) FROM "gocms_category" WHERE "id" = ?`, id).Scan(&exists); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("栏目不存在")
		}
		return fmt.Errorf("读取栏目失败: %w", err)
	}
	if exists == 0 {
		return fmt.Errorf("栏目不存在")
	}
	return nil
}

func (s *Server) resolveApiKeyToken(request *http.Request) string {
	if headerValue := strings.TrimSpace(request.Header.Get("X-API-Key")); headerValue != "" {
		return headerValue
	}
	authHeader := strings.TrimSpace(request.Header.Get("Authorization"))
	if authHeader != "" {
		if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
			token := strings.TrimSpace(authHeader[7:])
			if strings.HasPrefix(token, apikey.KeyPrefix) || strings.HasPrefix(token, "gocms_live_") {
				return token
			}
		}
	}
	return ""
}

func (s *Server) adminSessionUser(request *http.Request) (*AdminUser, error) {
	cookie, err := request.Cookie("gocms_admin")
	if err != nil || cookie.Value == "" || s.database == nil {
		return nil, nil
	}
	var username string
	err = s.readDB().QueryRowContext(request.Context(), `
		SELECT "username" FROM "gocms_admin_session"
		WHERE "token" = ? AND "expires_at" > ? AND "absolute_expires_at" > ?`, cookie.Value, time.Now().Unix(), time.Now().Unix()).
		Scan(&username)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.loadAuthenticatedAdmin(request.Context(), username)
}

func (s *Server) loadAuthenticatedAdmin(ctx context.Context, username string) (*AdminUser, error) {
	user, err := s.loadAdmin(ctx, username)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return user, err
}

// authenticateRequest resolves the administrator behind either credential type.
// Authorization uses that administrator's permissions; the session flag is only
// for browser session behavior, not an additional permission requirement.
func (s *Server) authenticateRequest(request *http.Request) (*AdminUser, bool, bool) {
	user, isSession, err := s.authenticateAdminRequest(request)
	return user, user != nil && err == nil, isSession
}

// A storage failure cannot establish whether a session is valid. Keep it
// distinct from missing/revoked credentials so clients can retry without login.
func (s *Server) authenticateAdminRequest(request *http.Request) (*AdminUser, bool, error) {
	if s.database == nil {
		return nil, false, fmt.Errorf("database is unavailable")
	}
	if token := s.resolveApiKeyToken(request); token != "" {
		ident, err := apikey.Authenticate(request.Context(), s.database, token)
		if err != nil || ident == nil {
			return nil, false, err
		}
		go apikey.TouchUsage(context.Background(), s.database, ident.ApiKeyID, clientIP(request))
		user, err := s.loadAuthenticatedAdmin(request.Context(), ident.Username)
		return user, false, err
	}

	user, err := s.adminSessionUser(request)
	return user, user != nil && err == nil, err
}

func (s *Server) requireAdmin(response http.ResponseWriter, request *http.Request) bool {
	if _, ok := s.adminUsername(request); ok {
		return true
	}
	writeJSON(response, http.StatusUnauthorized, map[string]string{"error": "未登录"})
	return false
}

func (s *Server) requireAdminUser(response http.ResponseWriter, request *http.Request) (*AdminUser, bool) {
	if u, ok := request.Context().Value(contentScopeKey{}).(*AdminUser); ok && u != nil {
		return u, true
	}
	user, ok, _ := s.authenticateRequest(request)
	if !ok || user == nil {
		writeJSON(response, http.StatusUnauthorized, map[string]string{"error": "未登录或账号已停用"})
		return nil, false
	}
	return user, true
}

func (s *Server) adminUsername(request *http.Request) (string, bool) {
	if u, ok := request.Context().Value(contentScopeKey{}).(*AdminUser); ok && u != nil {
		return u.Username, true
	}
	user, ok, _ := s.authenticateRequest(request)
	if !ok || user == nil {
		return "", false
	}
	return user.Username, true
}

func (s *Server) createSession(username string) (string, error) {
	if s.database == nil {
		return "", fmt.Errorf("database is unavailable")
	}
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes)
	now := time.Now()
	expiresAt := now.Add(adminSessionIdleTimeout).Unix()
	if _, err := s.database.Exec(`
		DELETE FROM "gocms_admin_session" WHERE "expires_at" <= ?`, time.Now().Unix()); err != nil {
		return "", fmt.Errorf("clean expired sessions: %w", err)
	}
	if _, err := s.database.Exec(`
		INSERT INTO "gocms_admin_session" ("token", "username", "expires_at", "absolute_expires_at") VALUES (?, ?, ?, ?)`, token, username, expiresAt, now.Add(adminSessionAbsoluteTimeout).Unix()); err != nil {
		return "", fmt.Errorf("store admin session: %w", err)
	}
	return token, nil
}

func sessionCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: "gocms_admin", Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: maxAge}
}

func decodeRequest(request *http.Request, destination any) error {
	if strings.HasPrefix(request.Header.Get("Content-Type"), "application/json") {
		return json.NewDecoder(request.Body).Decode(destination)
	}
	if err := request.ParseForm(); err != nil {
		return err
	}
	encoded, err := json.Marshal(request.Form)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, destination)
}
