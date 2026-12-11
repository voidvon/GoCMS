package db

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestProductModelUsesGalleryWithoutStandaloneCoverImage(t *testing.T) {
	ctx := context.Background()
	database, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	if err := EnsureModels(ctx, database); err != nil {
		t.Fatal(err)
	}

	// Article model must keep cover_image; product model must drop cover_image and keep photo_list.
	var articleFields, productFields string
	if err := database.QueryRowContext(ctx, `SELECT m.entry_fields FROM gocms_model m JOIN gocms_model_table t ON t.id = m.table_id WHERE t.table_name = 'article'`).Scan(&articleFields); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(articleFields, `"cover_image"`) {
		t.Fatalf("article model must keep cover_image: %s", articleFields)
	}

	var productModelID int64
	if err := database.QueryRowContext(ctx, `SELECT m.id, m.entry_fields FROM gocms_model m JOIN gocms_model_table t ON t.id = m.table_id WHERE t.table_name = 'product'`).Scan(&productModelID, &productFields); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(productFields, `"cover_image"`) {
		t.Fatalf("product model must not include standalone cover_image: %s", productFields)
	}
	if !strings.Contains(productFields, `"photo_list"`) {
		t.Fatalf("product model must include photo_list: %s", productFields)
	}

	var productCoverFieldCount int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM gocms_model_field f JOIN gocms_model_table t ON t.id = f.table_id WHERE t.table_name = 'product' AND f.field_name = 'cover_image'`).Scan(&productCoverFieldCount); err != nil {
		t.Fatal(err)
	}
	if productCoverFieldCount != 0 {
		t.Fatalf("product table should not have cover_image field, got %d", productCoverFieldCount)
	}

	// Simulate a legacy DB: restore cover_image + cover_source_sites in entry_fields and insert a legacy product row with cover_image only.
	legacyEntries := `[{"field":"title","label":"产品名称"},{"field":"cover_image","label":"产品图片"},{"field":"photo_list","label":"产品图集","cover_source_sites":"1,2"}]`
	if _, err := database.ExecContext(ctx, `UPDATE gocms_model SET entry_fields = ?, must_fields = '["title","cover_image"]' WHERE id = ?`, legacyEntries, productModelID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS gocms_content (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			model_id INTEGER NOT NULL DEFAULT 1,
			cover_image TEXT NOT NULL DEFAULT '',
			extra_data TEXT NOT NULL DEFAULT '{}'
		)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO gocms_content (id, model_id, cover_image, extra_data) VALUES (101, ?, '/api/files/media/1/legacy.webp', '{"spec_options":["DN50"]}')`, productModelID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO gocms_content (id, model_id, cover_image, extra_data) VALUES (102, ?, '/api/files/media/1/existing.webp', '{"photo_list":[{"url":"/api/files/media/1/existing.webp"},{"url":"/api/files/media/1/second.webp"}]}')`, productModelID); err != nil {
		t.Fatal(err)
	}

	if err := EnsureModels(ctx, database); err != nil {
		t.Fatal(err)
	}

	// Verify model cleaned
	var migratedEntries, migratedMust string
	if err := database.QueryRowContext(ctx, `SELECT entry_fields, must_fields FROM gocms_model WHERE id = ?`, productModelID).Scan(&migratedEntries, &migratedMust); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(migratedEntries, `"cover_image"`) || strings.Contains(migratedEntries, `"cover_source_sites"`) {
		t.Fatalf("legacy model entry_fields not cleaned: %s", migratedEntries)
	}
	if strings.Contains(migratedMust, `"cover_image"`) {
		t.Fatalf("legacy model must_fields not cleaned: %s", migratedMust)
	}

	// Verify legacy row 101 backfilled without losing spec_options
	var extra101 string
	if err := database.QueryRowContext(ctx, `SELECT extra_data FROM gocms_content WHERE id = 101`).Scan(&extra101); err != nil {
		t.Fatal(err)
	}
	var parsed101 map[string]any
	if err := json.Unmarshal([]byte(extra101), &parsed101); err != nil {
		t.Fatal(err)
	}
	pl101, ok := parsed101["photo_list"].([]any)
	if !ok || len(pl101) != 1 || parsed101["spec_options"] == nil {
		t.Fatalf("legacy content 101 backfill failed: %s", extra101)
	}

	// Verify already-migrated row 102 kept both photos
	var extra102 string
	if err := database.QueryRowContext(ctx, `SELECT extra_data FROM gocms_content WHERE id = 102`).Scan(&extra102); err != nil {
		t.Fatal(err)
	}
	var parsed102 map[string]any
	if err := json.Unmarshal([]byte(extra102), &parsed102); err != nil {
		t.Fatal(err)
	}
	if pl102, ok := parsed102["photo_list"].([]any); !ok || len(pl102) != 2 {
		t.Fatalf("existing gallery 102 should remain untouched: %s", extra102)
	}
}
