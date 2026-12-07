package site

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	nethtml "golang.org/x/net/html"

	"gocms/internal/db"
	"gocms/internal/imageopt"
	"gocms/internal/timestamps"
)

const (
	maxMediaUploadSize  int64 = imageopt.MaxBytes
	maxMediaRequestSize int64 = maxMediaUploadSize + 1<<20
)

var contentImageSource = regexp.MustCompile(`(?is)<img\b[^>]*?\ssrc\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)

type MediaAsset struct {
	ID            int64  `json:"id"`
	SiteID        int64  `json:"site_id"`
	Kind          string `json:"kind"`
	URL           string `json:"url"`
	OriginalName  string `json:"original_name"`
	MimeType      string `json:"mime_type"`
	SizeBytes     int64  `json:"size_bytes"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	SHA256        string `json:"sha256"`
	Status        string `json:"status"`
	UploadedBy    string `json:"uploaded_by"`
	CreatedAt     string `json:"created_at"`
	Storage       string `json:"storage"`
	Language      string `json:"language,omitempty"`
	storagePath   string
	sharedStorage bool
}

type MediaPage struct {
	Page     int          `json:"page"`
	PageSize int          `json:"page_size"`
	Total    int64        `json:"total"`
	Items    []MediaAsset `json:"items"`
}

func (s *Server) adminMedia(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet && request.Method != http.MethodPost {
		response.Header().Set("Allow", "GET, POST")
		methodNotAllowed(response)
		return
	}
	if !s.requireAdmin(response, request) {
		return
	}
	if request.Method == http.MethodPost {
		switch request.URL.Query().Get("kind") {
		case "pdf":
			s.uploadPDF(response, request)
		case "", "image":
			s.uploadMedia(response, request)
		default:
			http.Error(response, "不支持的附件类型", http.StatusBadRequest)
		}
		return
	}
	s.listMedia(response, request)
}

