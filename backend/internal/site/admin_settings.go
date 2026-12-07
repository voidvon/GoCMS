package site

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"gocms/internal/db"
	"gocms/internal/security"
)

const adminSettingsRoute = "/api/admin/settings"

func firstPathSegment(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.TrimLeft(trimmed, "/")
	if trimmed == "" {
		return ""
	}
	seg, _, _ := strings.Cut(trimmed, "/")
	if seg == "" {
		return ""
	}
	return "/" + strings.ToLower(seg)
}

func (s *Server) validateAdminPathConflicts(ctx context.Context, normalized string) error {
	if normalized == db.DefaultAdminPath || s.database == nil {
		return nil
	}
	// Check category list/detail paths across all sites.
	if rows, err := s.readDB().QueryContext(ctx, `SELECT COALESCE(list_path, ''), COALESCE(detail_path, '') FROM gocms_category`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var listPath, detailPath string
			if err := rows.Scan(&listPath, &detailPath); err != nil {
				return err
			}
			if firstPathSegment(listPath) == normalized || firstPathSegment(detailPath) == normalized {
				return errors.New("后台入口路径与已有栏目路径冲突，请更换其他路径")
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	// Check enabled exact redirect rules across all sites.
	if rows, err := s.readDB().QueryContext(ctx, `SELECT source_path FROM gocms_redirect WHERE enabled = 1 AND match_type = 'exact'`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var src string
			if err := rows.Scan(&src); err != nil {
				return err
			}
			lower := strings.ToLower(redirectPath(src))
			if isPathPrefix(lower, normalized) {
				return errors.New("后台入口路径与已有重定向规则冲突，请先调整重定向规则或更换路径")
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	// Check security scan-detection rules so the admin cannot lock themselves out.
	if rows, err := s.readDB().QueryContext(ctx, `SELECT value FROM gocms_security_config WHERE scope_id > 0`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			var policy security.Policy
			if err := json.Unmarshal([]byte(raw), &policy); err != nil || !policy.Enabled {
				continue
			}
			if security.Matches(policy, normalized) || security.Matches(policy, normalized+"/") {
				return errors.New("后台入口路径命中了当前安全防护的扫描拦截规则，请先调整扫描路径或更换入口路径")
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) adminSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settings, err := db.LoadAdminSettings(r.Context(), s.readDB())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "读取后台设置失败"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"admin_name": settings.AdminName,
			"admin_path": settings.AdminPath,
		})
	case http.MethodPut:
		var input struct {
			AdminName *string `json:"admin_name"`
			AdminPath *string `json:"admin_path"`
		}
		if err := decodeRequest(r, &input); err != nil || (input.AdminName == nil && input.AdminPath == nil) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请提供需要修改的后台设置"})
			return
		}
		current, err := db.LoadAdminSettings(r.Context(), s.database)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "读取后台设置失败"})
			return
		}
		name := current.AdminName
		adminPath := current.AdminPath
		if input.AdminPath != nil {
			normalized, err := db.NormalizeAdminPath(*input.AdminPath)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			if err := s.validateAdminPathConflicts(r.Context(), normalized); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			savedPath, err := db.SaveAdminPath(r.Context(), s.database, normalized)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "保存后台入口路径失败"})
				return
			}
			s.setAdminBasePath(savedPath)
			adminPath = savedPath
		}
		if input.AdminName != nil {
			name = strings.TrimSpace(*input.AdminName)
			if err := db.SaveAdminName(r.Context(), s.database, name); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "保存后台名称失败"})
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"admin_name": name,
			"admin_path": adminPath,
		})
	default:
		methodNotAllowed(w)
	}
}
