package db

import (
	"context"
	"database/sql"
	"fmt"
)

const (
	ContentTable            = "gocms_content"
	ContentTranslationTable = "gocms_content_translation"
	unifiedContentTable     = ContentTable
)

func EnsureContent(ctx context.Context, database *sql.DB) error {
	if _, err := database.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS "`+unifiedContentTable+`" (
			"id" INTEGER PRIMARY KEY AUTOINCREMENT,
			"site_id" INTEGER NOT NULL DEFAULT 1,
			"category_id" INTEGER NOT NULL DEFAULT 0,
			"route_key" TEXT NOT NULL DEFAULT '',
			"title" TEXT NOT NULL DEFAULT '',
			"code" TEXT NOT NULL DEFAULT '',
			"summary" TEXT NOT NULL DEFAULT '',
			"body" TEXT NOT NULL DEFAULT '',
			"cover_image" TEXT NOT NULL DEFAULT '',
			"published_at" TEXT NOT NULL DEFAULT '',
			"updated_at" TEXT NOT NULL DEFAULT '',
			"source" TEXT NOT NULL DEFAULT '',
			"seo_title" TEXT NOT NULL DEFAULT '',
			"description" TEXT NOT NULL DEFAULT '',
			"sort_order" INTEGER NOT NULL DEFAULT 0,
			"featured" INTEGER NOT NULL DEFAULT 0,
			"visible" INTEGER NOT NULL DEFAULT 1,
			"model_id" INTEGER NOT NULL DEFAULT 1,
			"extra_data" TEXT NOT NULL DEFAULT '{}'
		)`); err != nil {
		return fmt.Errorf("create content table: %w", err)
	}
	// The retired keywords column held the SEO title after the previous CMS
	// import, so existing databases keep their values under the new name.
	if err := renameKeywordsToSEOTitle(ctx, database, unifiedContentTable); err != nil {
		return err
	}
	if err := ensureContentColumn(ctx, database, "seo_title", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	for name, definition := range map[string]string{
		"site_id":    "INTEGER NOT NULL DEFAULT 1",
		"model_id":   "INTEGER NOT NULL DEFAULT 1",
		"extra_data": "TEXT NOT NULL DEFAULT '{}'",
		"updated_at": "TEXT NOT NULL DEFAULT ''",
	} {
		if err := ensureContentColumn(ctx, database, name, definition); err != nil {
			return err
		}
	}
	for _, statement := range []string{
		`CREATE INDEX IF NOT EXISTS idx_gocms_content_site ON "gocms_content" ("site_id", "category_id", "sort_order", "id")`,
		`CREATE INDEX IF NOT EXISTS idx_gocms_content_site_vis ON "gocms_content" ("site_id", "visible", "id")`,
		`CREATE INDEX IF NOT EXISTS idx_gocms_content_site_vis_sort ON "gocms_content" ("site_id", "visible", "sort_order" ASC, "id" DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_gocms_content_site_cat_vis_sort ON "gocms_content" ("site_id", "category_id", "visible", "sort_order" ASC, "id" DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_gocms_content_category ON "gocms_content" ("category_id", "sort_order", "id")`,
		`CREATE INDEX IF NOT EXISTS idx_gocms_content_model ON "gocms_content" ("model_id", "id")`,
		`CREATE INDEX IF NOT EXISTS idx_gocms_content_visible ON "gocms_content" ("visible", "id")`,
		`CREATE INDEX IF NOT EXISTS idx_gocms_content_search ON "gocms_content" ("title", "code", "seo_title")`,
	} {
		if _, err := database.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("create content index: %w", err)
		}
	}
	_, _ = database.ExecContext(ctx, `
		UPDATE "gocms_content"
		SET "site_id" = 1
		WHERE "site_id" <= 0 OR "site_id" IS NULL`)

	if _, err := database.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS "`+ContentTranslationTable+`" (
			"id" INTEGER PRIMARY KEY AUTOINCREMENT,
			"content_id" INTEGER NOT NULL,
			"lang" TEXT NOT NULL,
			"title" TEXT NOT NULL DEFAULT '',
			"summary" TEXT NOT NULL DEFAULT '',
			"body" TEXT NOT NULL DEFAULT '',
			"seo_title" TEXT NOT NULL DEFAULT '',
			"description" TEXT NOT NULL DEFAULT '',
			"extra_data" TEXT NOT NULL DEFAULT '{}',
			"publish_status" TEXT NOT NULL DEFAULT 'published',
			UNIQUE("content_id", "lang")
		)`); err != nil {
		return fmt.Errorf("create content translation table: %w", err)
	}
	if _, err := database.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_gocms_content_trans ON "`+ContentTranslationTable+`" ("content_id", "lang")`); err != nil {
		return fmt.Errorf("create content translation index: %w", err)
	}
	if err := renameKeywordsToSEOTitle(ctx, database, ContentTranslationTable); err != nil {
		return err
	}
	if err := ensureColumn(ctx, database, ContentTranslationTable, "seo_title", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}

	_, _ = database.ExecContext(ctx, `
		INSERT OR IGNORE INTO "`+ContentTranslationTable+`" ("content_id", "lang", "title", "summary", "body", "seo_title", "description", "extra_data", "publish_status")
		SELECT "id", 'zh-CN', "title", "summary", "body", "seo_title", "description", '{}', 'published'
		FROM "`+unifiedContentTable+`"
	`)

	if err := MigrateCategoryAndContentModels(ctx, database); err != nil {
		return err
	}
	return nil
}

func ensureContentColumn(ctx context.Context, database *sql.DB, name, definition string) error {
	var exists int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('`+unifiedContentTable+`') WHERE name = ?`, name).Scan(&exists); err != nil {
		return fmt.Errorf("inspect content %s column: %w", name, err)
	}
	if exists == 0 {
		if _, err := database.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE "%s" ADD COLUMN "%s" %s`, unifiedContentTable, name, definition)); err != nil {
			return fmt.Errorf("add content column %s: %w", name, err)
		}
		_, _ = database.ExecContext(ctx, fmt.Sprintf(`REINDEX "%s"`, unifiedContentTable))
	}
	return nil
}
