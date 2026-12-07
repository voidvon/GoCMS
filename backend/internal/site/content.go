package site

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gocms/internal/commerce"
	"gocms/internal/db"
	"gocms/internal/routing"
	"gocms/internal/translation"
)

var errContentRoute = errors.New("content route error")

// Content is the runtime content model. Historical source rows are imported
// into this shape once and are never read by the runtime afterward.
type Content struct {
	Commerce      *commerce.Product                 `json:"commerce,omitempty"`
	ID            int64                             `json:"id"`
	RouteKey      string                            `json:"route_key"`
	Category      int64                             `json:"category_id"`
	Title         string                            `json:"title"`
	Code          string                            `json:"code"`
	Summary       string                            `json:"summary"`
	Content       string                            `json:"content"`
	CoverImage    string                            `json:"cover_image"`
	PublishedAt   string                            `json:"published_at"`
	Source        string                            `json:"source"`
	SEOTitle      string                            `json:"seo_title"`
	Description   string                            `json:"description"`
	OrderID       int64                             `json:"order_id"`
	Featured      int64                             `json:"featured"`
	Visible       int64                             `json:"visible"`
	ModelID       int64                             `json:"model_id"`
	ExtraData     map[string]any                    `json:"extra_data,omitempty"`
	URL           string                            `json:"url,omitempty"`
	Lang          string                            `json:"lang,omitempty"`
	PublishStatus string                            `json:"publish_status,omitempty"`
	IsFallback    bool                              `json:"is_fallback,omitempty"`
	FallbackLang  string                            `json:"fallback_lang,omitempty"`
	Translations  map[string]ContentTranslationItem `json:"translations,omitempty"`
}

type ContentPage struct {
	Query    string    `json:"query"`
	Page     int       `json:"page"`
	PageSize int       `json:"page_size"`
	Total    int64     `json:"total"`
	Items    []Content `json:"items"`
}

type contentVisibility string

const (
	contentVisibilityAll    contentVisibility = ""
	contentVisibilityPublic contentVisibility = "1"
	contentVisibilityHidden contentVisibility = "0"
)

type contentPayload struct {
	Commerce      *commerce.Product                 `json:"commerce,omitempty"`
	Lang          string                            `json:"lang,omitempty"`
	Translations  map[string]ContentTranslationItem `json:"translations,omitempty"`
	RouteKey      *string                           `json:"route_key,omitempty"`
	Title         string                            `json:"title"`
	Code          string                            `json:"code"`
	Category      int64                             `json:"category_id"`
	Summary       string                            `json:"summary"`
	Content       string                            `json:"content"`
	CoverImage    string                            `json:"cover_image"`
	PublishedAt   string                            `json:"published_at"`
	Source        string                            `json:"source"`
	SEOTitle      string                            `json:"seo_title"`
	Description   string                            `json:"description"`
	OrderID       int64                             `json:"order_id"`
	Featured      int64                             `json:"featured"`
	Visible       int64                             `json:"visible"`
	ModelID       int64                             `json:"model_id"`
	ExtraData     map[string]any                    `json:"extra_data"`
	PublishStatus string                            `json:"publish_status,omitempty"`
}

func (s *Server) adminContent(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet && request.Method != http.MethodPost {
		methodNotAllowed(response)
		return
	}
	if !s.requireAdmin(response, request) {
		return
	}
	if request.Method == http.MethodPost {
		s.saveContent(response, request, 0)
		return
	}

	user := s.currentAdmin(request)
	siteID, err := s.resolveSiteID(request, user)
	if err != nil {
		http.Error(response, err.Error(), http.StatusForbidden)
		return
	}

	query := strings.TrimSpace(request.URL.Query().Get("q"))
	categoryID := parseIntOrZero(request.URL.Query().Get("category_id"))
	// 后台内容列表选择父级栏目时通过 include_children=1 一并筛选其下级栏目；
	// 层级关系取自 "parent_id"，与栏目名称和路径无关。
	includeChildren := boolQuery(request.URL.Query().Get("include_children"))
	lang := strings.TrimSpace(request.URL.Query().Get("lang"))
	visibility := contentVisibility(strings.TrimSpace(request.URL.Query().Get("visible")))
	page := positiveInt(request.URL.Query().Get("page"), 1)
	pageSize := positiveInt(request.URL.Query().Get("page_size"), 20)
	if pageSize > 100 {
		pageSize = 100
	}
	result, err := s.queryAdminContent(request.Context(), siteID, query, categoryID, includeChildren, lang, page, pageSize, visibility)
	if err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	writeJSON(response, http.StatusOK, result)
}

func (s *Server) populateContentURLs(ctx context.Context, page *ContentPage) error {
	if len(page.Items) == 0 {
		return nil
	}
	catIDs := make([]int64, 0, len(page.Items))
	for i := range page.Items {
		if page.Items[i].Category > 0 {
			catIDs = append(catIDs, page.Items[i].Category)
		}
	}
	routes, err := s.batchCategoryDetailRoutes(ctx, catIDs)
	if err != nil {
		return err
	}
	defaultDir, err := routing.NormalizeDirectory(routing.DefaultDetailPath)
	if err != nil {
		return err
	}
	defaultRoute := categoryDetailRoute{directory: defaultDir, pattern: routing.DefaultDetailPattern}

	for index := range page.Items {
		item := &page.Items[index]
		route := defaultRoute
		if item.Category > 0 {
			if r, ok := routes[item.Category]; ok {
				route = r
			}
		}
		page.Items[index].URL = routing.DetailURL(route.directory, routing.DetailFilename(route.pattern, item.RouteKey, item.ID))
	}
	return nil
}

