package site

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"gocms/internal/captcha"
	"gocms/internal/commerce"
	"gocms/internal/db"
	"gocms/internal/geography"
	"gocms/internal/member"
	"gocms/internal/membermail"
	"gocms/internal/memberoauth"
	"gocms/internal/routing"
	"gocms/internal/security"
	"gocms/internal/templateconfig"
	"gocms/internal/templatelabel"
	"gocms/internal/theme"
)

const searchRedirectPath = "/search"

type Server struct {
	mediaStorageMu     sync.Mutex
	mediaStorageKey    string
	mediaStorageClient *http.Client
	databaseBackup     *databaseBackupService

	security       *security.Service
	resetJobs      chan struct{}
	mailSend       func(context.Context, membermail.Config, string, string, string, string) error
	oauthMu        sync.RWMutex
	oauthVault     *memberoauth.Vault
	oauthKeyPath   string
	googleIdentity func(context.Context, memberoauth.Config, string, string, string) (googleClaims, error)

	geography                  *geography.Store
	commerce                   *commerce.Service
	paymentKeyMu               sync.Mutex
	paymentKeyPath             string
	paymentKeySource           string
	paymentKeyEnvironmentError error
	database                   *sql.DB
	readDatabase               *sql.DB
	siteRoot                   string
	fileServe                  http.Handler
	frontendRoot               string
	frontendFS                 fs.FS
	frontendDevProxy           http.Handler
	adminPathVal               atomic.Value
	storefrontRoot             string
	storefrontFS               fs.FS
	storefrontDevProxy         http.Handler
	assetsRoot                 string
	themeRoot                  string
	templateRoot               string
	themeBase                  string
	themeData                  string
	activeTheme                theme.Definition
	themeMu                    sync.RWMutex
	publication                *publication
	sitePubMu                  sync.Mutex
	sitePublications           map[int64]*publication
	sitePublicationStates      map[int64]*publicationState
	updateMu                   sync.Mutex
	updateActive               bool
	captcha                    *captcha.Service
	accessLogs                 *accessLogConfig
	accessLogDatabase          *sql.DB
	accessLogWriter            *accessLogWriter
	accessLogClear             accessLogClearJobs
	dashboardStats             dashboardStatsCache
	legacyPrefixes             *legacyPrefixCache
	siteCache                  *siteLookupCache
	contentCache               *contentQueryCache
	// feishuClient overrides the HTTP client used for Feishu webhook pushes
	// (tests point it at a local server); nil means the default client.
	feishuClient *http.Client
}

func New(database *sql.DB, siteRoot string) (*Server, error) {
	if database != nil {
		if err := ensureAdminSessions(database); err != nil {
			return nil, err
		}
		if err := db.EnsureSites(context.Background(), database); err != nil {
			return nil, err
		}
		if err := db.EnsureAdminSettings(context.Background(), database); err != nil {
			return nil, err
		}
		if err := db.EnsureSiteSettings(context.Background(), database); err != nil {
			return nil, err
		}
		if err := db.EnsureAdminUsers(context.Background(), database); err != nil {
			return nil, err
		}
		if err := db.EnsureSiteUsers(context.Background(), database); err != nil {
			return nil, err
		}
		if err := member.EnsurePasswordRecovery(context.Background(), database); err != nil {
			return nil, err
		}
		if err := membermail.Ensure(context.Background(), database); err != nil {
			return nil, err
		}
		if err := memberoauth.Ensure(context.Background(), database); err != nil {
			return nil, err
		}
		if err := db.EnsureCommerce(context.Background(), database); err != nil {
			return nil, err
		}
		if err := db.EnsureAuditLog(context.Background(), database); err != nil {
			return nil, err
		}
		if err := db.EnsureAccessLog(context.Background(), database); err != nil {
			return nil, err
		}
		if err := db.EnsureRedirects(context.Background(), database); err != nil {
			return nil, err
		}
		if err := db.EnsureApiKeys(context.Background(), database); err != nil {
			return nil, err
		}
		if err := db.EnsureAdminNotifications(context.Background(), database); err != nil {
			return nil, err
		}
		if err := templateconfig.Ensure(context.Background(), database); err != nil {
			return nil, err
		}
		if err := templatelabel.Ensure(context.Background(), database); err != nil {
			return nil, err
		}
		if err := db.MigrateSiteOrigin(context.Background(), database); err != nil {
			return nil, err
		}
	}
	captSvc, err := captcha.NewService()
	if err != nil {
		return nil, fmt.Errorf("create captcha service: %w", err)
	}
	server := &Server{
		resetJobs:         make(chan struct{}, 4),
		database:          database,
		siteRoot:          siteRoot,
		fileServe:         http.FileServer(http.Dir(siteRoot)),
		captcha:           captSvc,
		accessLogs:        newAccessLogConfig(),
		accessLogDatabase: database,
		legacyPrefixes:    newLegacyPrefixCache(),
		siteCache:         newSiteLookupCache(),
		contentCache:      newContentQueryCache(),
	}
	if err := server.configurePayments(); err != nil {
		return nil, err
	}
	if database != nil {
		if adminPath, err := db.LoadAdminPath(context.Background(), database); err == nil {
			server.setAdminBasePath(adminPath)
		}
		server.security, err = security.New(database)
		if err != nil {
			return nil, fmt.Errorf("initialize security: %w", err)
		}
	}
	return server, nil
}

