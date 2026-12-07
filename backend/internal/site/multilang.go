package site

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"gocms/internal/db"
)

type ContentTranslationItem struct {
	Title         string         `json:"title"`
	Summary       string         `json:"summary"`
	Content       string         `json:"content"`
	SEOTitle      string         `json:"seo_title"`
	Description   string         `json:"description"`
	ExtraData     map[string]any `json:"extra_data,omitempty"`
	PublishStatus string         `json:"publish_status,omitempty"`
}

type CategoryTranslationItem struct {
	Name         string `json:"name"`
	SEOTitle     string `json:"seo_title"`
	Description  string `json:"description"`
	CoverContent string `json:"cover_content"`
	LinkURL      string `json:"link_url,omitempty"`
}

type dbQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Server) getTranslatableFieldNames(ctx context.Context, queryer dbQueryer, modelID int64) map[string]bool {
	if queryer == nil {
		queryer = s.readDB()
	}
	result := map[string]bool{
		"title":       true,
		"summary":     true,
		"body":        true,
		"seo_title":   true,
		"description": true,
	}

	var tableID int64
	_ = queryer.QueryRowContext(ctx, `SELECT "table_id" FROM "`+db.ModelTable+`" WHERE "id" = ?`, modelID).Scan(&tableID)
	if tableID < 1 {
		return result
	}

	rows, err := queryer.QueryContext(ctx, `
		SELECT "field_name", "is_translatable"
		FROM "`+db.ModelFieldTable+`"
		WHERE "table_id" = ?`, tableID)
	if err != nil {
		return result
	}
	defer rows.Close()

	for rows.Next() {
		var name string
		var isTrans int
		if err := rows.Scan(&name, &isTrans); err == nil && isTrans == 1 {
			result[name] = true
		}
	}
	return result
}

func (s *Server) loadCategoryTranslations(ctx context.Context, categoryID int64) (map[string]CategoryTranslationItem, error) {
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT "lang", "name", "seo_title", "description", "cover_content", COALESCE("link_url", '')
		FROM "`+db.CategoryTranslationTable+`"
		WHERE "category_id" = ?`, categoryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	translations := make(map[string]CategoryTranslationItem)
	for rows.Next() {
		var lang, name, seoTitle, desc, cover, linkURL string
		if err := rows.Scan(&lang, &name, &seoTitle, &desc, &cover, &linkURL); err == nil {
			translations[lang] = CategoryTranslationItem{
				Name:         name,
				SEOTitle:     seoTitle,
				Description:  desc,
				CoverContent: cover,
				LinkURL:      linkURL,
			}
		}
	}
	return translations, rows.Err()
}

type categoryListTranslation struct {
	name    string
	linkURL string
}

// loadSiteCategoryListTranslations loads only lightweight display fields (name
// and link_url) scoped to siteID, avoiding reading cover_content/SEO blobs on
// category tree and selector endpoints.
func (s *Server) loadSiteCategoryListTranslations(ctx context.Context, siteID int64) (map[int64]map[string]categoryListTranslation, error) {
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT ct."category_id", ct."lang", ct."name", COALESCE(ct."link_url", '')
		FROM "`+db.CategoryTranslationTable+`" ct
		INNER JOIN "gocms_category" c ON c."id" = ct."category_id"
		WHERE c."site_id" = ?`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[int64]map[string]categoryListTranslation)
	for rows.Next() {
		var catID int64
		var lang, name, linkURL string
		if err := rows.Scan(&catID, &lang, &name, &linkURL); err == nil {
			if result[catID] == nil {
				result[catID] = make(map[string]categoryListTranslation)
			}
			result[catID][lang] = categoryListTranslation{
				name:    name,
				linkURL: linkURL,
			}
		}
	}
	return result, rows.Err()
}

type publicContentSummaryTranslation struct {
	title         string
	summary       string
	publishStatus string
}