func (s *Server) adminContentItem(response http.ResponseWriter, request *http.Request, rawID string) {
	if request.Method != http.MethodGet && request.Method != http.MethodPut && request.Method != http.MethodPatch && request.Method != http.MethodDelete {
		methodNotAllowed(response)
		return
	}
	if !s.requireAdmin(response, request) {
		return
	}
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id < 1 {
		http.Error(response, "invalid content id", http.StatusBadRequest)
		return
	}
	var category int64
	var contentSiteID int64
	if err := s.database.QueryRowContext(request.Context(), `SELECT "site_id", "category_id" FROM "gocms_content" WHERE "id" = ?`, id).Scan(&contentSiteID, &category); err != nil {
		http.NotFound(response, request)
		return
	}
	user := s.currentAdmin(request)
	if user == nil {
		writeJSON(response, http.StatusUnauthorized, map[string]string{"error": "未登录"})
		return
	}

	if request.Method == http.MethodGet {
		if !user.CanManageSite(contentSiteID) || !user.canManageCategory(category) {
			http.NotFound(response, request)
			return
		}
		lang := strings.TrimSpace(request.URL.Query().Get("lang"))
		item, err := s.readContent(request.Context(), id, lang, false)
		if err == sql.ErrNoRows {
			http.NotFound(response, request)
			return
		}
		if err != nil {
			http.Error(response, "database error", http.StatusInternalServerError)
			return
		}
		item.Commerce, err = s.commerce.Product(request.Context(), contentSiteID, id)
		if err != nil {
			commerceError(response, err)
			return
		}
		writeJSON(response, http.StatusOK, item)
		return
	}

	if !user.canManageCategory(category) || !user.CanManageSite(contentSiteID) {
		writeJSON(response, http.StatusForbidden, map[string]string{"error": "没有该内容的操作权限"})
		return
	}

	if request.Method == http.MethodDelete {

		result, err := s.database.ExecContext(request.Context(), `DELETE FROM "gocms_content" WHERE "id" = ?`, id)
		if err != nil {
			http.Error(response, "database error", http.StatusInternalServerError)
			return
		}
		affected, err := result.RowsAffected()
		if err != nil {
			http.Error(response, "database error", http.StatusInternalServerError)
			return
		}
		if affected == 0 {
			http.Error(response, "content not found", http.StatusNotFound)
			return
		}
		_, _ = s.database.ExecContext(request.Context(), `DELETE FROM "`+db.ContentTranslationTable+`" WHERE "content_id" = ?`, id)
		s.respondAfterSave(response, request, 0)
		return
	}
	s.saveContent(response, request, id)
}