// AdminBasePath returns the currently configured admin entry prefix (e.g. "/admin").
func (s *Server) AdminBasePath() string {
	return s.adminBasePath()
}

func (s *Server) adminBasePath() string {
	if s == nil {
		return db.DefaultAdminPath
	}
	if v, ok := s.adminPathVal.Load().(string); ok && v != "" {
		return v
	}
	return db.DefaultAdminPath
}

func (s *Server) setAdminBasePath(p string) {
	if s == nil {
		return
	}
	normalized, err := db.NormalizeAdminPath(p)
	if err != nil {
		normalized = db.DefaultAdminPath
	}
	s.adminPathVal.Store(normalized)
}

func isPathPrefix(lowerPath, prefix string) bool {
	return lowerPath == prefix || strings.HasPrefix(lowerPath, prefix+"/")
}

func (s *Server) readDB() *sql.DB {
	if s.readDatabase != nil {
		return s.readDatabase
	}
	return s.database
}

func (s *Server) memberService() member.Service {
	return member.Service{DB: s.database, ReadDB: s.readDatabase}
}

// StartReadPool opens a concurrent read-only SQLite connection pool when the
// business database is backed by an on-disk WAL file.
func (s *Server) StartReadPool(ctx context.Context) error {
	if s.database == nil {
		return nil
	}
	reader, err := db.OpenReader(ctx, s.database, 0)
	if err != nil {
		return err
	}
	if reader == nil {
		return nil
	}
	s.readDatabase = reader
	if s.security != nil {
		s.security.SetReadDB(reader)
	}
	if s.commerce != nil {
		s.commerce.ReadDB = reader
	}
	if s.publication != nil {
		s.publication.mu.Lock()
		s.publication.publisher.DB = reader
		s.publication.mu.Unlock()
	}
	s.sitePubMu.Lock()
	s.sitePublications = nil
	s.sitePubMu.Unlock()
	return nil
}

// CloseReadPool closes the dedicated read-only connection pool if opened.
func (s *Server) CloseReadPool() error {
	if s.readDatabase == nil {
		return nil
	}
	reader := s.readDatabase
	s.readDatabase = nil
	if s.security != nil {
		s.security.SetReadDB(nil)
	}
	if s.commerce != nil {
		s.commerce.ReadDB = nil
	}
	if s.publication != nil {
		s.publication.mu.Lock()
		s.publication.publisher.DB = s.database
		s.publication.mu.Unlock()
	}
	return reader.Close()
}

func (s *Server) Handler() http.Handler {
	handler := s.accessLogMiddleware(http.HandlerFunc(s.serveHTTP))
	if s.security != nil {
		return s.security.Middleware(handler)
	}
	return handler
}

