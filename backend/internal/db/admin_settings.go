package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const DefaultAdminPath = "/admin"

var reservedAdminPathSegments = map[string]bool{
	"api":      true,
	"shop":     true,
	"assets":   true,
	"media":    true,
	"uploads":  true,
	"static":   true,
	"data":     true,
	"database": true,
	"internal": true,
	"cmd":      true,
	"themes":   true,
	"search":   true,
	"health":   true,
	"robots":   true,
	"sitemap":  true,
	"llms":     true,
	"favicon":  true,
}

type AdminSettings struct {
	AdminName string
	AdminPath string
}

// NormalizeAdminPath validates and normalizes a custom admin entry path.
// An empty value resets to DefaultAdminPath ("/admin").
func NormalizeAdminPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultAdminPath, nil
	}
	if !strings.HasPrefix(trimmed, "/") {
		trimmed = "/" + trimmed
	}
	if len(trimmed) > 1 && strings.HasSuffix(trimmed, "/") {
		trimmed = strings.TrimSuffix(trimmed, "/")
	}
	if trimmed == "/" {
		return "", errors.New("后台入口路径不能为根路径 /")
	}
	normalized := strings.ToLower(trimmed)
	segment := normalized[1:]
	if strings.Contains(segment, "/") {
		return "", errors.New("后台入口路径仅支持单级路径，例如 /my-panel")
	}
	if len(segment) < 3 || len(segment) > 64 {
		return "", errors.New("后台入口路径长度需在 3 到 64 个字符之间")
	}
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlphaNum {
			return "", errors.New("后台入口路径必须以字母或数字开头")
		}
		if !isAlphaNum && c != '-' && c != '_' {
			return "", errors.New("后台入口路径仅支持小写字母、数字、短横线 (-) 和下划线 (_)")
		}
	}
	if reservedAdminPathSegments[segment] {
		return "", fmt.Errorf("后台入口路径 %s 为系统保留路径，请更换其他名称", normalized)
	}
	return normalized, nil
}

func EnsureAdminSettings(ctx context.Context, database *sql.DB) error {
	if _, err := database.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS gocms_admin_setting (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		admin_name TEXT NOT NULL DEFAULT '',
		admin_path TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		return err
	}
	hasAdminPath, err := tableHasColumn(ctx, database, "gocms_admin_setting", "admin_path")
	if err != nil {
		return err
	}
	if !hasAdminPath {
		if _, err := database.ExecContext(ctx, `ALTER TABLE gocms_admin_setting ADD COLUMN admin_path TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	legacy, err := tableHasColumn(ctx, database, SiteTable, "admin_name")
	if err != nil {
		return err
	}
	if legacy {
		// Use one existing name when upgrading an installation that stored names per site.
		if _, err := database.ExecContext(ctx, `INSERT INTO gocms_admin_setting (id, admin_name)
			SELECT 1, TRIM(admin_name) FROM gocms_site WHERE TRIM(admin_name) <> ''
			ORDER BY is_default DESC, id LIMIT 1 ON CONFLICT(id) DO NOTHING`); err != nil {
			return err
		}
	}
	_, err = database.ExecContext(ctx, `INSERT INTO gocms_admin_setting (id) VALUES (1) ON CONFLICT(id) DO NOTHING`)
	return err
}

func LoadAdminSettings(ctx context.Context, database *sql.DB) (AdminSettings, error) {
	var settings AdminSettings
	err := database.QueryRowContext(ctx, `SELECT admin_name, admin_path FROM gocms_admin_setting WHERE id = 1`).Scan(&settings.AdminName, &settings.AdminPath)
	if err != nil {
		return AdminSettings{}, err
	}
	if normalized, normErr := NormalizeAdminPath(settings.AdminPath); normErr == nil {
		settings.AdminPath = normalized
	} else {
		settings.AdminPath = DefaultAdminPath
	}
	return settings, nil
}

func LoadAdminName(ctx context.Context, database *sql.DB) (string, error) {
	var name string
	err := database.QueryRowContext(ctx, `SELECT admin_name FROM gocms_admin_setting WHERE id = 1`).Scan(&name)
	return name, err
}

func SaveAdminName(ctx context.Context, database *sql.DB, name string) error {
	_, err := database.ExecContext(ctx, `INSERT INTO gocms_admin_setting (id, admin_name) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET admin_name = excluded.admin_name`, name)
	return err
}

func LoadAdminPath(ctx context.Context, database *sql.DB) (string, error) {
	var raw string
	err := database.QueryRowContext(ctx, `SELECT admin_path FROM gocms_admin_setting WHERE id = 1`).Scan(&raw)
	if err != nil {
		return DefaultAdminPath, err
	}
	normalized, normErr := NormalizeAdminPath(raw)
	if normErr != nil {
		return DefaultAdminPath, nil
	}
	return normalized, nil
}

func SaveAdminPath(ctx context.Context, database *sql.DB, raw string) (string, error) {
	normalized, err := NormalizeAdminPath(raw)
	if err != nil {
		return "", err
	}
	stored := normalized
	if stored == DefaultAdminPath {
		stored = ""
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO gocms_admin_setting (id, admin_path) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET admin_path = excluded.admin_path`, stored); err != nil {
		return "", err
	}
	return normalized, nil
}