func (s *Server) adminMediaItem(response http.ResponseWriter, request *http.Request, rawID string) {
	if request.Method != http.MethodGet && request.Method != http.MethodDelete {
		response.Header().Set("Allow", "GET, DELETE")
		methodNotAllowed(response)
		return
	}
	if !s.requireAdmin(response, request) {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(rawID), 10, 64)
	if err != nil || id < 1 {
		http.Error(response, "invalid media id", http.StatusBadRequest)
		return
	}
	if request.Method == http.MethodDelete {
		s.mediaStorageMu.Lock()
		defer s.mediaStorageMu.Unlock()
	}
	asset, err := s.readMedia(request.Context(), id)
	if err == sql.ErrNoRows {
		http.Error(response, "media not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	user := s.currentAdmin(request)
	assetSiteID := asset.SiteID
	if assetSiteID == 0 {
		assetSiteID = 1
	}
	if user != nil && (!user.CanManageSite(assetSiteID) || !user.HasPermissionInSite(assetSiteID, "media")) {
		http.Error(response, "无权管理该站点的附件", http.StatusForbidden)
		return
	}
	if request.Method == http.MethodGet {
		references, err := s.readMediaReferences(request.Context(), id)
		if err != nil {
			http.Error(response, "读取附件引用失败", http.StatusInternalServerError)
			return
		}
		writeJSON(response, http.StatusOK, struct {
			MediaAsset
			References []MediaReference `json:"references"`
		}{asset, references})
		return
	}
	if asset.Storage == "r2" || asset.Kind == "pdf" {
		s.deleteStoredMedia(response, request, asset)
		return
	}
	s.deleteMedia(response, request, asset)
}

func (s *Server) uploadMedia(response http.ResponseWriter, request *http.Request) {
	if s.database == nil || strings.TrimSpace(s.assetsRoot) == "" {
		http.Error(response, "media storage is not configured", http.StatusServiceUnavailable)
		return
	}
	if !strings.HasPrefix(strings.ToLower(request.Header.Get("Content-Type")), "multipart/form-data;") {
		http.Error(response, "multipart upload is required", http.StatusBadRequest)
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, maxMediaRequestSize)
	file, header, err := request.FormFile("file")
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "too large") {
			http.Error(response, "图片不能超过 10 MB", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(response, "请选择图片文件", http.StatusBadRequest)
		return
	}
	defer file.Close()

	user := s.currentAdmin(request)
	siteID, err := s.resolveSiteID(request, user)
	if err != nil {
		http.Error(response, err.Error(), http.StatusForbidden)
		return
	}
	if siteID <= 0 {
		siteID = 1
	}
	siteIDStr := strconv.FormatInt(siteID, 10)

	data, err := io.ReadAll(io.LimitReader(file, maxMediaUploadSize+1))
	if err != nil {
		http.Error(response, "读取图片失败", http.StatusBadRequest)
		return
	}
	if int64(len(data)) > maxMediaUploadSize {
		http.Error(response, "图片不能超过 10 MB", http.StatusRequestEntityTooLarge)
		return
	}
	if len(data) == 0 {
		http.Error(response, "图片文件为空", http.StatusBadRequest)
		return
	}
	settings, err := db.LoadSiteSettingsForSite(request.Context(), s.database, siteID)
	if err != nil {
		http.Error(response, "读取图片优化配置失败", http.StatusInternalServerError)
		return
	}
	options, err := imageopt.ParseSettings(settings)
	if err != nil {
		http.Error(response, "图片优化配置无效", http.StatusInternalServerError)
		return
	}
	optimized, err := imageopt.Optimize(request.Context(), data, options)
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, imageopt.ErrBusy), errors.Is(err, imageopt.ErrWorker):
			status = http.StatusServiceUnavailable
			response.Header().Set("Retry-After", "2")
		case errors.Is(err, context.DeadlineExceeded):
			status = http.StatusGatewayTimeout
		case errors.Is(err, context.Canceled):
			status = http.StatusRequestTimeout
		case errors.Is(err, imageopt.ErrTooLarge):
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(response, err.Error(), status)
		return
	}
	if int64(len(optimized.Data)) > maxMediaUploadSize {
		http.Error(response, "转换后的图片不能超过 10 MB", http.StatusRequestEntityTooLarge)
		return
	}
	mimeType, extension, _ := mediaImageFormat(optimized.Format)
	data = optimized.Data

	s.mediaStorageMu.Lock()
	storageConfig, err := s.loadMediaStorage(request.Context())
	if err != nil {
		s.mediaStorageMu.Unlock()
		http.Error(response, "读取文件存储配置失败", http.StatusInternalServerError)
		return
	}
	if storageConfig.Enabled && storageConfig.Images {
		defer s.mediaStorageMu.Unlock()
		digest := sha256.Sum256(data)
		s.saveMediaFile(response, request, MediaAsset{
			SiteID: siteID, Kind: "image", OriginalName: mediaOriginalName(header.Filename),
			MimeType: mimeType, SizeBytes: int64(len(data)), SHA256: hex.EncodeToString(digest[:]),
			Width: optimized.Width, Height: optimized.Height,
		}, extension, bytes.NewReader(data), storageConfig, true)
		return
	}
	s.mediaStorageMu.Unlock()

	monthPath := time.Now().UTC().Format("2006/01")
	uploadDirectory := filepath.Join(s.assetsRoot, siteIDStr, "uploads", filepath.FromSlash(monthPath))
	if err := os.MkdirAll(uploadDirectory, 0o755); err != nil {
		http.Error(response, "创建图片目录失败", http.StatusInternalServerError)
		return
	}
	temporary, err := os.CreateTemp(uploadDirectory, ".upload-*")
	if err != nil {
		http.Error(response, "创建临时文件失败", http.StatusInternalServerError)
		return
	}
	temporaryPath := temporary.Name()
	defer temporary.Close()
	defer func() {
		if temporaryPath != "" {
			_ = os.Remove(temporaryPath)
		}
	}()
	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(temporary, hasher), bytes.NewReader(data))
	if err != nil {
		http.Error(response, "保存图片失败", http.StatusInternalServerError)
		return
	}
	if err := temporary.Sync(); err != nil {
		http.Error(response, "保存图片失败", http.StatusInternalServerError)
		return
	}

	randomName := make([]byte, 16)
	if _, err := rand.Read(randomName); err != nil {
		http.Error(response, "生成图片名称失败", http.StatusInternalServerError)
		return
	}
	filename := hex.EncodeToString(randomName) + extension
	storagePath := path.Join(siteIDStr, "uploads", monthPath, filename)
	finalPath := filepath.Join(s.assetsRoot, filepath.FromSlash(storagePath))
	if err := temporary.Close(); err != nil {
		http.Error(response, "保存图片失败", http.StatusInternalServerError)
		return
	}
	if err := os.Rename(temporaryPath, finalPath); err != nil {
		http.Error(response, "保存图片失败", http.StatusInternalServerError)
		return
	}
	temporaryPath = ""
	if err := os.Chmod(finalPath, 0o644); err != nil {
		_ = os.Remove(finalPath)
		http.Error(response, "保存图片失败", http.StatusInternalServerError)
		return
	}
	removeFinal := true
	defer func() {
		if removeFinal {
			_ = os.Remove(finalPath)
		}
	}()

	originalName := mediaOriginalName(header.Filename)
	uploadedBy, _ := s.adminUsername(request)
	createdAt := time.Now().UTC().Format(time.RFC3339)
	publicPath := "/assets/" + storagePath
	result, err := s.database.ExecContext(request.Context(), `
		INSERT INTO "gocms_media"
		("site_id", "kind", "storage_path", "public_path", "original_name", "mime_type", "size_bytes", "width", "height", "sha256", "status", "uploaded_by", "created_at")
		VALUES (?, 'image', ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?)`,
		siteID, storagePath, publicPath, originalName, mimeType, written, optimized.Width, optimized.Height,
		hex.EncodeToString(hasher.Sum(nil)), uploadedBy, createdAt)
	if err != nil {
		http.Error(response, "保存图片记录失败", http.StatusInternalServerError)
		return
	}
	id, err := result.LastInsertId()
	if err != nil {
		http.Error(response, "读取图片记录失败", http.StatusInternalServerError)
		return
	}
	removeFinal = false
	writeJSON(response, http.StatusCreated, map[string]any{
		"ok": true,
		"asset": MediaAsset{
			ID: id, SiteID: siteID, Kind: "image", URL: publicPath, OriginalName: originalName,
			MimeType: mimeType, SizeBytes: written, Width: optimized.Width, Height: optimized.Height,
			SHA256: hex.EncodeToString(hasher.Sum(nil)), Status: "active", UploadedBy: uploadedBy, CreatedAt: createdAt, Storage: "local",
		},
	})
}