func (s *Server) serveHTTP(response http.ResponseWriter, request *http.Request) {
	request = request.WithContext(withRequestSiteMemo(request.Context()))
	if strings.HasPrefix(request.URL.Path, mediaFilePrefix) {
		s.serveMediaFile(response, request)
		return
	}
	if strings.HasPrefix(request.URL.Path, "/api/geography/") {
		s.publicGeography(response, request)
		return
	}
	if request.URL.Path == "/shop" || strings.HasPrefix(request.URL.Path, "/shop/") {
		s.serveStorefront(response, request)
		return
	}
	if strings.HasPrefix(request.URL.Path, "/api/payments/webhooks/") {
		s.paymentWebhook(response, request)
		return
	}
	if strings.HasPrefix(request.URL.Path, "/api/commerce/") {
		s.publicCommerce(response, request)
		return
	}
	if (strings.HasPrefix(request.URL.Path, "/api/auth/google/") || strings.HasPrefix(request.URL.Path, "/api/auth/facebook/") || strings.HasPrefix(request.URL.Path, "/api/auth/microsoft/")) || request.URL.Path == "/api/auth/providers" {
		s.googleAuth(response, request)
		return
	}
	if strings.HasPrefix(request.URL.Path, "/api/v1/") {
		s.memberAPI(response, request)
		return
	}
	if strings.HasPrefix(request.URL.Path, "/api/auth/") && !memberRequest(response, request) {
		return
	}
	cleanPath := request.URL.Path
	if cleanPath != "/" {
		cleanPath = strings.TrimSuffix(cleanPath, "/")
	}
	// /404.html is a real file and therefore normally answers 200 when opened
	// directly. It is still an error document: keep it out of search indexes and
	// out of every cache, even when a browser requests it without an error path.
	if routing.IsNotFoundPage(cleanPath) {
		response.Header().Set("X-Robots-Tag", "noindex, follow")
		response.Header().Set("Cache-Control", "no-store")
	}
	adminBase := s.adminBasePath()
	lowerClean := strings.ToLower(cleanPath)
	adminAPIPrefix := adminBase + "/api"
	isCustomAdminAPI := isPathPrefix(lowerClean, adminAPIPrefix)
	isDefaultAdminAPI := isPathPrefix(lowerClean, "/api/admin")
	if isDefaultAdminAPI && adminBase != db.DefaultAdminPath {
		http.NotFound(response, request)
		return
	}
	if isCustomAdminAPI {
		rest := cleanPath[len(adminAPIPrefix):]
		rewrittenPath := "/api/admin" + rest
		cloned := request.Clone(request.Context())
		cloned.URL.Path = rewrittenPath
		cloned.URL.RawPath = ""
		request = cloned
		cleanPath = rewrittenPath
		lowerClean = strings.ToLower(cleanPath)
	}
	isAdminPage := isPathPrefix(lowerClean, adminBase)
	if !strings.HasPrefix(lowerClean, "/api/") && !isAdminPage {
		if s.checkAliasRedirect(response, request) {
			return
		}
		if s.serveConfiguredRedirect(response, request) {
			return
		}
	}
	if (s.frontendDevProxy != nil || s.frontendRoot != "" || s.frontendFS != nil) && isAdminPage {
		s.serveAdminApp(response, request)
		return
	}
	lowerAdminPath := lowerClean
	if strings.HasPrefix(lowerAdminPath, "/api/admin/") {
		response.Header().Set("Cache-Control", "private, no-store")
	}
	if strings.HasPrefix(lowerAdminPath, "/api/admin/") && lowerAdminPath != "/api/admin/login" && lowerAdminPath != "/api/admin/logout" && lowerAdminPath != "/api/admin/setup-status" {
		if !s.authorizeAdminRoute(response, request, lowerAdminPath) {
			return
		}
		s.renewAdminSession(response, request)
		mutation := request.Method == http.MethodPost || request.Method == http.MethodPut || request.Method == http.MethodPatch || request.Method == http.MethodDelete
		if (lowerAdminPath == backupDownloadRoute && request.Method == http.MethodGet) || (lowerAdminPath != backupDownloadRoute && mutation) {
			user, _ := request.Context().Value(contentScopeKey{}).(*AdminUser)
			if user != nil {
				capture := &operationResponse{ResponseWriter: response}
				response = capture
				defer s.recordOperation(user.Username, request, capture)
			}
		}
	}
	if lowerAdminPath == "/api/admin/security" || strings.HasPrefix(lowerAdminPath, "/api/admin/security/") {
		s.adminSecurity(response, request)
		return
	}
	if lowerAdminPath == "/api/admin/geography" || strings.HasPrefix(lowerAdminPath, "/api/admin/geography/") {
		s.adminGeography(response, request)
		return
	}
	if lowerAdminPath == "/api/admin/orders" || strings.HasPrefix(lowerAdminPath, "/api/admin/orders/") {
		s.adminOrders(response, request)
		return
	}
	if lowerAdminPath == "/api/admin/payments" || strings.HasPrefix(lowerAdminPath, "/api/admin/payments/") {
		s.adminPayments(response, request)
		return
	}
	if lowerAdminPath == "/api/admin/mail" || lowerAdminPath == "/api/admin/mail/test" {
		s.adminMail(response, request)
		return
	}
	if lowerAdminPath == "/api/admin/member-login" || strings.HasPrefix(lowerAdminPath, "/api/admin/member-login/") {
		s.adminMemberLogin(response, request)
		return
	}
	if lowerAdminPath == "/api/admin/redirects" || strings.HasPrefix(lowerAdminPath, "/api/admin/redirects/") {
		s.adminRedirects(response, request)
		return
	}
	switch lowerAdminPath {
	case "/api/auth/register":
		s.userRegister(response, request)
	case "/api/auth/login":
		s.userLogin(response, request)
	case "/api/auth/logout":
		s.userLogout(response, request)
	case "/api/auth/session":
		s.userSession(response, request)
	case "/api/admin/setup-status":
		s.adminSetupStatus(response, request)
	case "/api/admin/logs":
		s.adminOperationLogs(response, request)
	case "/api/admin/logins":
		s.adminLoginLogs(response, request)
	case "/api/admin/logs/clear":
		s.adminClearLogs(response, request)
	case "/api/admin/users":
		s.adminUsers(response, request)
	case "/api/admin/site-users":
		s.adminSiteUsers(response, request)
	case "/api/admin/member-groups":
		s.adminMemberGroups(response, request)
	case "/api/admin/groups":
		s.adminGroups(response, request)
	case "/api/admin/update/check":
		s.adminUpdateCheck(response, request)
	case "/api/admin/update":
		s.adminUpdate(response, request)
	case "/api/admin/publish":
		s.adminPublish(response, request)
	case "/api/admin/publish/content":
		s.adminPublishContent(response, request)
	case "/api/admin/publish/indexes":
		s.adminPublishIndexes(response, request)
	case "/api/admin/publish/llms":
		s.adminLLMS(response, request)
	case "/api/admin/publish/sitemap":
		s.adminSitemap(response, request)
	case "/api/health":
		s.health(response, request)
	case "/api/admin/login":
		s.adminLogin(response, request)
	case "/api/admin/logout":
		s.adminLogout(response, request)
	case "/api/admin/session":
		s.adminSession(response, request)
	case adminSettingsRoute:
		s.adminSettings(response, request)
	case "/api/admin/stats":
		s.adminStats(response, request)
	case "/api/admin/access-logs":
		s.adminAccessLogs(response, request)
	case "/api/admin/access-logs/errors":
		s.adminAccessLogErrors(response, request)
	case "/api/admin/access-logs/pages":
		s.adminAccessLogPages(response, request)
	case "/api/admin/access-logs/geo":
		s.adminAccessLogGeo(response, request)
	case accessLogClearRoute:
		s.adminAccessLogClear(response, request)
	case "/api/admin/content":
		s.adminContent(response, request)
	case "/api/admin/content/image-preview":
		s.adminContentImagePreview(response, request)
	case contentEditorSchemaRoute:
		s.adminContentEditorSchema(response, request)
	case "/api/admin/media":
		s.adminMedia(response, request)
	case mediaCleanupRoute:
		s.adminMediaCleanup(response, request)
	case mediaMigrationRoute:
		s.adminMediaMigration(response, request)
	case "/api/admin/media-storage", "/api/admin/media-storage/test":
		s.adminMediaStorage(response, request, lowerAdminPath == "/api/admin/media-storage/test")
	case databaseBackupRoute, databaseBackupRoute + "/test", databaseBackupRoute + "/run", backupObjectsRoute, backupDownloadRoute:
		s.adminDatabaseBackup(response, request, lowerAdminPath)
	case "/api/admin/messages", "/api/admin/feedback":
		s.adminFeedbacks(response, request)
	case "/api/admin/messages/webhook", "/api/admin/feedback/webhook":
		s.adminMessageWebhook(response, request)
	case "/api/admin/messages/webhook/test", "/api/admin/feedback/webhook/test":
		s.adminMessageWebhookTest(response, request)
	case "/api/admin/notifications":
		s.adminNotifications(response, request)
	case "/api/admin/feedback/batch-delete":
		s.adminFeedbackBatchDelete(response, request)
	case "/api/admin/feedback-classes":
		s.adminFeedbackClasses(response, request)
	case "/api/admin/feedback-fields":
		s.adminFeedbackFields(response, request)
	case "/api/admin/model-tables":
		s.adminModelTables(response, request)
	case "/api/admin/model-fields":
		s.adminModelFields(response, request)
	case "/api/admin/models":
		s.adminModels(response, request)
	case "/api/admin/categories":
		s.adminCategories(response, request)
	case categoryEditorOptionsRoute:
		s.adminCategoryEditorOptions(response, request)
	case "/api/admin/sites":
		s.adminSites(response, request)
	case siteOptionsRoute:
		s.adminSiteOptions(response, request)
	case "/api/admin/site-settings":
		s.adminSiteSettings(response, request)
	case "/api/admin/languages":
		s.adminLanguages(response, request)
	case "/api/admin/languages/contact-cards":
		s.adminContactCards(response, request)
	case "/api/admin/api-keys":
		s.adminApiKeys(response, request)
	case "/api/admin/theme/activate":
		s.adminThemeActivate(response, request)
	case "/api/admin/template/activate", "/api/admin/templates/activate":
		s.adminThemeActivate(response, request)
	case "/api/admin/theme/import":
		s.adminThemeImport(response, request)
	case "/api/admin/template/import", "/api/admin/templates/import":
		s.adminThemeImport(response, request)
	case "/api/admin/theme/export":
		s.adminThemeExport(response, request)
	case "/api/admin/template/export", "/api/admin/templates/export":
		s.adminThemeExport(response, request)
	case "/api/admin/theme/files", "/api/admin/template/files", "/api/admin/templates/files":
		s.adminThemeFiles(response, request)
	case "/api/admin/theme/label-templates":
		s.adminThemeLabelTemplates(response, request)
	case "/api/admin/template/label-templates", "/api/admin/templates/label-templates":
		s.adminThemeLabelTemplates(response, request)
	case "/api/admin/theme/label-categories":
		s.adminThemeLabelCategories(response, request)
	case "/api/admin/template/label-categories", "/api/admin/templates/label-categories":
		s.adminThemeLabelCategories(response, request)
	case "/api/admin/theme":
		s.adminTheme(response, request)
	case "/api/admin/template", "/api/admin/templates":
		s.adminTheme(response, request)
	case "/api/search":
		s.searchJSON(response, request)
	case "/api/content":
		s.contentJSON(response, request)
	case "/api/messages", "/api/feedback":
		s.feedbackSubmit(response, request)
	case "/api/captcha", "/api/captcha/slide":
		s.captchaSlide(response, request)
	case "/api/captcha/check":
		s.captchaCheck(response, request)
	case searchRedirectPath:
		target := "/search.html"
		if request.URL.RawQuery != "" {
			target += "?" + request.URL.RawQuery
		}
		http.Redirect(response, request, target, http.StatusSeeOther)
	default:
		lowerPath := strings.ToLower(cleanPath)
		if strings.HasPrefix(lowerPath, "/api/admin/content/") {
			s.adminContentItem(response, request, cleanPath[len("/api/admin/content/"):])
			return
		}
		if strings.HasPrefix(lowerPath, "/api/admin/media/") {
			s.adminMediaItem(response, request, cleanPath[len("/api/admin/media/"):])
			return
		}
		if strings.HasPrefix(lowerPath, "/api/admin/messages/") {
			s.adminFeedbackItem(response, request, cleanPath[len("/api/admin/messages/"):])
			return
		}
		if strings.HasPrefix(lowerPath, "/api/admin/feedback/") {
			s.adminFeedbackItem(response, request, cleanPath[len("/api/admin/feedback/"):])
			return
		}
		if strings.HasPrefix(lowerPath, "/api/admin/feedback-classes/") {
			s.adminFeedbackClassItem(response, request, cleanPath[len("/api/admin/feedback-classes/"):])
			return
		}
		if strings.HasPrefix(lowerPath, "/api/admin/feedback-fields/") {
			s.adminFeedbackFieldItem(response, request, cleanPath[len("/api/admin/feedback-fields/"):])
			return
		}
		if strings.HasPrefix(lowerPath, "/api/admin/model-tables/") {
			s.adminModelTableItem(response, request, cleanPath[len("/api/admin/model-tables/"):])
			return
		}
		if strings.HasPrefix(lowerPath, "/api/admin/model-fields/") {
			s.adminModelFieldItem(response, request, cleanPath[len("/api/admin/model-fields/"):])
			return
		}
		if strings.HasPrefix(lowerPath, "/api/admin/models/") {
			s.adminModelItem(response, request, cleanPath[len("/api/admin/models/"):])
			return
		}
		if strings.HasPrefix(lowerPath, "/api/admin/sites/") {
			s.adminSiteItem(response, request, cleanPath[len("/api/admin/sites/"):])
			return
		}
		if strings.HasPrefix(lowerPath, "/api/admin/categories/") {
			s.adminCategory(response, request, cleanPath[len("/api/admin/categories/"):])
			return
		}
		if strings.HasPrefix(lowerPath, "/api/admin/languages/") {
			s.adminLanguageItem(response, request, cleanPath[len("/api/admin/languages/"):])
			return
		}
		if strings.HasPrefix(lowerPath, "/api/admin/api-keys/") {
			s.adminApiKeyRoute(response, request, cleanPath[len("/api/admin/api-keys/"):])
			return
		}
		if strings.HasPrefix(lowerPath, "/api/admin/theme/assignments/") {
			s.adminThemeAssignment(response, request, cleanPath[len("/api/admin/theme/assignments/"):])
			return
		}
		for _, prefix := range []string{"/api/admin/template/assignments/", "/api/admin/templates/assignments/"} {
			if strings.HasPrefix(lowerPath, prefix) {
				s.adminThemeAssignment(response, request, cleanPath[len(prefix):])
				return
			}
		}
		if strings.HasPrefix(lowerPath, "/api/admin/theme/label-templates/") {
			s.adminThemeLabelTemplate(response, request, cleanPath[len("/api/admin/theme/label-templates/"):])
			return
		}
		for _, prefix := range []string{"/api/admin/template/label-templates/", "/api/admin/templates/label-templates/"} {
			if strings.HasPrefix(lowerPath, prefix) {
				s.adminThemeLabelTemplate(response, request, cleanPath[len(prefix):])
				return
			}
		}
		if strings.HasPrefix(lowerPath, "/api/admin/theme/label-categories/") {
			s.adminThemeLabelCategory(response, request, cleanPath[len("/api/admin/theme/label-categories/"):])
			return
		}
		for _, prefix := range []string{"/api/admin/template/label-categories/", "/api/admin/templates/label-categories/"} {
			if strings.HasPrefix(lowerPath, prefix) {
				s.adminThemeLabelCategory(response, request, cleanPath[len(prefix):])
				return
			}
		}
		if strings.HasPrefix(strings.ToLower(cleanPath), "/api/content/") {
			s.contentJSONItem(response, request, cleanPath[len("/api/content/"):])
			return
		}
		s.staticFile(response, request)
	}
}

