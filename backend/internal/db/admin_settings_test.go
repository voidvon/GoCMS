package db

import (
	"context"
	"testing"
)

func TestNormalizeAdminPath(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"", DefaultAdminPath},
		{"   ", DefaultAdminPath},
		{"/admin", DefaultAdminPath},
		{"/ADMIN/", DefaultAdminPath},
		{"ops-8x2k", "/ops-8x2k"},
		{"/Ops_Panel-1/", "/ops_panel-1"},
		{"  /k7m3x9q2p4  ", "/k7m3x9q2p4"},
	}
	for _, tc := range valid {
		got, err := NormalizeAdminPath(tc.in)
		if err != nil {
			t.Fatalf("NormalizeAdminPath(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("NormalizeAdminPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"/",
		"/ab",
		"/a/b",
		"/admin/sub",
		"/api",
		"/shop",
		"/assets",
		"/media",
		"/uploads",
		"/themes",
		"/search",
		"/panel.php",
		"/-panel",
		"/_panel",
		"/bad path",
		"/../secret",
		"/" + string(make([]byte, 65)),
	}
	for _, raw := range invalid {
		if got, err := NormalizeAdminPath(raw); err == nil {
			t.Fatalf("NormalizeAdminPath(%q) = %q, want error", raw, got)
		}
	}
}

func TestAdminPathMigrationAndPersistence(t *testing.T) {
	ctx := context.Background()
	database, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	// Simulate an older schema without admin_path column.
	if _, err := database.Exec(`CREATE TABLE gocms_admin_setting (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		admin_name TEXT NOT NULL DEFAULT ''
	); INSERT INTO gocms_admin_setting (id, admin_name) VALUES (1, '旧后台')`); err != nil {
		t.Fatal(err)
	}

	if err := EnsureAdminSettings(ctx, database); err != nil {
		t.Fatalf("EnsureAdminSettings upgrade: %v", err)
	}
	settings, err := LoadAdminSettings(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	if settings.AdminName != "旧后台" || settings.AdminPath != DefaultAdminPath {
		t.Fatalf("upgraded settings = %+v", settings)
	}

	saved, err := SaveAdminPath(ctx, database, "Ops-Panel-9")
	if err != nil {
		t.Fatal(err)
	}
	if saved != "/ops-panel-9" {
		t.Fatalf("saved = %q, want /ops-panel-9", saved)
	}
	got, err := LoadAdminPath(ctx, database)
	if err != nil || got != "/ops-panel-9" {
		t.Fatalf("LoadAdminPath = %q, %v", got, err)
	}

	reset, err := SaveAdminPath(ctx, database, "")
	if err != nil || reset != DefaultAdminPath {
		t.Fatalf("reset = %q, %v", reset, err)
	}
	got, err = LoadAdminPath(ctx, database)
	if err != nil || got != DefaultAdminPath {
		t.Fatalf("after reset LoadAdminPath = %q, %v", got, err)
	}
}
