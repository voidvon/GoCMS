package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunAdminPathCLI(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "site.db")

	var out bytes.Buffer
	if err := runAdminPath([]string{"-db", dbPath}, &out); err != nil {
		t.Fatalf("default admin-path: %v", err)
	}
	if strings.TrimSpace(out.String()) != "/admin" {
		t.Fatalf("default output = %q, want /admin", out.String())
	}

	out.Reset()
	if err := runAdminPath([]string{"-db", dbPath, "-set", "ops-9k2m"}, &out); err != nil {
		t.Fatalf("set admin-path: %v", err)
	}
	if !strings.Contains(out.String(), "/ops-9k2m") {
		t.Fatalf("set output = %q", out.String())
	}

	out.Reset()
	if err := runAdminPath([]string{"-db", dbPath}, &out); err != nil {
		t.Fatalf("read custom admin-path: %v", err)
	}
	if strings.TrimSpace(out.String()) != "/ops-9k2m" {
		t.Fatalf("custom output = %q, want /ops-9k2m", out.String())
	}

	out.Reset()
	if err := runAdminPath([]string{"-db", dbPath, "-reset"}, &out); err != nil {
		t.Fatalf("reset admin-path: %v", err)
	}
	out.Reset()
	if err := runAdminPath([]string{"-db", dbPath}, &out); err != nil {
		t.Fatalf("read after reset: %v", err)
	}
	if strings.TrimSpace(out.String()) != "/admin" {
		t.Fatalf("after reset output = %q, want /admin", out.String())
	}

	if err := runAdminPath([]string{"-db", dbPath, "-reset", "-set", "/other"}, &out); err == nil {
		t.Fatal("expected error when both -reset and -set are provided")
	}
}