func mediaImageFormat(format string) (string, string, bool) {
	switch strings.ToLower(format) {
	case "jpeg":
		return "image/jpeg", ".jpg", true
	case "png":
		return "image/png", ".png", true
	case "gif":
		return "image/gif", ".gif", true
	case "webp":
		return "image/webp", ".webp", true
	case "heic":
		return "image/heic", ".heic", true
	default:
		return "", "", false
	}
}

func (s *Server) listMedia(response http.ResponseWriter, request *http.Request) {
	kind := strings.ToLower(strings.TrimSpace(request.URL.Query().Get("kind")))
	if kind == "" {
		kind = "image"
	}
	if kind != "image" && kind != "pdf" {
		http.Error(response, "invalid media kind", http.StatusBadRequest)
		return
	}
	page := positiveInt(request.URL.Query().Get("page"), 1)
	pageSize := positiveInt(request.URL.Query().Get("page_size"), 20)
	if pageSize > 100 {
		pageSize = 100
	}
	user := s.currentAdmin(request)
	siteID, err := s.resolveSiteID(request, user)
	if err != nil {
		http.Error(response, err.Error(), http.StatusForbidden)
		return
	}
	if siteID <= 0 {
		siteID = 1
	}
	contentID := parseIntOrZero(request.URL.Query().Get("content_id"))
	search := strings.TrimSpace(request.URL.Query().Get("q"))
	where := `"status"='active' AND "kind"=?`
	if request.URL.Query().Get("include_deleting") == "1" {
		where = `"status" IN ('active','deleting') AND "kind"=?`
	}
	args := []any{kind}
	if siteID == 1 {
		where += ` AND ("site_id" = 1 OR "site_id" = 0)`
	} else {
		where += ` AND "site_id" = ?`
		args = append(args, siteID)
	}
	if contentID > 0 {
		where += ` AND EXISTS (SELECT 1 FROM "gocms_media_ref" AS ref WHERE ref."media_id" = "gocms_media"."id" AND ref."content_id" = ?)`
		args = append(args, contentID)
	}
	if search != "" {
		where += ` AND ("original_name" LIKE ? OR "storage_path" LIKE ?)`
		pattern := "%" + search + "%"
		args = append(args, pattern, pattern)
	}
	var total int64
	if err := s.database.QueryRowContext(request.Context(), `SELECT COUNT(*) FROM "gocms_media" WHERE `+where, args...).Scan(&total); err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	listArgs := append(append([]any{}, args...), pageSize, (page-1)*pageSize)
	rows, err := s.database.QueryContext(request.Context(), mediaColumns+
		` WHERE `+where+` ORDER BY "id" DESC LIMIT ? OFFSET ?`, listArgs...)
	if err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	items := make([]MediaAsset, 0, pageSize)
	for rows.Next() {
		asset, err := scanMedia(rows)
		if err != nil {
			http.Error(response, "database error", http.StatusInternalServerError)
			return
		}
		items = append(items, asset)
	}
	if err := rows.Err(); err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	writeJSON(response, http.StatusOK, MediaPage{Page: page, PageSize: pageSize, Total: total, Items: items})
}