func (s *Server) health(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(response)
		return
	}
	siteID, err := s.resolvePublicSiteID(request)
	if err != nil {
		http.Error(response, err.Error(), http.StatusForbidden)
		return
	}
	var contentCount int64
	if err := s.readDB().QueryRowContext(request.Context(), `SELECT COUNT(*) FROM "gocms_content" WHERE "site_id" = ?`, siteID).Scan(&contentCount); err != nil {
		http.Error(response, "database error", http.StatusInternalServerError)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"ok":       true,
		"database": "sqlite",
		"contents": contentCount,
	})
}

func (s *Server) searchJSON(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(response)
		return
	}
	siteID, _ := s.resolvePublicSiteID(request)

	query := strings.TrimSpace(request.URL.Query().Get("q"))
	lang := strings.TrimSpace(request.URL.Query().Get("lang"))
	page := positiveInt(request.URL.Query().Get("page"), 1)
	pageSize := min(positiveInt(request.URL.Query().Get("page_size"), 20), maxPublicContentPageSize)
	ctx := request.Context()

	err := s.serveCachedPublicJSON(response, ctx, siteID, "search", lang, query, page, pageSize, func() (ContentPage, error) {
		result, qErr := s.queryContent(ctx, siteID, query, 0, false, lang, page, pageSize, true)
		if qErr != nil {
			return ContentPage{}, qErr
		}
		if uErr := s.populateContentURLs(ctx, &result); uErr != nil {
			return ContentPage{}, errContentRoute
		}
		return result, nil
	})
	if err != nil {
		if errors.Is(err, errContentRoute) {
			http.Error(response, "content route error", http.StatusInternalServerError)
			return
		}
		http.Error(response, "database error", http.StatusInternalServerError)
	}
}

