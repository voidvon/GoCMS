package db

import (
	"context"
	"testing"
)

func TestEnsureUnifiedCategoriesMigratesLegacyTableWithoutCorruptingSiteIndex(t *testing.T) {
	database, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open memory database: %v", err)
	}
	defer database.Close()

	ctx := context.Background()
	if _, err := database.ExecContext(ctx, `
		CREATE TABLE "gocms_category" (
			"id" INTEGER PRIMARY KEY AUTOINCREMENT,
			"name" TEXT NOT NULL,
			"parent_id" INTEGER NOT NULL DEFAULT 0,
			"order_id" INTEGER NOT NULL DEFAULT 0,
			"route_id" INTEGER NOT NULL DEFAULT 0,
			"list_path" TEXT NOT NULL DEFAULT 'category',
			"list_file_pattern" TEXT NOT NULL DEFAULT '{id}.html',
			"list_template" TEXT NOT NULL DEFAULT 'category_list.html',
			"detail_path" TEXT NOT NULL DEFAULT 'content',
			"detail_file_pattern" TEXT NOT NULL DEFAULT '{id}.html',
			"detail_template" TEXT NOT NULL DEFAULT 'content_detail.html'
		);
		INSERT INTO "gocms_category" ("id", "name", "parent_id", "order_id", "route_id", "list_path")
		VALUES (2, '产品', 0, 1, 2, 'products'), (4, '蝶阀', 2, 10, 4, 'products/butterfly-valves');
	`); err != nil {
		t.Fatalf("seed legacy category table: %v", err)
	}

	if err := EnsureUnifiedCategories(ctx, database); err != nil {
		t.Fatalf("EnsureUnifiedCategories: %v", err)
	}

	var count int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM "gocms_category" WHERE "site_id" = 1`).Scan(&count); err != nil {
		t.Fatalf("count categories by site_id: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected 2 categories for site 1, got %d", count)
	}

	var check string
	if err := database.QueryRowContext(ctx, `PRAGMA integrity_check(gocms_category)`).Scan(&check); err != nil {
		t.Fatalf("integrity_check: %v", err)
	}
	if check != "ok" {
		t.Fatalf("expected integrity_check ok, got %q", check)
	}
}

func TestEnsureUnifiedCategoriesRepairsCorruptedSiteIndex(t *testing.T) {
	database, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open memory database: %v", err)
	}
	defer database.Close()

	ctx := context.Background()
	// Reproduce the legacy bug where idx_gocms_category_site was created before
	// site_id existed, causing SQLite DQS_DDL to index pre-existing rows under
	// the constant string literal 'site_id'.
	if _, err := database.ExecContext(ctx, `
		CREATE TABLE "gocms_category" (
			"id" INTEGER PRIMARY KEY AUTOINCREMENT,
			"name" TEXT NOT NULL,
			"parent_id" INTEGER NOT NULL DEFAULT 0,
			"order_id" INTEGER NOT NULL DEFAULT 0,
			"route_id" INTEGER NOT NULL DEFAULT 0,
			"list_path" TEXT NOT NULL DEFAULT 'category',
			"list_file_pattern" TEXT NOT NULL DEFAULT '{id}.html',
			"list_template" TEXT NOT NULL DEFAULT 'category_list.html',
			"detail_path" TEXT NOT NULL DEFAULT 'content',
			"detail_file_pattern" TEXT NOT NULL DEFAULT '{id}.html',
			"detail_template" TEXT NOT NULL DEFAULT 'content_detail.html'
		);
		INSERT INTO "gocms_category" ("id", "name", "parent_id", "order_id", "route_id", "list_path")
		VALUES (2, '产品', 0, 1, 2, 'products'), (4, '蝶阀', 2, 10, 4, 'products/butterfly-valves');
		CREATE INDEX idx_gocms_category_site ON "gocms_category" ("site_id", "parent_id", "order_id", "id");
		ALTER TABLE "gocms_category" ADD COLUMN "site_id" INTEGER NOT NULL DEFAULT 1;
	`); err != nil {
		t.Fatalf("reproduce corrupted index: %v", err)
	}

	var brokenCount int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM "gocms_category" WHERE "site_id" = 1`).Scan(&brokenCount); err != nil {
		t.Fatalf("count before repair: %v", err)
	}
	if brokenCount != 0 {
		t.Fatalf("expected corrupted index to return 0 rows before repair, got %d", brokenCount)
	}

	if err := EnsureUnifiedCategories(ctx, database); err != nil {
		t.Fatalf("EnsureUnifiedCategories repair: %v", err)
	}

	var repairedCount int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM "gocms_category" WHERE "site_id" = 1`).Scan(&repairedCount); err != nil {
		t.Fatalf("count after repair: %v", err)
	}
	if repairedCount != 2 {
		t.Fatalf("expected 2 categories after repair, got %d", repairedCount)
	}

	var check string
	if err := database.QueryRowContext(ctx, `PRAGMA integrity_check(gocms_category)`).Scan(&check); err != nil {
		t.Fatalf("integrity_check: %v", err)
	}
	if check != "ok" {
		t.Fatalf("expected integrity_check ok after repair, got %q", check)
	}
}

func TestEnsureMessagesRepairsCorruptedSiteIndex(t *testing.T) {
	database, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open memory database: %v", err)
	}
	defer database.Close()

	ctx := context.Background()
	if _, err := database.ExecContext(ctx, `
		CREATE TABLE "gocms_message" (
			"id" INTEGER PRIMARY KEY AUTOINCREMENT,
			"title" TEXT NOT NULL DEFAULT '',
			"name" TEXT NOT NULL DEFAULT '',
			"phone" TEXT NOT NULL DEFAULT '',
			"mobile" TEXT NOT NULL DEFAULT '',
			"fax" TEXT NOT NULL DEFAULT '',
			"email" TEXT NOT NULL DEFAULT '',
			"address" TEXT NOT NULL DEFAULT '',
			"content" TEXT NOT NULL DEFAULT '',
			"created_at" TEXT NOT NULL DEFAULT '',
			"state" INTEGER NOT NULL DEFAULT 0,
			"content_id" INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO "gocms_message" ("id", "title") VALUES (1, 'Legacy inquiry');
		CREATE INDEX idx_gocms_message_site ON "gocms_message" ("site_id", "id");
		ALTER TABLE "gocms_message" ADD COLUMN "site_id" INTEGER NOT NULL DEFAULT 1;
	`); err != nil {
		t.Fatalf("reproduce corrupted message index: %v", err)
	}

	var brokenCount int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM "gocms_message" WHERE "site_id" = 1`).Scan(&brokenCount); err != nil {
		t.Fatalf("count messages before repair: %v", err)
	}
	if brokenCount != 0 {
		t.Fatalf("expected corrupted message index to return 0 rows before repair, got %d", brokenCount)
	}

	if err := EnsureMessages(ctx, database); err != nil {
		t.Fatalf("EnsureMessages repair: %v", err)
	}

	var repairedCount int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM "gocms_message" WHERE "site_id" = 1`).Scan(&repairedCount); err != nil {
		t.Fatalf("count messages after repair: %v", err)
	}
	if repairedCount != 1 {
		t.Fatalf("expected 1 message after repair, got %d", repairedCount)
	}

	var check string
	if err := database.QueryRowContext(ctx, `PRAGMA integrity_check(gocms_message)`).Scan(&check); err != nil {
		t.Fatalf("integrity_check: %v", err)
	}
	if check != "ok" {
		t.Fatalf("expected integrity_check ok after repair, got %q", check)
	}
}