func (s *Server) saveContent(response http.ResponseWriter, request *http.Request, id int64) {
	user, authenticated, _ := s.authenticateRequest(request)
	if !authenticated || user == nil {
		writeJSON(response, http.StatusUnauthorized, map[string]string{"error": "未登录"})
		return
	}
	siteID, err := s.resolveSiteID(request, user)
	if err != nil {
		writeJSON(response, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	var payload contentPayload
	if err := decodeRequest(request, &payload); err != nil {
		http.Error(response, "invalid content payload", http.StatusBadRequest)
		return
	}
	if payload.Commerce != nil && !s.authorizeContentCommerce(response, request, siteID) {
		return
	}
	payload.Title = strings.TrimSpace(payload.Title)
	if payload.Title == "" && payload.Translations != nil {
		defaultLang, _ := s.getDefaultAndFallbackLang(request.Context(), siteID)
		if def, ok := payload.Translations[defaultLang]; ok && strings.TrimSpace(def.Title) != "" {
			payload.Title = strings.TrimSpace(def.Title)
			payload.Summary = def.Summary
			payload.Content = def.Content
			payload.SEOTitle = def.SEOTitle
			payload.Description = def.Description
		}
	}
	if payload.Title == "" {
		http.Error(response, "content title is required", http.StatusBadRequest)
		return
	}
	var filename string
	if payload.RouteKey != nil {
		var err error
		filename, err = routing.NormalizeDetailFilename(*payload.RouteKey)
		if err != nil {
			writeJSON(response, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	if payload.OrderID < 0 {
		payload.OrderID = 0
	}
	payload.Featured = normalizeFlag(payload.Featured)
	payload.Visible = normalizeFlag(payload.Visible)
	if !user.canManageCategory(payload.Category) {
		writeJSON(response, http.StatusForbidden, map[string]string{"error": "没有目标栏目的内容权限"})
		return
	}
	targetSiteID := siteID
	if payload.Category > 0 {
		var catSiteID int64
		var catPageType string
		if err := s.database.QueryRowContext(request.Context(), `SELECT "site_id", "page_type" FROM "gocms_category" WHERE "id" = ?`, payload.Category).Scan(&catSiteID, &catPageType); err != nil {
			if err == sql.ErrNoRows {
				writeJSON(response, http.StatusBadRequest, map[string]string{"error": "所选栏目不存在"})
			} else {
				writeJSON(response, http.StatusInternalServerError, map[string]string{"error": "读取栏目失败"})
			}
			return
		}
		if catPageType == routing.PageTypeLink {
			writeJSON(response, http.StatusBadRequest, map[string]string{"error": "链接类型栏目不能发布内容"})
			return
		}
		if catSiteID != siteID {
			writeJSON(response, http.StatusBadRequest, map[string]string{"error": "所选栏目属于其他站点，不可跨站点发布"})
			return
		}
		targetSiteID = catSiteID
	}
	if !user.CanManageSite(targetSiteID) {
		writeJSON(response, http.StatusForbidden, map[string]string{"error": "没有目标站点的操作权限"})
		return
	}
	if id != 0 {
		var origSiteID int64
		var category int64
		if err := s.database.QueryRowContext(request.Context(), `SELECT "site_id", "category_id" FROM "gocms_content" WHERE "id" = ?`, id).Scan(&origSiteID, &category); err != nil {
			http.NotFound(response, request)
			return
		}
		if !user.canManageCategory(category) || !user.CanManageSite(origSiteID) {
			writeJSON(response, http.StatusForbidden, map[string]string{"error": "没有原内容的操作权限"})
			return
		}
		if origSiteID != targetSiteID {
			writeJSON(response, http.StatusBadRequest, map[string]string{"error": "不能将内容跨站点移动"})
			return
		}
	}
	if !user.HasPermissionInSite(targetSiteID, "content.review") {
		// Editing already-public material also changes the published version.
		// Require a reviewer instead of silently unpublishing existing content.
		var previousVisible int64
		if id != 0 {
			err := s.database.QueryRowContext(request.Context(), `SELECT visible FROM gocms_content WHERE id = ?`, id).Scan(&previousVisible)
			if err == sql.ErrNoRows {
				http.NotFound(response, request)
				return
			}
			if err != nil {
				http.Error(response, "database error", http.StatusInternalServerError)
				return
			}
		}
		if payload.Visible == 1 || previousVisible == 1 {
			writeJSON(response, http.StatusForbidden, map[string]string{"error": "公开内容及修改已公开内容需要审核权限，请交由有审核权限的管理员处理"})
			return
		}
	}
	payload.PublishedAt = normalizeContentDate(payload.PublishedAt)
	if err := s.validateContentCategory(request.Context(), payload.Category); err != nil {
		http.Error(response, err.Error(), http.StatusBadRequest)
		return
	}

	modelID := payload.ModelID
	if modelID == 0 {
		_ = s.database.QueryRowContext(request.Context(), `SELECT COALESCE("model_id", 1) FROM "gocms_category" WHERE "id" = ?`, payload.Category).Scan(&modelID)
		if modelID == 0 {
			modelID = 1
		}
	}
	if payload.ExtraData == nil {
		payload.ExtraData = make(map[string]any)
	}
	requestedLang := strings.TrimSpace(payload.Lang)
	if requestedLang == "" {
		requestedLang = strings.TrimSpace(request.URL.Query().Get("lang"))
	}
	defaultLang, _ := s.getDefaultAndFallbackLang(request.Context(), siteID)
	if requestedLang == "" {
		requestedLang = defaultLang
	}

	transaction, err := s.database.BeginTx(request.Context(), nil)
	if err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	defer transaction.Rollback()
	if payload.Visible == 1 && payload.PublishedAt == "" && request.URL.Query().Get("publish") == "1" {
		if id != 0 {
			err := transaction.QueryRowContext(request.Context(), `SELECT "published_at" FROM "gocms_content" WHERE "id" = ?`, id).Scan(&payload.PublishedAt)
			if err == sql.ErrNoRows {
				http.NotFound(response, request)
				return
			}
			if err != nil {
				http.Error(response, "database error", http.StatusInternalServerError)
				return
			}
		}
		if strings.TrimSpace(payload.PublishedAt) == "" {
			// Content dates are stored as local dates and times, including those used by themes.
			now := time.Now()
			offset, err := strconv.Atoi(request.URL.Query().Get("publish_utc_offset"))
			if err == nil && offset >= -14*60 && offset <= 14*60 {
				now = now.In(time.FixedZone("", offset*60))
			}
			payload.PublishedAt = now.Format(time.DateTime)
		}
	}
	galleryField, galleryURLs, err := applyCoverGallery(request.Context(), transaction, targetSiteID, modelID, &payload)
	if err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	extraBytes, _ := json.Marshal(payload.ExtraData)
	extraDataStr := string(extraBytes)
	updatedAt := time.Now().UTC().Format(time.RFC3339)

	if id == 0 {
		result, err := transaction.ExecContext(request.Context(), `
			INSERT INTO "gocms_content"
			("site_id", "category_id", "route_key", "title", "code", "summary", "body", "cover_image", "published_at", "source", "seo_title", "description", "sort_order", "featured", "visible", "model_id", "extra_data", "updated_at")
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			targetSiteID, payload.Category, filename, payload.Title, payload.Code, payload.Summary, payload.Content, payload.CoverImage,
			payload.PublishedAt, payload.Source, payload.SEOTitle, payload.Description, payload.OrderID, payload.Featured, payload.Visible,
			modelID, extraDataStr, updatedAt)
		if err != nil {
			http.Error(response, "database error", http.StatusInternalServerError)
			return
		}
		newID, err := result.LastInsertId()
		if err != nil {
			http.Error(response, "database error", http.StatusInternalServerError)
			return
		}
		if payload.Translations != nil && len(payload.Translations) > 0 {
			_ = s.saveContentTranslations(request.Context(), transaction, newID, payload.Translations)
		} else {
			transFields := s.getTranslatableFieldNames(request.Context(), transaction, modelID)
			transExtra := make(map[string]any)
			for k, v := range payload.ExtraData {
				if transFields[k] {
					transExtra[k] = v
				}
			}
			_ = s.saveContentTranslations(request.Context(), transaction, newID, map[string]ContentTranslationItem{
				requestedLang: {
					Title:         payload.Title,
					Summary:       payload.Summary,
					Content:       payload.Content,
					SEOTitle:      payload.SEOTitle,
					Description:   payload.Description,
					ExtraData:     transExtra,
					PublishStatus: payload.PublishStatus,
				},
			})
		}
		id = newID
	} else {
		if payload.Translations != nil && len(payload.Translations) > 0 {
			_ = s.saveContentTranslations(request.Context(), transaction, id, payload.Translations)
			if def, ok := payload.Translations[defaultLang]; ok && strings.TrimSpace(def.Title) != "" {
				payload.Title = def.Title
				payload.Summary = def.Summary
				payload.Content = def.Content
				payload.SEOTitle = def.SEOTitle
				payload.Description = def.Description
			}
		} else {
			transFields := s.getTranslatableFieldNames(request.Context(), transaction, modelID)
			transExtra := make(map[string]any)
			for k, v := range payload.ExtraData {
				if transFields[k] {
					transExtra[k] = v
				}
			}
			_ = s.saveContentTranslations(request.Context(), transaction, id, map[string]ContentTranslationItem{
				requestedLang: {
					Title:         payload.Title,
					Summary:       payload.Summary,
					Content:       payload.Content,
					SEOTitle:      payload.SEOTitle,
					Description:   payload.Description,
					ExtraData:     transExtra,
					PublishStatus: payload.PublishStatus,
				},
			})
		}

		if requestedLang == defaultLang || payload.Translations != nil {
			result, err := transaction.ExecContext(request.Context(), `
				UPDATE "gocms_content" SET "site_id" = ?, "category_id" = ?,
				"route_key" = CASE WHEN ? THEN ? ELSE "route_key" END,
				"title" = ?, "code" = ?, "summary" = ?, "body" = ?,
				"cover_image" = ?, "published_at" = ?, "source" = ?, "seo_title" = ?, "description" = ?,
				"sort_order" = ?, "featured" = ?, "visible" = ?, "model_id" = ?, "extra_data" = ?, "updated_at" = ? WHERE "id" = ?`,
				targetSiteID, payload.Category, payload.RouteKey != nil, filename, payload.Title, payload.Code, payload.Summary, payload.Content, payload.CoverImage,
				payload.PublishedAt, payload.Source, payload.SEOTitle, payload.Description, payload.OrderID, payload.Featured, payload.Visible,
				modelID, extraDataStr, updatedAt, id)
			if err != nil {
				http.Error(response, "database error", http.StatusInternalServerError)
				return
			}
			affected, err := result.RowsAffected()
			if err != nil || affected == 0 {
				http.Error(response, "content not found", http.StatusNotFound)
				return
			}
		} else {
			result, err := transaction.ExecContext(request.Context(), `
				UPDATE "gocms_content" SET "site_id" = ?, "category_id" = ?,
				"route_key" = CASE WHEN ? THEN ? ELSE "route_key" END,
				"code" = ?,
				"cover_image" = ?, "published_at" = ?, "source" = ?,
				"sort_order" = ?, "featured" = ?, "visible" = ?, "model_id" = ?, "extra_data" = ?, "updated_at" = ? WHERE "id" = ?`,
				targetSiteID, payload.Category, payload.RouteKey != nil, filename, payload.Code, payload.CoverImage,
				payload.PublishedAt, payload.Source, payload.OrderID, payload.Featured, payload.Visible,
				modelID, extraDataStr, updatedAt, id)
			if err != nil {
				http.Error(response, "database error", http.StatusInternalServerError)
				return
			}
			affected, err := result.RowsAffected()
			if err != nil || affected == 0 {
				http.Error(response, "content not found", http.StatusNotFound)
				return
			}
		}
	}
	if err := syncContentMediaRefs(request.Context(), transaction, id, payload.Content, payload.CoverImage, galleryField, galleryURLs); err != nil {
		http.Error(response, "media reference error", http.StatusInternalServerError)
		return
	}
	if payload.Commerce != nil {
		if err := s.commerce.SaveProduct(request.Context(), transaction, targetSiteID, id, *payload.Commerce); err != nil {
			contentCommerceError(response, err)
			return
		}
	}
	if err := transaction.Commit(); err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	s.respondAfterSave(response, request, id)
}

func normalizeFlag(value int64) int64 {
	if value == 1 {
		return 1
	}
	return 0
}

func normalizeContentDate(value string) string {
	value = strings.TrimSpace(value)
	if len(value) == len("2006-01-02T15:04") && strings.Contains(value, "T") {
		return strings.Replace(value, "T", " ", 1) + ":00"
	}
	return value
}

const publicContentColumns = `"id", COALESCE("route_key", ''), COALESCE("category_id", 0), COALESCE("title", ''),
	COALESCE("code", ''), COALESCE("summary", ''), COALESCE("body", ''), COALESCE("cover_image", ''),
	COALESCE("published_at", ''), COALESCE("source", ''), COALESCE("seo_title", ''), COALESCE("description", ''),
	COALESCE("sort_order", 0), COALESCE("featured", 0), COALESCE("visible", 0),
	COALESCE("model_id", 1), COALESCE("extra_data", '{}')`

const publicContentListColumns = `"id", COALESCE("route_key", ''), COALESCE("category_id", 0), COALESCE("title", ''),
	COALESCE("code", ''), COALESCE("summary", ''), COALESCE("cover_image", ''),
	COALESCE("published_at", ''), COALESCE("source", ''),
	COALESCE("sort_order", 0), COALESCE("featured", 0), COALESCE("visible", 0),
	COALESCE("model_id", 1)`

func (s *Server) queryContent(ctx context.Context, siteID int64, query string, categoryID int64, includeChildren bool, lang string, page, pageSize int, visibleOnly bool) (ContentPage, error) {
	defaultLang, fallbackLang := s.getDefaultAndFallbackLang(ctx, siteID)
	if lang == "" {
		lang = defaultLang
	}

	var items []Content
	var total int64
	if visibleOnly {
		var err error
		items, total, err = s.queryPublicContentMaterialized(ctx, siteID, query, categoryID, includeChildren, lang, page, pageSize)
		if err != nil {
			return ContentPage{}, err
		}
		if len(items) > 0 {
			ids := make([]int64, len(items))
			for i := range items {
				ids[i] = items[i].ID
			}
			allTrans, _ := s.loadPublicContentSummaryTranslationsForIDs(ctx, ids)
			for i := range items {
				applyPublicContentSummaryTranslation(&items[i], allTrans[items[i].ID], lang, defaultLang, fallbackLang)
			}
		}
		return ContentPage{Query: query, Page: page, PageSize: pageSize, Total: total, Items: items}, nil
	} else {
		rows, count, err := s.queryContentRows(ctx, siteID, query, categoryID, includeChildren, lang, page, pageSize, contentVisibilityAll, true, publicContentColumns)
		if err != nil {
			return ContentPage{}, err
		}
		defer rows.Close()
		total = count
		items = make([]Content, 0, pageSize)
		for rows.Next() {
			item, err := scanContent(rows)
			if err != nil {
				return ContentPage{}, err
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return ContentPage{}, err
		}
		if err := rows.Close(); err != nil {
			return ContentPage{}, err
		}
	}

	if len(items) > 0 {
		ids := make([]int64, len(items))
		modelIDs := make([]int64, 0, 4)
		seenModels := make(map[int64]bool, 4)
		for i := range items {
			ids[i] = items[i].ID
			mid := items[i].ModelID
			if !seenModels[mid] {
				seenModels[mid] = true
				modelIDs = append(modelIDs, mid)
			}
		}
		allTrans, _ := s.loadContentTranslationsForIDs(ctx, ids)
		fieldsByModel := s.batchTranslatableFields(ctx, modelIDs)
		for i := range items {
			s.applyContentTranslationWithFields(&items[i], allTrans[items[i].ID], lang, defaultLang, fallbackLang, fieldsByModel[items[i].ModelID])
		}
	}
	return ContentPage{Query: query, Page: page, PageSize: pageSize, Total: total, Items: items}, nil
}

// queryPublicContentMaterialized executes a single-pass ID + window-count scan
// (avoiding duplicate LIKE scans and avoiding sorting large body columns) and
// then materializes only the page's matched rows by primary key.
func (s *Server) queryPublicContentMaterialized(ctx context.Context, siteID int64, query string, categoryID int64, includeChildren bool, lang string, page, pageSize int) ([]Content, int64, error) {
	where := `c."visible" = 1` + contentScopeSQL(ctx)
	var filterArgs []any
	if siteID > 0 {
		where += ` AND c."site_id" = ?`
		filterArgs = append(filterArgs, siteID)
	}
	if categoryID > 0 {
		if includeChildren {
			where += ` AND c."category_id" IN (
				WITH RECURSIVE "subtree"("id") AS (
					SELECT "id" FROM "gocms_category" WHERE "id" = ?
					UNION
					SELECT sub."id" FROM "gocms_category" sub JOIN "subtree" st ON sub."parent_id" = st."id"
				)
				SELECT "id" FROM "subtree")`
			filterArgs = append(filterArgs, categoryID)
		} else {
			where += ` AND c."category_id" = ?`
			filterArgs = append(filterArgs, categoryID)
		}
	}

	offset := (page - 1) * pageSize
	var ids []int64
	var total int64

	if query == "" {
		if err := s.readDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM "gocms_content" c WHERE `+where, filterArgs...).Scan(&total); err != nil {
			return nil, 0, err
		}
		if total == 0 || int64(offset) >= total {
			return []Content{}, total, nil
		}
		pageArgs := make([]any, 0, len(filterArgs)+2)
		pageArgs = append(pageArgs, filterArgs...)
		pageArgs = append(pageArgs, pageSize, offset)
		rows, err := s.readDB().QueryContext(ctx, `SELECT c."id" FROM "gocms_content" c WHERE `+where+` ORDER BY c."sort_order" ASC, c."id" DESC LIMIT ? OFFSET ?`, pageArgs...)
		if err != nil {
			return nil, 0, err
		}
		ids = make([]int64, 0, pageSize)
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, 0, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, 0, err
		}
		rows.Close()
	} else {
		pattern := "%" + query + "%"
		searchWhere := where + ` AND (c."title" LIKE ? OR c."summary" LIKE ? OR c."body" LIKE ? OR c."code" LIKE ?` +
			` OR tr."title" LIKE ? OR tr."summary" LIKE ? OR tr."body" LIKE ?)`
		titleExpr := `COALESCE(NULLIF(tr."title", ''), c."title")`
		summaryExpr := `COALESCE(NULLIF(tr."summary", ''), c."summary")`
		orderBy := `CASE` +
			` WHEN LOWER(` + titleExpr + `) = LOWER(?) THEN 60` +
			` WHEN LOWER(` + titleExpr + `) LIKE LOWER(?) THEN 50` +
			` WHEN LOWER(` + titleExpr + `) LIKE LOWER(?) THEN 40` +
			` WHEN LOWER(c."code") LIKE LOWER(?) THEN 30` +
			` WHEN LOWER(` + summaryExpr + `) LIKE LOWER(?) THEN 20` +
			` ELSE 10 END DESC,` +
			` INSTR(LOWER(` + titleExpr + `), LOWER(?)) ASC, c."sort_order" ASC, c."id" DESC`

		args := make([]any, 0, 1+len(filterArgs)+7+6+2)
		args = append(args, lang)
		args = append(args, filterArgs...)
		args = append(args, pattern, pattern, pattern, pattern, pattern, pattern, pattern)
		args = append(args, query, query+"%", pattern, pattern, pattern, query)
		args = append(args, pageSize, offset)

		stmt := `SELECT c."id", COUNT(*) OVER() FROM "gocms_content" c` +
			` LEFT JOIN "` + db.ContentTranslationTable + `" tr ON tr."content_id" = c."id" AND tr."lang" = ?` +
			` WHERE ` + searchWhere + ` ORDER BY ` + orderBy + ` LIMIT ? OFFSET ?`
		rows, err := s.readDB().QueryContext(ctx, stmt, args...)
		if err != nil {
			return nil, 0, err
		}
		ids = make([]int64, 0, pageSize)
		for rows.Next() {
			var id, winTotal int64
			if err := rows.Scan(&id, &winTotal); err != nil {
				rows.Close()
				return nil, 0, err
			}
			ids = append(ids, id)
			total = winTotal
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, 0, err
		}
		rows.Close()

		if len(ids) == 0 && page > 1 {
			countArgs := make([]any, 0, 1+len(filterArgs)+7)
			countArgs = append(countArgs, lang)
			countArgs = append(countArgs, filterArgs...)
			countArgs = append(countArgs, pattern, pattern, pattern, pattern, pattern, pattern, pattern)
			countStmt := `SELECT COUNT(*) FROM "gocms_content" c` +
				` LEFT JOIN "` + db.ContentTranslationTable + `" tr ON tr."content_id" = c."id" AND tr."lang" = ?` +
				` WHERE ` + searchWhere
			if err := s.readDB().QueryRowContext(ctx, countStmt, countArgs...).Scan(&total); err != nil {
				return nil, 0, err
			}
			return []Content{}, total, nil
		}
	}

	if len(ids) == 0 {
		return []Content{}, total, nil
	}

	placeholders := make([]string, len(ids))
	idArgs := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		idArgs[i] = id
	}
	matRows, err := s.readDB().QueryContext(ctx, `SELECT `+publicContentListColumns+` FROM "gocms_content" WHERE "id" IN (`+strings.Join(placeholders, ",")+`)`, idArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer matRows.Close()

	byID := make(map[int64]Content, len(ids))
	for matRows.Next() {
		item, err := scanPublicContentSummary(matRows)
		if err != nil {
			return nil, 0, err
		}
		byID[item.ID] = item
	}
	if err := matRows.Err(); err != nil {
		return nil, 0, err
	}

	ordered := make([]Content, 0, len(ids))
	for _, id := range ids {
		if item, ok := byID[id]; ok {
			ordered = append(ordered, item)
		}
	}
	return ordered, total, nil
}

// queryContentRows shares filtering, permissions and pagination between admin
// and public queries. Public ordering uses sort_order and ranks keyword matches.
func (s *Server) queryContentRows(ctx context.Context, siteID int64, query string, categoryID int64, includeChildren bool, lang string, page, pageSize int, visibility contentVisibility, publicOrder bool, columns string) (*sql.Rows, int64, error) {
	where := "1=1" + contentScopeSQL(ctx)
	var args []any
	if siteID > 0 {
		where += ` AND "site_id" = ?`
		args = append(args, siteID)
	}
	switch visibility {
	case contentVisibilityPublic:
		where += ` AND "visible" = 1`
	case contentVisibilityHidden:
		where += ` AND "visible" = 0`
	}
	if categoryID > 0 {
		if includeChildren {
			// 递归展开所选栏目及其全部下级栏目，父级筛选因此覆盖子栏目内容。
			// 层级关系取自 "parent_id"，不依赖栏目名称或路径。
			where += ` AND "category_id" IN (
				WITH RECURSIVE "subtree"("id") AS (
					SELECT "id" FROM "gocms_category" WHERE "id" = ?
					UNION
					SELECT c."id" FROM "gocms_category" c JOIN "subtree" s ON c."parent_id" = s."id"
				)
				SELECT "id" FROM "subtree")`
			args = append(args, categoryID)
		} else {
			where += ` AND "category_id" = ?`
			args = append(args, categoryID)
		}
	}
	if query != "" {
		// Match the base language plus the translations of the requested language
		// only, so searching in one language never returns content that merely has
		// a matching translation elsewhere.
		where += ` AND ("title" LIKE ? OR "summary" LIKE ? OR "body" LIKE ? OR "code" LIKE ?` +
			` OR EXISTS (SELECT 1 FROM "` + db.ContentTranslationTable + `" t` +
			` WHERE t."content_id" = "gocms_content"."id" AND t."lang" = ?` +
			` AND (t."title" LIKE ? OR t."summary" LIKE ? OR t."body" LIKE ?)))`
		pattern := "%" + query + "%"
		args = append(args, pattern, pattern, pattern, pattern, lang, pattern, pattern, pattern)
	}
	var total int64
	if err := s.readDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM "gocms_content" WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	// 搜索时按相关性排序，译文（当前语言）与基准字段同等参与，因为页面展示的就是译文。
	// 译文列用子查询重命名，避免与基准表的同名列冲突。
	from := `"gocms_content"`
	orderBy := `"id" DESC`
	if publicOrder {
		orderBy = `"sort_order" ASC, ` + orderBy
	}
	joinArgs := []any{}
	orderArgs := []any{}
	if publicOrder && query != "" {
		title := `COALESCE(NULLIF(tr."t_title", ''), "gocms_content"."title")`
		summary := `COALESCE(NULLIF(tr."t_summary", ''), "gocms_content"."summary")`
		from += ` LEFT JOIN (SELECT "content_id" AS "cid", "title" AS "t_title", "summary" AS "t_summary"` +
			` FROM "` + db.ContentTranslationTable + `" WHERE "lang" = ?) tr` +
			` ON tr."cid" = "gocms_content"."id"`
		orderBy = `CASE` +
			` WHEN LOWER(` + title + `) = LOWER(?) THEN 60` +
			` WHEN LOWER(` + title + `) LIKE LOWER(?) THEN 50` +
			` WHEN LOWER(` + title + `) LIKE LOWER(?) THEN 40` +
			` WHEN LOWER("code") LIKE LOWER(?) THEN 30` +
			` WHEN LOWER(` + summary + `) LIKE LOWER(?) THEN 20` +
			` ELSE 10 END DESC,` +
			` INSTR(LOWER(` + title + `), LOWER(?)) ASC, ` + orderBy
		pattern := "%" + query + "%"
		joinArgs = append(joinArgs, lang)
		orderArgs = append(orderArgs, query, query+"%", pattern, pattern, pattern, query)
	}

	// 占位符顺序必须与语句文本一致：JOIN → WHERE → ORDER BY → LIMIT/OFFSET。
	selectArgs := make([]any, 0, len(joinArgs)+len(args)+len(orderArgs)+2)
	selectArgs = append(selectArgs, joinArgs...)
	selectArgs = append(selectArgs, args...)
	selectArgs = append(selectArgs, orderArgs...)
	selectArgs = append(selectArgs, pageSize, (page-1)*pageSize)
	statement := `SELECT ` + columns + `
		FROM ` + from + ` WHERE ` + where + ` ORDER BY ` + orderBy + ` LIMIT ? OFFSET ?`
	rows, err := s.readDB().QueryContext(ctx, statement, selectArgs...)
	return rows, total, err
}

func (s *Server) applyContentTranslation(ctx context.Context, item *Content, translations map[string]ContentTranslationItem, lang, defaultLang, fallbackLang string) {
	transFields := s.getTranslatableFieldNames(ctx, nil, item.ModelID)
	s.applyContentTranslationWithFields(item, translations, lang, defaultLang, fallbackLang, transFields)
}

func (s *Server) applyContentTranslationWithFields(item *Content, translations map[string]ContentTranslationItem, lang, defaultLang, fallbackLang string, transFields map[string]bool) {
	if translations == nil {
		translations = make(map[string]ContentTranslationItem)
	}
	if len(translations) == 0 {
		translations[defaultLang] = ContentTranslationItem{
			Title:         item.Title,
			Summary:       item.Summary,
			Content:       item.Content,
			SEOTitle:      item.SEOTitle,
			Description:   item.Description,
			ExtraData:     translation.ExtraData(nil, item.ExtraData, nil, transFields),
			PublishStatus: "published",
		}
	}

	trans := translations[lang]
	fallbackTrans := translations[fallbackLang]

	item.Title = translation.Text(trans.Title, fallbackTrans.Title)
	item.Summary = translation.Text(trans.Summary, fallbackTrans.Summary)
	item.Content = translation.Text(trans.Content, fallbackTrans.Content)
	item.SEOTitle = translation.Text(trans.SEOTitle, fallbackTrans.SEOTitle)
	item.Description = translation.Text(trans.Description, fallbackTrans.Description)
	item.IsFallback = lang != fallbackLang && strings.TrimSpace(trans.Title) == "" && strings.TrimSpace(fallbackTrans.Title) != ""
	item.FallbackLang = ""
	if item.IsFallback {
		item.FallbackLang = fallbackLang
	}

	if trans.PublishStatus != "" {
		item.PublishStatus = trans.PublishStatus
	} else if fallbackTrans.PublishStatus != "" {
		item.PublishStatus = fallbackTrans.PublishStatus
	} else {
		item.PublishStatus = "published"
	}

	item.ExtraData = translation.ExtraData(item.ExtraData, trans.ExtraData, fallbackTrans.ExtraData, transFields)

	item.Lang = lang
	item.Translations = translations
}

type contentScanner interface {
	Scan(...any) error
}

func applyPublicContentSummaryTranslation(item *Content, translations map[string]publicContentSummaryTranslation, lang, defaultLang, fallbackLang string) {
	if len(translations) == 0 {
		translations = map[string]publicContentSummaryTranslation{
			defaultLang: {
				title:         item.Title,
				summary:       item.Summary,
				publishStatus: "published",
			},
		}
	}
	trans := translations[lang]
	fallbackTrans := translations[fallbackLang]

	item.Title = translation.Text(trans.title, fallbackTrans.title)
	item.Summary = translation.Text(trans.summary, fallbackTrans.summary)
	item.Content = ""
	item.SEOTitle = ""
	item.Description = ""
	item.ExtraData = nil
	item.Translations = nil
	item.IsFallback = lang != fallbackLang && strings.TrimSpace(trans.title) == "" && strings.TrimSpace(fallbackTrans.title) != ""
	item.FallbackLang = ""
	if item.IsFallback {
		item.FallbackLang = fallbackLang
	}
	if trans.publishStatus != "" {
		item.PublishStatus = trans.publishStatus
	} else if fallbackTrans.publishStatus != "" {
		item.PublishStatus = fallbackTrans.publishStatus
	} else {
		item.PublishStatus = "published"
	}
	item.Lang = lang
}

func scanPublicContentSummary(scanner contentScanner) (Content, error) {
	var item Content
	err := scanner.Scan(
		&item.ID, &item.RouteKey, &item.Category, &item.Title, &item.Code, &item.Summary,
		&item.CoverImage, &item.PublishedAt, &item.Source,
		&item.OrderID, &item.Featured, &item.Visible, &item.ModelID,
	)
	return item, err
}

func scanContent(scanner contentScanner) (Content, error) {
	var item Content
	var extraJSON string
	err := scanner.Scan(
		&item.ID, &item.RouteKey, &item.Category, &item.Title, &item.Code, &item.Summary,
		&item.Content, &item.CoverImage, &item.PublishedAt, &item.Source, &item.SEOTitle,
		&item.Description, &item.OrderID, &item.Featured, &item.Visible,
		&item.ModelID, &extraJSON,
	)
	if err == nil {
		item.ExtraData = make(map[string]any)
		if strings.TrimSpace(extraJSON) != "" {
			_ = json.Unmarshal([]byte(extraJSON), &item.ExtraData)
		}
	}
	return item, err
}

func (s *Server) readContent(ctx context.Context, id int64, lang string, visibleOnly bool) (Content, error) {
	var siteID int64
	if err := s.readDB().QueryRowContext(ctx, `SELECT "site_id" FROM "gocms_content" WHERE "id" = ?`, id).Scan(&siteID); err != nil {
		return Content{}, err
	}
	defaultLang, fallbackLang := s.getDefaultAndFallbackLang(ctx, siteID)
	if lang == "" {
		lang = defaultLang
	}
	where := `"id" = ?` + contentScopeSQL(ctx)
	if visibleOnly {
		where += ` AND "visible" = 1`
	}
	row := s.readDB().QueryRowContext(ctx, `
		SELECT "id", COALESCE("route_key", ''), COALESCE("category_id", 0), COALESCE("title", ''),
		       COALESCE("code", ''), COALESCE("summary", ''), COALESCE("body", ''), COALESCE("cover_image", ''),
		       COALESCE("published_at", ''), COALESCE("source", ''), COALESCE("seo_title", ''), COALESCE("description", ''),
		       COALESCE("sort_order", 0), COALESCE("featured", 0), COALESCE("visible", 0),
		       COALESCE("model_id", 1), COALESCE("extra_data", '{}')
		FROM "gocms_content" WHERE `+where, id)
	item, err := scanContent(row)
	if err != nil {
		return Content{}, err
	}
	trans, _ := s.loadContentTranslations(ctx, item.ID)
	s.applyContentTranslation(ctx, &item, trans, lang, defaultLang, fallbackLang)
	return item, nil
}

func (s *Server) contentJSON(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(response)
		return
	}
	siteID, err := s.resolvePublicSiteID(request)
	if err != nil {
		http.Error(response, err.Error(), http.StatusForbidden)
		return
	}
	query := strings.TrimSpace(request.URL.Query().Get("q"))
	lang := strings.TrimSpace(request.URL.Query().Get("lang"))
	page := positiveInt(request.URL.Query().Get("page"), 1)
	pageSize := min(positiveInt(request.URL.Query().Get("page_size"), 20), maxPublicContentPageSize)
	ctx := request.Context()

	if err := s.serveCachedPublicJSON(response, ctx, siteID, "content", lang, query, page, pageSize, func() (ContentPage, error) {
		return s.queryContent(ctx, siteID, query, 0, false, lang, page, pageSize, true)
	}); err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
	}
}

func (s *Server) contentJSONItem(response http.ResponseWriter, request *http.Request, rawID string) {
	if request.Method != http.MethodGet {
		methodNotAllowed(response)
		return
	}
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id < 1 {
		http.Error(response, "invalid content id", http.StatusBadRequest)
		return
	}
	siteID, err := s.resolvePublicSiteID(request)
	if err != nil {
		http.Error(response, err.Error(), http.StatusForbidden)
		return
	}
	var contentSiteID int64
	if err := s.readDB().QueryRowContext(request.Context(), `SELECT "site_id" FROM "gocms_content" WHERE "id" = ?`, id).Scan(&contentSiteID); err != nil {
		if err == sql.ErrNoRows {
			http.NotFound(response, request)
		} else {
			http.Error(response, "database error", http.StatusInternalServerError)
		}
		return
	}
	if siteID > 0 && contentSiteID != siteID {
		http.NotFound(response, request)
		return
	}
	lang := strings.TrimSpace(request.URL.Query().Get("lang"))
	item, err := s.readContent(request.Context(), id, lang, true)
	if err == sql.ErrNoRows {
		http.NotFound(response, request)
		return
	}
	if err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	writeJSON(response, http.StatusOK, item)
}

func (s *Server) contentDetailURL(ctx context.Context, categoryID int64, filename string, contentID int64) (string, error) {
	directory := routing.DefaultDetailPath
	pattern := routing.DefaultDetailPattern
	if categoryID > 0 {
		var storedDirectory, storedPattern string
		err := s.readDB().QueryRowContext(ctx, `
			SELECT COALESCE("detail_path", ''), COALESCE("detail_file_pattern", '')
			FROM "gocms_category" WHERE "id" = ?`, categoryID).Scan(&storedDirectory, &storedPattern)
		if err != nil && err != sql.ErrNoRows {
			return "", err
		}
		if storedDirectory != "" {
			directory = storedDirectory
		}
		if storedPattern != "" {
			pattern = storedPattern
		}
	}
	directory, err := routing.NormalizeDirectory(directory)
	if err != nil {
		return "", err
	}
	return routing.DetailURL(directory, routing.DetailFilename(pattern, filename, contentID)), nil
}