func (s *Server) messages(response http.ResponseWriter, request *http.Request) {
	s.feedbackSubmit(response, request)
}

func staticPathBlocked(lowerPath string) bool {
	privatePath := path.Clean("/" + strings.ReplaceAll(lowerPath, `\`, "/"))
	if privatePath == "/assets/theme" || strings.HasPrefix(privatePath, "/assets/theme/") || strings.Contains(privatePath, "/themes/") || strings.HasSuffix(privatePath, "/themes") {
		return true
	}
	for _, blocked := range []string{"/database", "/data", "/cmd", "/internal", "/.git"} {
		if strings.HasPrefix(lowerPath, blocked) {
			return true
		}
	}
	return false
}

func (s *Server) staticFile(response http.ResponseWriter, request *http.Request) {
	if staticPathBlocked(strings.ToLower(request.URL.Path)) {
		http.NotFound(response, request)
		return
	}
	clean := path.Clean("/" + request.URL.Path)
	if strings.Contains(clean, "/../") || clean == "/.." {
		http.NotFound(response, request)
		return
	}
	if s.serveResource(response, request) {
		return
	}

	if s.database != nil {
		// Match resource/API routing: configured domains take precedence, while
		// unmatched local hosts can carry an explicit development site selector.
		siteID, err := s.resolvePublicSiteID(request)
		if err != nil {
			http.Error(response, err.Error(), http.StatusForbidden)
			return
		}
		matched, err := s.lookupSiteByID(request.Context(), siteID)
		if err != nil || matched == nil {
			http.NotFound(response, request)
			return
		}
		// Host resolution carries the standalone language's configured output
		// directory. Reloading only by site ID would discard that directory.
		if hostSite, hostErr := s.lookupSiteByHost(request.Context(), requestHost(request)); hostErr == nil && hostSite != nil && hostSite.ID == siteID {
			matched = hostSite
		}
		if matched != nil {
			if matched.Status != "active" {
				http.Error(response, "站点已停用", http.StatusForbidden)
				return
			}
			relPath := strings.TrimPrefix(clean, "/")
			if relPath == "" {
				relPath = "index.html"
			}
			// Resolve through the same ordered directory list used by the 404
			// handler. The default site may fall back to siteRoot, and a missing
			// per-site output directory must not turn an existing siteRoot file
			// (including /404.html itself) into a 404 response.
			siteDirs := s.siteServingDirs(matched)
			for _, siteDir := range siteDirs {
				targetFile := filepath.Join(siteDir, filepath.FromSlash(relPath))
				if stat, err := os.Stat(targetFile); err == nil {
					if !stat.IsDir() || fileExistsInDir(targetFile, "index.html") {
						if !stat.IsDir() && path.Ext(relPath) == "" {
							response.Header().Set("Content-Type", "text/html; charset=utf-8")
						}
						http.FileServer(http.Dir(siteDir)).ServeHTTP(response, request)
						return
					}
				}
			}
			if s.legacyLanguagePrefixRedirect(response, request, matched) {
				return
			}
			if s.serveRegexRedirect(response, request, siteID, siteDirs, clean) {
				return
			}
			if s.serveSiteNotFound(response, request, matched, relPath) {
				return
			}
			if !matched.IsDefault && matched.ID > 1 {
				// Non-default sub-sites must never fall through to default site's files in siteRoot
				http.NotFound(response, request)
				return
			}
		}
	}

	s.fileServe.ServeHTTP(response, request)
}

func fileExistsInDir(dir, name string) bool {
	stat, err := os.Stat(filepath.Join(dir, name))
	return err == nil && !stat.IsDir()
}

// serveSiteNotFound answers a request whose file does not exist with the 404
// page the generator wrote for that site, preferring the language directory the
// request was aimed at (/es/... uses es/404.html). It reports whether a page was
// served; the caller falls back to the plain text 404 otherwise. API paths keep
// the plain response so callers never receive HTML.
func (s *Server) serveSiteNotFound(response http.ResponseWriter, request *http.Request, site *db.Site, relPath string) bool {
	if strings.HasPrefix(strings.ToLower(request.URL.Path), "/api/") {
		return false
	}
	prefix := ""
	if segments := strings.Split(relPath, "/"); len(segments) > 1 && segments[0] != "" && segments[0] != ".." {
		prefix = segments[0]
	}
	for _, dir := range s.siteServingDirs(site) {
		candidates := make([]string, 0, 2)
		if prefix != "" {
			candidates = append(candidates, filepath.Join(dir, filepath.FromSlash(prefix), "404.html"))
		}
		candidates = append(candidates, filepath.Join(dir, "404.html"))
		for _, candidate := range candidates {
			page, err := os.ReadFile(candidate)
			if err != nil || len(page) == 0 {
				continue
			}
			response.Header().Set("Content-Type", "text/html; charset=utf-8")
			response.WriteHeader(http.StatusNotFound)
			_, _ = response.Write(page)
			return true
		}
	}
	return false
}

func positiveInt(value string, fallback int) int {
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 1 {
		return fallback
	}
	return parsed
}

func nonNegativeInt(value string, fallback int) int {
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 0 {
		return fallback
	}
	return parsed
}

func parseIntOrZero(value string) int64 {
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil || parsed < 0 {
		return 0
	}
	return parsed
}

func boolQuery(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true":
		return true
	}
	return false
}

func methodNotAllowed(response http.ResponseWriter) {
	response.Header().Set("Allow", "GET, POST")
	http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
}

func writeJSON(response http.ResponseWriter, status int, value any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(value)
}

func (s *Server) shouldRedirectAlias(site *db.Site, reqHost string) (string, bool) {
	if site == nil || !site.RedirectAliases || site.Domain == "" {
		return "", false
	}
	primary := db.NormalizeDomain(site.Domain)
	normalizedReq := db.NormalizeDomain(reqHost)
	if normalizedReq == "" || normalizedReq == primary {
		return "", false
	}
	for _, alias := range site.Aliases {
		normAlias := db.NormalizeDomain(alias)
		if normAlias == normalizedReq || (strings.HasPrefix(alias, "*.") && db.MatchHostPattern(alias, normalizedReq)) {
			return site.Domain, true
		}
	}
	return "", false
}

func (s *Server) checkAliasRedirect(response http.ResponseWriter, request *http.Request) bool {
	if s.database == nil || (request.Method != http.MethodGet && request.Method != http.MethodHead) {
		return false
	}
	reqHost := requestHost(request)
	matched, err := s.lookupSiteByHost(request.Context(), reqHost)
	if err != nil || matched == nil {
		return false
	}
	if primaryDomain, ok := s.shouldRedirectAlias(matched, reqHost); ok {
		origin := db.PublicOrigin(primaryDomain)
		if origin == "" {
			return false
		}
		if !strings.Contains(primaryDomain, "://") {
			origin = requestScheme(request) + strings.TrimPrefix(origin, "https")
		}
		uri := request.URL.RequestURI()
		if uri == "" {
			uri = "/"
		}
		http.Redirect(response, request, origin+uri, http.StatusMovedPermanently)
		return true
	}
	return false
}