// loadPublicContentSummaryTranslationsForIDs loads only lightweight list/search
// translation fields (title, summary, publish_status), skipping full HTML body
// and extra_data blobs.
func (s *Server) loadPublicContentSummaryTranslationsForIDs(ctx context.Context, contentIDs []int64) (map[int64]map[string]publicContentSummaryTranslation, error) {
	result := make(map[int64]map[string]publicContentSummaryTranslation, len(contentIDs))
	if len(contentIDs) == 0 {
		return result, nil
	}

	placeholders := make([]string, len(contentIDs))
	args := make([]any, len(contentIDs))
	for i, id := range contentIDs {
		placeholders[i] = "?"
		args[i] = id
	}

	rows, err := s.readDB().QueryContext(ctx, `
		SELECT "content_id", "lang", "title", "summary", COALESCE("publish_status", 'published')
		FROM "`+db.ContentTranslationTable+`"
		WHERE "content_id" IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var cid int64
		var lang, title, summary, status string
		if err := rows.Scan(&cid, &lang, &title, &summary, &status); err == nil {
			if result[cid] == nil {
				result[cid] = make(map[string]publicContentSummaryTranslation)
			}
			result[cid][lang] = publicContentSummaryTranslation{
				title:         title,
				summary:       summary,
				publishStatus: status,
			}
		}
	}
	return result, rows.Err()
}

func (s *Server) loadContentTranslationsForIDs(ctx context.Context, contentIDs []int64) (map[int64]map[string]ContentTranslationItem, error) {
	result := make(map[int64]map[string]ContentTranslationItem)
	if len(contentIDs) == 0 {
		return result, nil
	}

	placeholders := make([]string, len(contentIDs))
	args := make([]any, len(contentIDs))
	for i, id := range contentIDs {
		placeholders[i] = "?"
		args[i] = id
	}

	rows, err := s.readDB().QueryContext(ctx, `
		SELECT "content_id", "lang", "title", "summary", "body", "seo_title", "description", "extra_data", "publish_status"
		FROM "`+db.ContentTranslationTable+`"
		WHERE "content_id" IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var contentID int64
		var lang, title, summary, body, seoTitle, desc, extraStr, status string
		if err := rows.Scan(&contentID, &lang, &title, &summary, &body, &seoTitle, &desc, &extraStr, &status); err == nil {
			extra := make(map[string]any)
			if strings.TrimSpace(extraStr) != "" {
				_ = json.Unmarshal([]byte(extraStr), &extra)
			}
			if status == "" {
				status = "published"
			}
			if result[contentID] == nil {
				result[contentID] = make(map[string]ContentTranslationItem)
			}
			result[contentID][lang] = ContentTranslationItem{
				Title:         title,
				Summary:       summary,
				Content:       body,
				SEOTitle:      seoTitle,
				Description:   desc,
				ExtraData:     extra,
				PublishStatus: status,
			}
		}
	}
	return result, nil
}

func (s *Server) loadContentTranslations(ctx context.Context, contentID int64) (map[string]ContentTranslationItem, error) {
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT "lang", "title", "summary", "body", "seo_title", "description", "extra_data", "publish_status"
		FROM "`+db.ContentTranslationTable+`"
		WHERE "content_id" = ?`, contentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	translations := make(map[string]ContentTranslationItem)
	for rows.Next() {
		var lang, title, summary, body, seoTitle, desc, extraStr, status string
		if err := rows.Scan(&lang, &title, &summary, &body, &seoTitle, &desc, &extraStr, &status); err == nil {
			extra := make(map[string]any)
			if strings.TrimSpace(extraStr) != "" {
				_ = json.Unmarshal([]byte(extraStr), &extra)
			}
			if status == "" {
				status = "published"
			}
			translations[lang] = ContentTranslationItem{
				Title:         title,
				Summary:       summary,
				Content:       body,
				SEOTitle:      seoTitle,
				Description:   desc,
				ExtraData:     extra,
				PublishStatus: status,
			}
		}
	}
	return translations, nil
}

func (s *Server) saveCategoryTranslations(ctx context.Context, execer dbExecer, categoryID int64, translations map[string]CategoryTranslationItem) error {
	for lang, trans := range translations {
		lang = strings.TrimSpace(lang)
		if lang == "" {
			continue
		}
		_, err := execer.ExecContext(ctx, `
			INSERT INTO "`+db.CategoryTranslationTable+`"
			("category_id", "lang", "name", "seo_title", "description", "cover_content", "link_url")
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT("category_id", "lang") DO UPDATE SET
			"name" = excluded."name",
			"seo_title" = excluded."seo_title",
			"description" = excluded."description",
			"cover_content" = excluded."cover_content",
			"link_url" = excluded."link_url"`,
			categoryID, lang, trans.Name, trans.SEOTitle, trans.Description, trans.CoverContent, trans.LinkURL)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) saveContentTranslations(ctx context.Context, execer dbExecer, contentID int64, translations map[string]ContentTranslationItem) error {
	for lang, trans := range translations {
		lang = strings.TrimSpace(lang)
		if lang == "" {
			continue
		}
		extraJSON, err := json.Marshal(trans.ExtraData)
		if err != nil {
			extraJSON = []byte("{}")
		}
		status := trans.PublishStatus
		if status == "" {
			status = "published"
		}
		_, err = execer.ExecContext(ctx, `
			INSERT INTO "`+db.ContentTranslationTable+`"
			("content_id", "lang", "title", "summary", "body", "seo_title", "description", "extra_data", "publish_status")
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT("content_id", "lang") DO UPDATE SET
			"title" = excluded."title",
			"summary" = excluded."summary",
			"body" = excluded."body",
			"seo_title" = excluded."seo_title",
			"description" = excluded."description",
			"extra_data" = excluded."extra_data",
			"publish_status" = excluded."publish_status"`,
			contentID, lang, trans.Title, trans.Summary, trans.Content, trans.SEOTitle, trans.Description, string(extraJSON), status)
		if err != nil {
			return err
		}
	}
	return nil
}

type dbExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}