const mediaColumns = `SELECT id, COALESCE(site_id, 1), kind, public_path, original_name, mime_type, size_bytes,
	width, height, sha256, status, uploaded_by, created_at, storage_provider, language, storage_path, shared_storage FROM gocms_media`

type mediaScanner interface {
	Scan(...any) error
}

func scanMedia(scanner mediaScanner) (MediaAsset, error) {
	var asset MediaAsset
	err := scanner.Scan(
		&asset.ID, &asset.SiteID, &asset.Kind, &asset.URL, &asset.OriginalName, &asset.MimeType, &asset.SizeBytes,
		&asset.Width, &asset.Height, &asset.SHA256, &asset.Status, &asset.UploadedBy, &asset.CreatedAt,
		&asset.Storage, &asset.Language, &asset.storagePath, &asset.sharedStorage,
	)
	asset.CreatedAt = timestamps.UTC(asset.CreatedAt)
	return asset, err
}

func (s *Server) readMedia(ctx context.Context, id int64) (MediaAsset, error) {
	return scanMedia(s.database.QueryRowContext(ctx, mediaColumns+` WHERE id=?`, id))
}

func (s *Server) deleteMedia(response http.ResponseWriter, request *http.Request, asset MediaAsset) {
	var references int64
	if err := s.database.QueryRowContext(request.Context(), `SELECT
 (SELECT COUNT(*) FROM gocms_media_ref WHERE media_id=?) +
 (SELECT COUNT(*) FROM gocms_commerce_offer WHERE site_id=? AND image_url=? AND archived=0) +
 (SELECT COUNT(*) FROM gocms_commerce_order_item i JOIN gocms_commerce_order o ON o.id=i.order_id WHERE o.site_id=? AND i.image_url=?)`, asset.ID, asset.SiteID, asset.URL, asset.SiteID, asset.URL).Scan(&references); err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	if references > 0 {
		http.Error(response, "图片正在被内容、售卖项或订单使用，不能删除", http.StatusConflict)
		return
	}
	diskPath, err := s.mediaDiskPath(asset.URL)
	if err != nil {
		http.Error(response, "invalid media path", http.StatusInternalServerError)
		return
	}
	if err := os.Remove(diskPath); err != nil && !os.IsNotExist(err) {
		http.Error(response, "删除图片文件失败", http.StatusInternalServerError)
		return
	}
	result, err := s.database.ExecContext(request.Context(), `DELETE FROM "gocms_media" WHERE "id" = ?`, asset.ID)
	if err != nil {
		http.Error(response, "删除图片记录失败", http.StatusInternalServerError)
		return
	}
	affected, err := result.RowsAffected()
	if err != nil {
		http.Error(response, "数据库错误", http.StatusInternalServerError)
		return
	}
	if affected == 0 {
		http.Error(response, "media not found", http.StatusNotFound)
		return
	}
	writeJSON(response, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) mediaDiskPath(publicPath string) (string, error) {
	if s.assetsRoot == "" {
		return "", fmt.Errorf("media storage is not configured")
	}
	parsed, err := url.Parse(publicPath)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || parsed.Path == "" {
		return "", fmt.Errorf("invalid media path")
	}
	cleanPublic := path.Clean(parsed.Path)
	var storagePath string
	if strings.HasPrefix(cleanPublic, "/assets/") {
		storagePath = strings.TrimPrefix(cleanPublic, "/assets/")
	} else if strings.HasPrefix(cleanPublic, "/images/") {
		storagePath = strings.TrimPrefix(cleanPublic, "/")
	} else {
		return "", fmt.Errorf("invalid media path")
	}
	root, err := filepath.Abs(s.assetsRoot)
	if err != nil {
		return "", err
	}
	target, err := filepath.Abs(filepath.Join(root, filepath.FromSlash(storagePath)))
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, target)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid media path")
	}
	return target, nil
}

func syncContentMediaRefs(ctx context.Context, tx *sql.Tx, contentID int64, body, cover, galleryField string, galleryURLs []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM gocms_media_ref WHERE content_id=?`, contentID); err != nil {
		return err
	}
	var siteID int64
	var savedBody string
	if err := tx.QueryRowContext(ctx, `SELECT site_id, COALESCE(body, '') FROM gocms_content WHERE id=?`, contentID).Scan(&siteID, &savedBody); err != nil {
		return err
	}
	pdfLinks := contentPDFURLs(savedBody)
	rows, err := tx.QueryContext(ctx, `SELECT body FROM gocms_content_translation WHERE content_id=?`, contentID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var translatedBody string
		if err := rows.Scan(&translatedBody); err != nil {
			rows.Close()
			return err
		}
		pdfLinks = append(pdfLinks, contentPDFURLs(translatedBody)...)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, field := range []struct {
		name, kind string
		urls       []string
	}{
		{"body", "image", contentImageURLs(body)},
		{"cover_image", "image", []string{normalizeMediaURL(cover)}},
		{"body", "pdf", pdfLinks},
		{galleryField, "image", galleryURLs},
	} {
		seen := make(map[string]bool)
		for _, value := range field.urls {
			if field.name == galleryField {
				value = normalizeMediaURL(value)
			}
			if value == "" || seen[value] {
				continue
			}
			seen[value] = true
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO gocms_media_ref (media_id, content_id, field_name)
				SELECT id, ?, ? FROM gocms_media WHERE public_path=? AND kind=? AND status='active'
				AND (site_id=? OR (site_id=0 AND ?=1))`,
				contentID, field.name, value, field.kind, siteID, siteID); err != nil {
				return err
			}
		}
	}
	return nil
}

func contentPDFURLs(body string) []string {
	var result []string
	tokens := nethtml.NewTokenizer(strings.NewReader(body))
	for {
		switch tokens.Next() {
		case nethtml.ErrorToken:
			return result
		case nethtml.StartTagToken:
			token := tokens.Token()
			if token.Data != "a" {
				continue
			}
			for _, attr := range token.Attr {
				if attr.Key == "href" {
					if value := normalizeMediaURL(attr.Val); strings.HasPrefix(value, mediaFilePrefix) {
						result = append(result, value)
					}
				}
			}
		}
	}
}

func contentImageURLs(body string) []string {
	matches := contentImageSource.FindAllStringSubmatch(body, -1)
	urls := make([]string, 0, len(matches))
	for _, match := range matches {
		for index := 1; index < len(match); index++ {
			if match[index] != "" {
				if value := normalizeMediaURL(html.UnescapeString(match[index])); value != "" {
					urls = append(urls, value)
				}
				break
			}
		}
	}
	return urls
}

func normalizeMediaURL(value string) string {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Path == "" {
		return ""
	}
	if parsed.IsAbs() || parsed.Host != "" {
		if (parsed.Scheme != "https" && parsed.Scheme != "http") || !strings.HasPrefix(parsed.Path, mediaFilePrefix) {
			return ""
		}
	}
	imagePath := parsed.Path
	if !strings.HasPrefix(imagePath, "/") {
		imagePath = "/" + imagePath
	}
	imagePath = path.Clean(imagePath)
	if !strings.HasPrefix(imagePath, "/images/") && !strings.HasPrefix(imagePath, "/assets/") &&
		!strings.HasPrefix(imagePath, "/uploads/") && !strings.HasPrefix(imagePath, mediaFilePrefix) {
		return ""
	}
	return imagePath
}

// MediaReference identifies content or commerce records using an asset.
type MediaReference struct {
	ContentID int64  `json:"content_id"`
	Title     string `json:"title"`
	FieldName string `json:"field_name"`
	URL       string `json:"url,omitempty"`
}

func (s *Server) readMediaReferences(ctx context.Context, id int64) ([]MediaReference, error) {
	paymentsURL := s.adminBasePath() + "/payments"
	rows, err := s.database.QueryContext(ctx, `
 SELECT ref.content_id, COALESCE(content.title, ''), ref.field_name, ''
 FROM gocms_media_ref ref
 LEFT JOIN gocms_content content ON content.id=ref.content_id
 WHERE ref.media_id=?
 UNION ALL
 SELECT 0, '售卖项：' || offer.name, 'offer:' || offer.id, ?
 FROM gocms_commerce_offer offer JOIN gocms_media media ON media.site_id=offer.site_id AND media.public_path=offer.image_url
 WHERE media.id=? AND offer.archived=0
 UNION ALL
 SELECT 0, '订单：' || item.order_id, 'order:' || item.order_id, ?
 FROM gocms_commerce_order_item item JOIN gocms_commerce_order orders ON orders.id=item.order_id
 JOIN gocms_media media ON media.site_id=orders.site_id AND media.public_path=item.image_url
 WHERE media.id=?`, id, paymentsURL, id, paymentsURL, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	references := make([]MediaReference, 0)
	for rows.Next() {
		var reference MediaReference
		if err := rows.Scan(&reference.ContentID, &reference.Title, &reference.FieldName, &reference.URL); err != nil {
			return nil, err
		}
		references = append(references, reference)
	}
	return references, rows.Err()
}
