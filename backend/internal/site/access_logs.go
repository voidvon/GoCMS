package site

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gocms/internal/db"
	"gocms/internal/security"
)

// Public access statistics. Every row is bound to a site, so the dashboard and
// the access log viewer can only ever read the rows of the active site.
//
// Successful static asset requests are ignored on purpose (a single page view
// pulls dozens of files); errors are always kept, including asset errors such
// as a missing stylesheet or image, because those are exactly the problems the
// dashboard is meant to surface.
const (
	defaultAccessLogRetentionDays = 3
	accessLogCleanupInterval      = 30 * time.Minute
	accessLogCleanupBatchSize     = 200
	accessLogCleanupBatchTimeout  = 2 * time.Second
	accessLogCleanupBatchPause    = 250 * time.Millisecond
	accessLogCleanupRetryPause    = time.Second
	accessLogCleanupRecoveryRuns  = 8
	accessLogTimestampLayout      = "2006-01-02 15:04:05"
	accessLogSiteCacheTTL         = 5 * time.Minute
	accessLogSiteCacheLimit       = 64
	accessLogQueryLimit           = 200
	accessLogDefaultPageSize      = 30
	accessLogMaxPageSize          = 200
	accessLogTopPagesLimit        = 10
	accessLogTopErrorsLimit       = 30
)

// accessLogCacheEntry caches host → site resolution plus the domains that
// belong to that site (used to tell internal from external referers).
type accessLogCacheEntry struct {
	siteID  int64
	domains map[string]bool
	site    *db.Site
}

type accessLogConfig struct {
	location      *time.Location
	retentionDays int
	mu            sync.RWMutex
	refreshedAt   time.Time
	hosts         map[string]accessLogCacheEntry
	referers      map[string]int64
	referersAt    time.Time
}

func newAccessLogConfig() *accessLogConfig {
	return &accessLogConfig{
		location:      time.Local,
		retentionDays: defaultAccessLogRetentionDays,
		hosts:         map[string]accessLogCacheEntry{},
		referers:      map[string]int64{},
	}
}

// ConfigureAccessLogs sets the day boundary location and the retention window
// used by the public access log.
func (s *Server) ConfigureAccessLogs(location *time.Location, retentionDays int) {
	if s == nil || s.accessLogs == nil {
		return
	}
	if location == nil {
		location = time.Local
	}
	if retentionDays < 1 {
		retentionDays = defaultAccessLogRetentionDays
	}
	s.accessLogs.mu.Lock()
	s.accessLogs.location = location
	s.accessLogs.retentionDays = retentionDays
	s.accessLogs.mu.Unlock()
	s.dashboardStats.invalidate(0)
}

func (c *accessLogConfig) retention() int {
	if c == nil {
		return defaultAccessLogRetentionDays
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.retentionDays < 1 {
		return defaultAccessLogRetentionDays
	}
	return c.retentionDays
}

func (c *accessLogConfig) cutoff() string {
	return time.Now().UTC().AddDate(0, 0, -c.retention()).Format(accessLogTimestampLayout)
}

func (c *accessLogConfig) loc() *time.Location {
	if c == nil {
		return time.Local
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.location == nil {
		return time.Local
	}
	return c.location
}

func (c *accessLogConfig) dayKey(t time.Time) string {
	return t.In(c.loc()).Format("2006-01-02")
}

// formatVisited returns the stored UTC timestamp as an unambiguous instant.
// The admin frontend renders it in the browser time zone, so the value must
// never be pre-formatted into the server zone.
func (c *accessLogConfig) formatVisited(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := time.ParseInLocation(accessLogTimestampLayout, trimmed, time.UTC)
	if err != nil {
		return trimmed
	}
	return parsed.UTC().Format(time.RFC3339)
}

// accessResponse captures the status code and content type of a public
// response and applies the CMS-wide error policy: errors are never cacheable
// and HTML errors are not indexable. Successful responses pass through
// unchanged so http.ServeContent / http.FileServer keep their semantics.
type accessResponse struct {
	http.ResponseWriter
	status      int
	contentType string
}

func (w *accessResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *accessResponse) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	// Errors must never inherit the long-lived cache policy of successful
	// static assets. Otherwise a file that is uploaded after a 404 was cached
	// can keep returning the stale 404 for hours (or days, depending on the
	// reverse proxy). 404 HTML is also explicitly non-indexable, independent
	// of whether the active theme remembered to emit the right meta tags.
	if status >= http.StatusBadRequest {
		w.Header().Set("Cache-Control", "no-store")
		if strings.HasPrefix(strings.ToLower(w.Header().Get("Content-Type")), "text/html") {
			w.Header().Set("X-Robots-Tag", "noindex, follow")
		}
	}
	w.status = status
	w.contentType = w.Header().Get("Content-Type")
	w.ResponseWriter.WriteHeader(status)
}

func (w *accessResponse) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}

func (s *Server) accessLogMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		capture := &accessResponse{ResponseWriter: response}
		defer s.recordAccessLog(request, capture)
		next.ServeHTTP(capture, request)
	})
}

func (s *Server) recordAccessLog(request *http.Request, result *accessResponse) {
	if s == nil || s.accessLogDB() == nil || s.accessLogs == nil || request == nil || result == nil {
		return
	}
	if request.Method != http.MethodGet {
		return
	}
	path := request.URL.Path
	if path == "" {
		path = "/"
	}
	lowerPath := strings.ToLower(path)
	adminBase := s.adminBasePath()
	if strings.HasPrefix(lowerPath, "/api/") || isPathPrefix(lowerPath, adminBase) {
		return
	}
	status := result.status
	if status == 0 {
		status = http.StatusOK
	}
	contentType := strings.TrimSpace(result.contentType)
	isPage := strings.HasPrefix(strings.ToLower(contentType), "text/html")
	kind := "page"
	switch {
	case status >= http.StatusBadRequest:
		// Broken URLs, including missing assets, are always kept.
		kind = "error"
	case status >= http.StatusMultipleChoices:
		// Redirects are not page views.
		return
	case !isPage:
		// Successful static assets are noise; only HTML pages are counted.
		return
	}
	geo := accessLogGeoFromRequest(request)
	event := accessLogEvent{
		host: accessLogField(accessLogRequestHost(request), 1024), path: accessLogField(path, 8192),
		query:  accessLogField(request.URL.RawQuery, accessLogQueryLimit),
		method: request.Method, contentType: accessLogField(contentType, 256), kind: kind, status: status,
		ip: clientIP(request), countryCode: geo.countryCode, region: geo.region, city: geo.city,
		referer:   accessLogField(strings.TrimSpace(request.Referer()), 8192),
		userAgent: accessLogField(strings.TrimSpace(request.UserAgent()), 2048),
		fetchSite: accessLogField(strings.TrimSpace(request.Header.Get("Sec-Fetch-Site")), 32), visited: time.Now(),
	}
	if s.accessLogWriter != nil {
		s.accessLogWriter.enqueue(event)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if args := s.accessLogEventArgs(ctx, event); args != nil {
		if _, err := s.accessLogDB().ExecContext(ctx, insertAccessLog, args...); err != nil {
			log.Printf("record access log: %v", err)
		}
	}
}

// accessLogSite resolves the public site for a request and returns the set of
// hosts that belong to it. Results are cached briefly so that logging costs at
// most one lookup per host per cache window.
func (s *Server) accessLogSite(ctx context.Context, requestDomain string) (int64, map[string]bool, *db.Site) {
	host := normalizeAccessLogHost(requestDomain)
	cache := s.accessLogs
	if cache == nil {
		return 0, nil, nil
	}
	if host != "" {
		cache.mu.RLock()
		entry, ok := cache.hosts[host]
		fresh := time.Since(cache.refreshedAt) < accessLogSiteCacheTTL
		cache.mu.RUnlock()
		if ok && fresh {
			return entry.siteID, entry.domains, entry.site
		}
	}

	site, err := db.GetSiteByHost(ctx, s.readDB(), host)
	if errors.Is(err, sql.ErrNoRows) {
		site, err = db.GetDefaultSite(ctx, s.readDB())
	}
	if err != nil || site == nil {
		return 0, nil, nil
	}
	domains := map[string]bool{}
	if normalized := normalizeAccessLogHost(site.Domain); normalized != "" {
		domains[normalized] = true
	}
	for _, alias := range site.Aliases {
		if normalized := normalizeAccessLogHost(alias); normalized != "" {
			domains[normalized] = true
		}
	}
	if host == "" {
		host = normalizeAccessLogHost(site.Domain)
	}
	if host != "" {
		cache.mu.Lock()
		if cache.hosts == nil || time.Since(cache.refreshedAt) >= accessLogSiteCacheTTL || len(cache.hosts) >= accessLogSiteCacheLimit {
			cache.hosts = map[string]accessLogCacheEntry{}
			cache.refreshedAt = time.Now()
		}
		cache.hosts[host] = accessLogCacheEntry{siteID: site.ID, domains: domains, site: site}
		cache.mu.Unlock()
	}
	return site.ID, domains, site
}

// accessLogRefererSiteID resolves the site owning a referer host. Unlike the
// request host lookup it never falls back to the default site: an unknown host
// must stay unknown so that external referers are not counted as internal.
func (s *Server) accessLogRefererSiteID(ctx context.Context, host string) int64 {
	cache := s.accessLogs
	if cache == nil || host == "" {
		return 0
	}
	cache.mu.RLock()
	resolved, ok := cache.referers[host]
	fresh := time.Since(cache.referersAt) < accessLogSiteCacheTTL
	cache.mu.RUnlock()
	if ok && fresh {
		return resolved
	}

	var siteID int64
	site, err := db.GetSiteByHost(ctx, s.readDB(), host)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0
	}
	if site != nil {
		siteID = site.ID
	}

	cache.mu.Lock()
	if cache.referers == nil || time.Since(cache.referersAt) >= accessLogSiteCacheTTL || len(cache.referers) >= accessLogSiteCacheLimit {
		cache.referers = map[string]int64{}
		cache.referersAt = time.Now()
	}
	cache.referers[host] = siteID
	cache.mu.Unlock()
	return siteID
}

func normalizeAccessLogHost(value string) string {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		if parsed, err := url.Parse(trimmed); err == nil {
			trimmed = parsed.Host
		}
	}
	if index := strings.Index(trimmed, "/"); index >= 0 {
		trimmed = trimmed[:index]
	}
	trimmed = strings.TrimSuffix(trimmed, ".")
	if host, port, err := splitHostPortLoose(trimmed); err {
		trimmed = host
		_ = port
	}
	// Keep the configured hostname intact, just as public routing does.
	// Stripping www can miss a site's domain and assign its traffic to the
	// default site, or merge two distinct hosts in the ownership caches.
	return trimmed
}

func splitHostPortLoose(value string) (string, string, bool) {
	index := strings.LastIndex(value, ":")
	if index < 0 {
		return value, "", false
	}
	port := value[index+1:]
	if port == "" {
		return value, "", false
	}
	for _, digit := range port {
		if digit < '0' || digit > '9' {
			return value, "", false
		}
	}
	return value[:index], port, true
}

func refererHostName(referer string) string {
	if strings.TrimSpace(referer) == "" {
		return ""
	}
	parsed, err := url.Parse(referer)
	if err != nil {
		return ""
	}
	return normalizeAccessLogHost(parsed.Host)
}

// accessLogRequestHost is the display form of the requested domain. It keeps
// the www prefix and the actual alias, because
// the dashboard must distinguish www.example.com, example.com and a standalone
// language domain that all belong to the same site.
func accessLogRequestHost(request *http.Request) string {
	value := strings.ToLower(strings.TrimSpace(requestHost(request)))
	if value == "" {
		return ""
	}
	if host, _, ok := splitHostPortLoose(value); ok {
		value = host
	}
	return strings.TrimSuffix(value, ".")
}

// classifyAccessLogReferer separates a real navigation from a spoofed or
// synthetic Referer header. The old implementation trusted any host that
// belonged to the site, so scanners could label "/.aws/credentials" as an
// internal link by pointing Referer at the same path. We now require both a
// same-site host and, for error responses, an actual HTML page on disk. When a
// browser supplies Sec-Fetch-Site, cross-site/none are honoured as well.
//
// Successful page views skip the filesystem check: they are not part of the
// broken-link dashboard and the extra stat on every request would be wasteful.
func (s *Server) classifyAccessLogReferer(ctx context.Context, requestDomain, fetchSite string, site *db.Site, siteID int64, domains map[string]bool, refererHost, referer string, status int) string {
	if refererHost == "" {
		return "none"
	}
	fetchSite = strings.ToLower(fetchSite)
	if fetchSite == "cross-site" {
		return "external"
	}
	internalHost := refererHost == normalizeAccessLogHost(requestDomain) || domains[refererHost]
	if !internalHost && s.accessLogRefererSiteID(ctx, refererHost) != siteID {
		return "external"
	}
	if fetchSite == "none" {
		return "none"
	}
	if status >= http.StatusBadRequest && !s.refererPageServed(site, referer) {
		// Keep the row for diagnostics, but do not let it inflate the
		// "internal dead links" KPI. It will be shown as an invalid referer.
		return "invalid"
	}
	return "internal"
}

func (s *Server) refererPageServed(site *db.Site, referer string) bool {
	parsed, err := url.Parse(strings.TrimSpace(referer))
	if err != nil {
		return false
	}
	if parsed.Path == "" {
		parsed.Path = "/"
	}
	dirs := s.siteServingDirs(site)
	if len(dirs) == 0 {
		return false
	}
	return s.pageServed(dirs, parsed.Path)
}

// pageServed is pathServed with a page-only contract: assets, XML, JSON and
// other non-HTML files are valid files but are not pages a visitor can navigate
// from. Directory URLs are accepted when they contain index.html.
func (s *Server) pageServed(dirs []string, urlPath string) bool {
	relative := strings.Trim(path.Clean("/"+strings.ReplaceAll(urlPath, `\`, "/")), "/")
	if relative == "" || relative == "." {
		relative = "index.html"
	}
	extension := strings.ToLower(path.Ext(relative))
	for _, dir := range dirs {
		target := filepath.Join(dir, filepath.FromSlash(relative))
		if stat, err := os.Stat(target); err == nil {
			if stat.IsDir() {
				if fileExistsInDir(target, "index.html") {
					return true
				}
				continue
			}
			// Only HTML files are navigation pages. Check the extension after
			// the stat so a directory such as /release-1.2/ still works.
			return extension == "" || extension == ".html" || extension == ".htm"
		}
		if fileExistsInDir(target, "index.html") {
			return true
		}
	}
	return false
}

// userAgentInfo is a coarse, provider-independent classification used for
// filtering; it deliberately avoids site specific rules.
type userAgentInfo struct {
	Kind   string
	Label  string
	Device string
}

type accessLogAgentPattern struct {
	match string
	kind  string
	label string
}

var accessLogCrawlerBackfillPatterns = []accessLogAgentPattern{
	{"sitelinkdiscovery/", "bot", "SiteLinkDiscovery"},
	{"cortex-xpanse/scanning-activity", "bot", "Cortex Xpanse"},
	{"infinitdoccontactfinder/", "bot", "InfinitDocContactFinder"},
	{"domain-wordpress-checker/", "bot", "Domain WordPress Checker"},
	{"turnitin (", "bot", "Turnitin"},
}

var accessLogAgentPatterns = append([]accessLogAgentPattern{
	{"googlebot", "bot", "Googlebot"},
	{"google-inspectiontool", "bot", "Google Inspection"},
	{"googleother", "bot", "GoogleOther"},
	{"storebot-google", "bot", "Google StoreBot"},
	{"apis-google", "bot", "Google APIs"},
	{"mediapartners-google", "bot", "Google AdSense"},
	{"adsbot-google", "bot", "Google AdsBot"},
	{"bingbot", "bot", "Bingbot"},
	{"bingpreview", "bot", "Bing Preview"},
	{"msnbot", "bot", "MSN Bot"},
	{"duckduckbot", "bot", "DuckDuckBot"},
	{"baiduspider", "bot", "Baiduspider"},
	{"sogou", "bot", "Sogou Spider"},
	{"360spider", "bot", "360Spider"},
	{"haosouspider", "bot", "Haosou Spider"},
	{"bytespider", "bot", "ByteSpider"},
	{"petalbot", "bot", "PetalBot"},
	{"yandex", "bot", "Yandex Bot"},
	{"applebot", "bot", "Applebot"},
	{"ahrefsbot", "bot", "AhrefsBot"},
	{"semrushbot", "bot", "SemrushBot"},
	{"mj12bot", "bot", "MJ12bot"},
	{"dotbot", "bot", "DotBot"},
	{"dataforseobot", "bot", "DataForSeo"},
	{"serpstatbot", "bot", "SerpstatBot"},
	{"gptbot", "bot", "GPTBot"},
	{"chatgpt-user", "bot", "ChatGPT-User"},
	{"claudebot", "bot", "ClaudeBot"},
	{"anthropic-ai", "bot", "Anthropic"},
	{"ccbot", "bot", "CCBot"},
	{"perplexitybot", "bot", "PerplexityBot"},
	{"amazonbot", "bot", "Amazonbot"},
	{"facebookexternalhit", "bot", "Facebook"},
	{"facebookcatalog", "bot", "Facebook Catalog"},
	{"twitterbot", "bot", "Twitterbot"},
	{"linkedinbot", "bot", "LinkedInBot"},
	{"telegrambot", "bot", "TelegramBot"},
	{"whatsapp", "bot", "WhatsApp"},
	{"slackbot", "bot", "Slackbot"},
	{"discordbot", "bot", "Discordbot"},
	{"embedly", "bot", "Embedly"},
	{"pinterest", "bot", "Pinterest"},
	{"uptimerobot", "bot", "UptimeRobot"},
	{"pingdom", "bot", "Pingdom"},
	{"statuscake", "bot", "StatusCake"},
	{"site24x7", "bot", "Site24x7"},
	{"newrelicpinger", "bot", "New Relic"},
	{"nagios", "bot", "Nagios"},
	{"zabbix", "bot", "Zabbix"},
	{"check_http", "bot", "Monitoring"},
	{"headlesschrome", "tool", "Headless Chrome"},
	{"phantomjs", "tool", "PhantomJS"},
	{"puppeteer", "tool", "Puppeteer"},
	{"playwright", "tool", "Playwright"},
	{"lighthouse", "tool", "Lighthouse"},
	{"pagespeed", "tool", "PageSpeed"},
	{"curl/", "tool", "curl"},
	{"wget", "tool", "wget"},
	{"httpie", "tool", "HTTPie"},
	{"python-requests", "tool", "Python Requests"},
	{"python-urllib", "tool", "Python urllib"},
	{"aiohttp", "tool", "aiohttp"},
	{"httpx", "tool", "httpx"},
	{"go-http-client", "tool", "Go HTTP Client"},
	{"okhttp", "tool", "OkHttp"},
	{"java/", "tool", "Java Client"},
	{"libwww-perl", "tool", "libwww-perl"},
	{"node-fetch", "tool", "node-fetch"},
	{"undici", "tool", "undici"},
	{"axios", "tool", "axios"},
	{"postmanruntime", "tool", "Postman"},
	{"insomnia", "tool", "Insomnia"},
	{"googlesiteverification", "bot", "Site Verification"},
}, accessLogCrawlerBackfillPatterns...)

func summarizeUserAgent(userAgent string) userAgentInfo {
	lower := strings.ToLower(strings.TrimSpace(userAgent))
	if lower == "" {
		return userAgentInfo{Kind: "other", Label: "无 User-Agent", Device: "other"}
	}
	for _, pattern := range accessLogAgentPatterns {
		if strings.Contains(lower, pattern.match) {
			return userAgentInfo{Kind: pattern.kind, Label: pattern.label, Device: "other"}
		}
	}
	for _, keyword := range []string{"bot", "spider", "crawler", "crawl", "slurp", "scrapy", "monitoring"} {
		if strings.Contains(lower, keyword) {
			return userAgentInfo{Kind: "bot", Label: "Unknown Bot", Device: "other"}
		}
	}
	if label := browserLabel(lower); label != "" {
		return userAgentInfo{Kind: "browser", Label: label, Device: deviceKindForAgent(lower)}
	}
	return userAgentInfo{Kind: "other", Label: "未知客户端", Device: deviceKindForAgent(lower)}
}

func browserLabel(lower string) string {
	switch {
	case strings.Contains(lower, "edg/"):
		return "Edge " + versionAfter(lower, "edg/")
	case strings.Contains(lower, "opr/"), strings.Contains(lower, "opera"):
		return "Opera"
	case strings.Contains(lower, "firefox/"):
		return "Firefox " + versionAfter(lower, "firefox/")
	case strings.Contains(lower, "chrome/"):
		return "Chrome " + versionAfter(lower, "chrome/")
	case strings.Contains(lower, "safari/"):
		return "Safari"
	case strings.Contains(lower, "msie"), strings.Contains(lower, "trident"):
		return "Internet Explorer"
	case strings.Contains(lower, "mozilla/"):
		return "浏览器"
	}
	return ""
}

func versionAfter(lower, token string) string {
	index := strings.Index(lower, token)
	if index < 0 {
		return ""
	}
	rest := lower[index+len(token):]
	major := rest
	if dot := strings.IndexAny(rest, " .;)"); dot >= 0 {
		major = rest[:dot]
	}
	return major
}

func deviceKindForAgent(lower string) string {
	switch {
	case strings.Contains(lower, "ipad"), strings.Contains(lower, "tablet"),
		strings.Contains(lower, "kindle"), strings.Contains(lower, "silk/"),
		strings.Contains(lower, "android") && !strings.Contains(lower, "mobile"):
		return "tablet"
	case strings.Contains(lower, "mobi"), strings.Contains(lower, "iphone"), strings.Contains(lower, "ipod"),
		strings.Contains(lower, "windows phone"), strings.Contains(lower, "blackberry"), strings.Contains(lower, "opera mini"):
		return "mobile"
	case strings.Contains(lower, "windows nt"), strings.Contains(lower, "macintosh"), strings.Contains(lower, "mac os x"),
		strings.Contains(lower, "x11"), strings.Contains(lower, "linux"), strings.Contains(lower, "cros"):
		return "desktop"
	}
	return "other"
}

// accessLogGeo holds visitor location hints supplied by a trusted reverse proxy
// or CDN (such as Cloudflare's CF-IPCountry / CF-Region / CF-IPCity headers).
type accessLogGeo struct {
	countryCode string
	region      string
	city        string
}

func firstHeaderValue(request *http.Request, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(request.Header.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

func normalizeAccessLogCountry(raw string) string {
	code := strings.ToUpper(strings.TrimSpace(raw))
	if len(code) != 2 || code == "XX" {
		return ""
	}
	if code == "T1" {
		return code
	}
	if code[0] < 'A' || code[0] > 'Z' || code[1] < 'A' || code[1] > 'Z' {
		return ""
	}
	return code
}

func sanitizeAccessLogGeoLabel(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, raw)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	return accessLogField(cleaned, 128)
}

func accessLogGeoFromRequest(request *http.Request) accessLogGeo {
	if request == nil || !security.FromTrustedProxy(request) {
		return accessLogGeo{}
	}
	country := normalizeAccessLogCountry(firstHeaderValue(request, "CF-IPCountry", "X-Country-Code"))
	if country == "" {
		return accessLogGeo{}
	}
	return accessLogGeo{
		countryCode: country,
		region:      sanitizeAccessLogGeoLabel(firstHeaderValue(request, "CF-Region", "X-Region-Name")),
		city:        sanitizeAccessLogGeoLabel(firstHeaderValue(request, "CF-IPCity", "X-City-Name")),
	}
}

// AccessLogItem is one public request row.
type AccessLogItem struct {
	ID          int64  `json:"id"`
	SiteID      int64  `json:"site_id"`
	Host        string `json:"host"`
	DayKey      string `json:"day_key"`
	Path        string `json:"path"`
	Query       string `json:"query"`
	Method      string `json:"method"`
	Status      int    `json:"status"`
	Kind        string `json:"kind"`
	ContentType string `json:"content_type"`
	IP          string `json:"ip"`
	CountryCode string `json:"country_code"`
	Region      string `json:"region"`
	City        string `json:"city"`
	Referer     string `json:"referer"`
	RefererHost string `json:"referer_host"`
	RefererKind string `json:"referer_kind"`
	UserAgent   string `json:"user_agent"`
	AgentKind   string `json:"agent_kind"`
	AgentLabel  string `json:"agent_label"`
	DeviceKind  string `json:"device_kind"`
	VisitedAt   string `json:"visited_at"`
}

// AccessLogMetrics is the dashboard headline block for one site.
type AccessLogMetrics struct {
	TodayVisits           int64  `json:"today_visits"`
	TodayErrors           int64  `json:"today_errors"`
	RecentVisits          int64  `json:"recent_visits"`
	RecentErrors          int64  `json:"recent_errors"`
	RecentUsers           int64  `json:"recent_users"`
	RecentNewUsers        int64  `json:"recent_new_users"`
	RecentPCUsers         int64  `json:"recent_pc_users"`
	RecentMobileUsers     int64  `json:"recent_mobile_users"`
	TotalErrors           int64  `json:"total_errors"`
	TotalNotFound         int64  `json:"total_404_errors"`
	RecentNotFound        int64  `json:"recent_404_errors"`
	InternalNotFound      int64  `json:"internal_404_errors"`
	InternalNotFoundPaths int64  `json:"internal_404_paths"`
	TotalPages            int64  `json:"total_pages"`
	TotalRequests         int64  `json:"total_requests"`
	RetentionDays         int    `json:"retention_days"`
	DayKey                string `json:"day_key"`
}

// AccessLogPageStat is one row of the popular page ranking.
type AccessLogPageStat struct {
	Path          string `json:"path"`
	Visits        int64  `json:"visits"`
	UniqueIPs     int64  `json:"unique_ips"`
	LastVisitedAt string `json:"last_visited_at"`
}

// AccessLogErrorStat is one grouped error URL, the core "what is broken" list.
type AccessLogErrorStat struct {
	Host            string `json:"host"`
	Path            string `json:"path"`
	Status          int    `json:"status"`
	Hits            int64  `json:"hits"`
	UniqueIPs       int64  `json:"unique_ips"`
	InternalHits    int64  `json:"internal_hits"`
	LastVisitedAt   string `json:"last_visited_at"`
	LastIP          string `json:"last_ip"`
	LastIPBlocked   bool   `json:"last_ip_blocked"`
	LastCountryCode string `json:"last_country_code"`
	LastRegion      string `json:"last_region"`
	LastCity        string `json:"last_city"`
	LastReferer     string `json:"last_referer"`
	LastRefererKind string `json:"last_referer_kind"`
}

// AccessLogGeoCityStat is one city/region breakdown entry inside a country.
type AccessLogGeoCityStat struct {
	Region   string `json:"region"`
	City     string `json:"city"`
	Visits   int64  `json:"visits"`
	Visitors int64  `json:"visitors"`
}

// AccessLogGeoCountryStat is one country row for the world map heatmap.
type AccessLogGeoCountryStat struct {
	CountryCode string                 `json:"country_code"`
	Visits      int64                  `json:"visits"`
	Visitors    int64                  `json:"visitors"`
	TopCities   []AccessLogGeoCityStat `json:"top_cities"`
}

// AccessLogGeoSummary aggregates visitor geography for one site and window.
type AccessLogGeoSummary struct {
	SiteID          int64                     `json:"site_id"`
	Mode            string                    `json:"mode"`
	TotalVisits     int64                     `json:"total_visits"`
	TotalVisitors   int64                     `json:"total_visitors"`
	LocatedVisits   int64                     `json:"located_visits"`
	LocatedVisitors int64                     `json:"located_visitors"`
	UnknownVisits   int64                     `json:"unknown_visits"`
	UnknownVisitors int64                     `json:"unknown_visitors"`
	Countries       []AccessLogGeoCountryStat `json:"countries"`
}

// AccessLogStatusStat is one row of the error status distribution.
type AccessLogStatusStat struct {
	Status int   `json:"status"`
	Hits   int64 `json:"hits"`
}

// AccessLogSummary powers the dashboard cards and the error panels.
type AccessLogSummary struct {
	Metrics         AccessLogMetrics      `json:"metrics"`
	TopPages        []AccessLogPageStat   `json:"top_pages"`
	TopErrors       []AccessLogErrorStat  `json:"top_errors"`
	StatusBreakdown []AccessLogStatusStat `json:"status_breakdown"`
}

// AccessLogFilter is the shared filter set of the dashboard, the log viewer
// and the clear action.
type AccessLogFilter struct {
	Kind        string
	Status      int
	StatusMode  string
	AgentKind   string
	DeviceKind  string
	RefererKind string
	CountryCode string
	Window      string
	Sort        string
	Path        string
	PathPrefix  string
	IP          string
	Search      string
}

func parseAccessLogFilter(values url.Values) AccessLogFilter {
	return AccessLogFilter{
		Kind:        strings.ToLower(strings.TrimSpace(values.Get("kind"))),
		Status:      positiveInt(values.Get("status"), 0),
		StatusMode:  strings.ToLower(strings.TrimSpace(values.Get("status_mode"))),
		AgentKind:   strings.ToLower(strings.TrimSpace(values.Get("agent_kind"))),
		DeviceKind:  strings.ToLower(strings.TrimSpace(values.Get("device_kind"))),
		RefererKind: strings.ToLower(strings.TrimSpace(values.Get("referer_kind"))),
		CountryCode: strings.ToUpper(strings.TrimSpace(values.Get("country_code"))),
		Window:      strings.ToLower(strings.TrimSpace(values.Get("window"))),
		Sort:        strings.ToLower(strings.TrimSpace(values.Get("sort"))),
		Path:        strings.TrimSpace(values.Get("path")),
		PathPrefix:  strings.TrimSpace(values.Get("path_prefix")),
		IP:          strings.TrimSpace(values.Get("ip")),
		Search:      strings.TrimSpace(values.Get("q")),
	}
}

var accessLogKinds = map[string]bool{"": true, "all": true, "page": true, "error": true}
var accessLogAgentKinds = map[string]bool{"": true, "all": true, "browser": true, "bot": true, "tool": true, "other": true}
var accessLogDeviceKinds = map[string]bool{"": true, "all": true, "desktop": true, "mobile": true, "tablet": true, "other": true}
var accessLogRefererKinds = map[string]bool{"": true, "all": true, "internal": true, "external": true, "none": true, "invalid": true}
var accessLogStatusModes = map[string]bool{"": true, "all": true, "errors": true, "404": true, "4xx": true, "5xx": true, "200": true, "3xx": true}
var accessLogWindows = map[string]bool{"": true, "all": true, "today": true, "yesterday": true, "1h": true, "24h": true, "3d": true}
var accessLogSorts = map[string]bool{"": true, "hits": true, "hits_asc": true, "recent": true}

func normalizeAccessLogFilter(filter AccessLogFilter) AccessLogFilter {
	if !accessLogKinds[filter.Kind] {
		filter.Kind = ""
	}
	if !accessLogAgentKinds[filter.AgentKind] {
		filter.AgentKind = ""
	}
	if !accessLogDeviceKinds[filter.DeviceKind] {
		filter.DeviceKind = ""
	}
	if !accessLogRefererKinds[filter.RefererKind] {
		filter.RefererKind = ""
	}
	if !accessLogStatusModes[filter.StatusMode] {
		filter.StatusMode = ""
	}
	if !accessLogWindows[filter.Window] {
		filter.Window = ""
	}
	if !accessLogSorts[filter.Sort] {
		filter.Sort = ""
	}
	if filter.CountryCode != "" && filter.CountryCode != "ALL" {
		if filter.CountryCode != "UNKNOWN" {
			filter.CountryCode = normalizeAccessLogCountry(filter.CountryCode)
		}
	} else {
		filter.CountryCode = ""
	}
	if len(filter.Path) > 300 {
		filter.Path = filter.Path[:300]
	}
	if len(filter.Search) > 200 {
		filter.Search = filter.Search[:200]
	}
	if len(filter.IP) > 64 {
		filter.IP = filter.IP[:64]
	}
	return filter
}

func escapeAccessLogLike(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(value)
}

// buildAccessLogWhere renders the shared WHERE clause. The site id is always
// the first condition, so no query can leak rows across sites.
func (s *Server) buildAccessLogWhere(siteID int64, filter AccessLogFilter) (string, []any) {
	return s.buildAccessLogWhereAt(siteID, filter, time.Now())
}

func (s *Server) buildAccessLogWhereAt(siteID int64, filter AccessLogFilter, now time.Time) (string, []any) {
	clauses := []string{`"site_id" = ?`}
	args := []any{siteID}
	switch filter.Kind {
	case "page", "error":
		clauses = append(clauses, `"kind" = ?`)
		args = append(args, filter.Kind)
	}
	switch filter.StatusMode {
	case "errors":
		clauses = append(clauses, `"status" >= 400`)
	case "404":
		clauses = append(clauses, `"status" = 404`)
	case "4xx":
		clauses = append(clauses, `"status" >= 400 AND "status" < 500`)
	case "5xx":
		clauses = append(clauses, `"status" >= 500`)
	case "3xx":
		clauses = append(clauses, `"status" >= 300 AND "status" < 400`)
	case "200":
		clauses = append(clauses, `"status" = 200`)
	}
	if filter.Status > 0 {
		clauses = append(clauses, `"status" = ?`)
		args = append(args, filter.Status)
	}
	switch filter.Window {
	case "today":
		clauses = append(clauses, `"day_key" = ?`)
		args = append(args, s.accessLogs.dayKey(now))
	case "yesterday":
		clauses = append(clauses, `"day_key" = ?`)
		args = append(args, now.In(s.accessLogs.loc()).AddDate(0, 0, -1).Format("2006-01-02"))
	case "1h", "24h", "3d":
		durations := map[string]time.Duration{"1h": time.Hour, "24h": 24 * time.Hour, "3d": 72 * time.Hour}
		clauses = append(clauses, `"visited_at" >= ?`)
		args = append(args, now.UTC().Add(-durations[filter.Window]).Format(accessLogTimestampLayout))
	}
	if filter.AgentKind != "" && filter.AgentKind != "all" {
		clauses = append(clauses, `"agent_kind" = ?`)
		args = append(args, filter.AgentKind)
	}
	if filter.DeviceKind != "" && filter.DeviceKind != "all" {
		clauses = append(clauses, `"device_kind" = ?`)
		args = append(args, filter.DeviceKind)
	}
	if filter.RefererKind != "" && filter.RefererKind != "all" {
		clauses = append(clauses, `"referer_kind" = ?`)
		args = append(args, filter.RefererKind)
	}
	if filter.CountryCode == "UNKNOWN" {
		clauses = append(clauses, `"country_code" = ''`)
	} else if filter.CountryCode != "" {
		clauses = append(clauses, `"country_code" = ?`)
		args = append(args, filter.CountryCode)
	}
	if filter.Path != "" {
		clauses = append(clauses, `"path" LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeAccessLogLike(filter.Path)+"%")
	}
	if filter.PathPrefix != "" {
		clauses = append(clauses, `"path" LIKE ? ESCAPE '\'`)
		args = append(args, escapeAccessLogLike(filter.PathPrefix)+"%")
	}
	if filter.IP != "" {
		clauses = append(clauses, `"ip" = ?`)
		args = append(args, filter.IP)
	}
	if filter.Search != "" {
		pattern := "%" + escapeAccessLogLike(filter.Search) + "%"
		clauses = append(clauses, `("path" LIKE ? ESCAPE '\' OR "referer" LIKE ? ESCAPE '\' OR "user_agent" LIKE ? ESCAPE '\' OR "agent_label" LIKE ? ESCAPE '\' OR "country_code" LIKE ? ESCAPE '\' OR "region" LIKE ? ESCAPE '\' OR "city" LIKE ? ESCAPE '\')`)
		args = append(args, pattern, pattern, pattern, pattern, pattern, pattern, pattern)
	}
	return strings.Join(clauses, " AND "), args
}

func (s *Server) accessLogSummary(ctx context.Context, siteID int64) (AccessLogSummary, error) {
	return s.accessLogSummaryWithTop(ctx, siteID, true)
}

func (s *Server) accessLogSummaryWithTop(ctx context.Context, siteID int64, includeTop bool) (AccessLogSummary, error) {
	return s.accessLogSummaryForWindow(ctx, siteID, includeTop, "")
}

// An explicit window scopes every access aggregate and ranking. Without one,
// preserve the legacy mixture of today's, recent and retained-log metrics.
func (s *Server) accessLogSummaryForWindow(ctx context.Context, siteID int64, includeTop bool, window string) (AccessLogSummary, error) {
	if s.accessLogDB() == nil {
		return AccessLogSummary{}, errors.New("access log database is unavailable")
	}
	filter := normalizeAccessLogFilter(AccessLogFilter{Window: window})
	where, args := s.buildAccessLogWhere(siteID, filter)
	recent := `"visited_at" >= datetime('now', '-24 hours')`
	if filter.Window != "" && filter.Window != "all" {
		recent = "1=1"
	}
	summary := AccessLogSummary{
		TopPages:        []AccessLogPageStat{},
		TopErrors:       []AccessLogErrorStat{},
		StatusBreakdown: []AccessLogStatusStat{},
	}
	dayKey := s.accessLogs.dayKey(time.Now())
	summary.Metrics.DayKey = dayKey
	summary.Metrics.RetentionDays = s.accessLogs.retention()

	var row struct {
		totalRows         sql.NullInt64
		todayVisits       sql.NullInt64
		todayErrors       sql.NullInt64
		recentVisits      sql.NullInt64
		recentErrors      sql.NullInt64
		totalErrors       sql.NullInt64
		totalNotFound     sql.NullInt64
		recentNotFound    sql.NullInt64
		internalNotF      sql.NullInt64
		internalNotFPaths sql.NullInt64
		totalPages        sql.NullInt64
		recentUsers       sql.NullInt64
		recentPC          sql.NullInt64
		recentMobile      sql.NullInt64
	}
	metricsQuery := `SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN "kind" = 'page' AND "day_key" = ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN "kind" = 'error' AND "day_key" = ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN "kind" = 'page' AND ` + recent + ` THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN "kind" = 'error' AND ` + recent + ` THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN "kind" = 'error' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN "status" = 404 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN "status" = 404 AND ` + recent + ` THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN "status" = 404 AND "referer_kind" = 'internal' THEN 1 ELSE 0 END), 0),
			COUNT(DISTINCT CASE WHEN "status" = 404 AND "referer_kind" = 'internal' THEN "path" END),
			COUNT(DISTINCT CASE WHEN "kind" = 'page' AND "status" = 200 THEN "path" END),
			COUNT(DISTINCT CASE WHEN "kind" = 'page' AND "agent_kind" <> 'bot' AND "ip" <> '' AND ` + recent + ` THEN "ip" END),
			COUNT(DISTINCT CASE WHEN "kind" = 'page' AND "agent_kind" <> 'bot' AND "ip" <> '' AND "device_kind" = 'desktop' AND ` + recent + ` THEN "ip" END),
			COUNT(DISTINCT CASE WHEN "kind" = 'page' AND "agent_kind" <> 'bot' AND "ip" <> '' AND "device_kind" = 'mobile' AND ` + recent + ` THEN "ip" END)
		FROM "` + db.AccessLogTable + `" l WHERE ` + where
	metricsArgs := append([]any{dayKey, dayKey}, args...)
	err := s.accessLogDB().QueryRowContext(ctx, metricsQuery, metricsArgs...).
		Scan(&row.totalRows, &row.todayVisits, &row.todayErrors, &row.recentVisits, &row.recentErrors,
			&row.totalErrors, &row.totalNotFound, &row.recentNotFound, &row.internalNotF, &row.internalNotFPaths, &row.totalPages,
			&row.recentUsers, &row.recentPC, &row.recentMobile)
	if err != nil {
		return summary, err
	}
	summary.Metrics.TotalRequests = row.totalRows.Int64
	summary.Metrics.TodayVisits = row.todayVisits.Int64
	summary.Metrics.TodayErrors = row.todayErrors.Int64
	summary.Metrics.RecentVisits = row.recentVisits.Int64
	summary.Metrics.RecentErrors = row.recentErrors.Int64
	summary.Metrics.TotalErrors = row.totalErrors.Int64
	summary.Metrics.TotalNotFound = row.totalNotFound.Int64
	summary.Metrics.RecentNotFound = row.recentNotFound.Int64
	summary.Metrics.InternalNotFound = row.internalNotF.Int64
	summary.Metrics.InternalNotFoundPaths = row.internalNotFPaths.Int64
	summary.Metrics.TotalPages = row.totalPages.Int64
	summary.Metrics.RecentUsers = row.recentUsers.Int64
	summary.Metrics.RecentPCUsers = row.recentPC.Int64
	summary.Metrics.RecentMobileUsers = row.recentMobile.Int64

	// "New" means the visitor's first recorded request falls inside the window;
	// the window is bounded by the retention period.
	var newUsers sql.NullInt64
	newUserWindow := `MIN("visited_at") >= datetime('now', '-24 hours')`
	newUserArgs := []any{siteID}
	if filter.Window == "today" || filter.Window == "yesterday" {
		now := time.Now().In(s.accessLogs.loc())
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		if filter.Window == "yesterday" {
			start = start.AddDate(0, 0, -1)
		}
		newUserWindow = `MIN("visited_at") >= ? AND MIN("visited_at") < ?`
		newUserArgs = append(newUserArgs, start.UTC().Format("2006-01-02 15:04:05"), start.AddDate(0, 0, 1).UTC().Format("2006-01-02 15:04:05"))
	}
	if err := s.accessLogDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM (
			SELECT "ip" FROM "`+db.AccessLogTable+`"
			WHERE "site_id" = ? AND "kind" = 'page' AND "agent_kind" <> 'bot' AND "ip" <> ''
			GROUP BY "ip" HAVING `+newUserWindow+`
		)`, newUserArgs...).Scan(&newUsers); err != nil {
		return summary, err
	}
	summary.Metrics.RecentNewUsers = newUsers.Int64

	if includeTop {
		pageArgs := append(append([]any{}, args...), accessLogTopPagesLimit)
		pageRows, err := s.accessLogDB().QueryContext(ctx, `SELECT "path", COUNT(*), COUNT(DISTINCT "ip"), MAX("visited_at")
			FROM "`+db.AccessLogTable+`"
			WHERE `+where+` AND "kind" = 'page' AND "status" = 200 AND "agent_kind" <> 'bot'
			GROUP BY "path" ORDER BY COUNT(*) DESC, MAX("visited_at") DESC LIMIT ?`, pageArgs...)
		if err != nil {
			return summary, err
		}
		for pageRows.Next() {
			var item AccessLogPageStat
			var last sql.NullString
			if scanErr := pageRows.Scan(&item.Path, &item.Visits, &item.UniqueIPs, &last); scanErr != nil {
				_ = pageRows.Close()
				return summary, scanErr
			}
			item.LastVisitedAt = s.accessLogs.formatVisited(last.String)
			summary.TopPages = append(summary.TopPages, item)
		}
		if err := pageRows.Err(); err != nil {
			_ = pageRows.Close()
			return summary, err
		}
		_ = pageRows.Close()

		summary.TopErrors, err = s.queryAccessLogErrorGroups(ctx, siteID,
			where+` AND "status" >= 400`, args,
			`MAX(l."visited_at") DESC, COUNT(*) DESC`, accessLogTopErrorsLimit, 0)
		if err != nil {
			return summary, err
		}
	}

	statusRows, err := s.accessLogDB().QueryContext(ctx, `SELECT l."status", COUNT(*) FROM "`+db.AccessLogTable+`" l
		WHERE `+where+` AND l."status" >= 400
		GROUP BY l."status" ORDER BY COUNT(*) DESC`, args...)
	if err != nil {
		return summary, err
	}
	for statusRows.Next() {
		var item AccessLogStatusStat
		if scanErr := statusRows.Scan(&item.Status, &item.Hits); scanErr != nil {
			_ = statusRows.Close()
			return summary, scanErr
		}
		summary.StatusBreakdown = append(summary.StatusBreakdown, item)
	}
	if err := statusRows.Err(); err != nil {
		_ = statusRows.Close()
		return summary, err
	}
	_ = statusRows.Close()
	return summary, nil
}

func (s *Server) listAccessLogs(ctx context.Context, siteID int64, filter AccessLogFilter, page, pageSize int) ([]AccessLogItem, int64, error) {
	filter = normalizeAccessLogFilter(filter)
	where, args := s.buildAccessLogWhere(siteID, filter)
	var total int64
	if err := s.accessLogDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM "`+db.AccessLogTable+`" WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := (page - 1) * pageSize
	queryArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := s.accessLogDB().QueryContext(ctx, `SELECT "id", "site_id", "host", "day_key", "path", "query", "method", "status", "kind",
			"content_type", "ip", "country_code", "region", "city", "referer", "referer_host", "referer_kind", "user_agent", "agent_kind", "agent_label", "device_kind", "visited_at"
		FROM "`+db.AccessLogTable+`" WHERE `+where+` ORDER BY "id" DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []AccessLogItem{}
	for rows.Next() {
		var item AccessLogItem
		var visited sql.NullString
		if err := rows.Scan(&item.ID, &item.SiteID, &item.Host, &item.DayKey, &item.Path, &item.Query, &item.Method, &item.Status, &item.Kind,
			&item.ContentType, &item.IP, &item.CountryCode, &item.Region, &item.City, &item.Referer, &item.RefererHost, &item.RefererKind, &item.UserAgent, &item.AgentKind, &item.AgentLabel, &item.DeviceKind, &visited); err != nil {
			return nil, 0, err
		}
		item.VisitedAt = s.accessLogs.formatVisited(visited.String)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (s *Server) listAccessLogErrors(ctx context.Context, siteID int64, filter AccessLogFilter, limit, offset int) ([]AccessLogErrorStat, int64, error) {
	filter = normalizeAccessLogFilter(filter)
	where, args := s.buildAccessLogWhere(siteID, filter)
	if filter.StatusMode == "" && filter.Status == 0 {
		where += ` AND "status" >= 400`
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	var total int64
	countQuery := `SELECT COUNT(*) FROM (SELECT 1 FROM "` + db.AccessLogTable + `" l WHERE ` + where + ` GROUP BY l."host", l."path", l."status")`
	if err := s.accessLogDB().QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	orderBy := `COUNT(*) DESC, MAX(l."visited_at") DESC`
	switch filter.Sort {
	case "hits_asc":
		orderBy = `COUNT(*) ASC, MAX(l."visited_at") DESC`
	case "recent":
		orderBy = `MAX(l."visited_at") DESC, COUNT(*) DESC`
	}
	// Equal counts and timestamps still need a stable order across pages.
	orderBy += `, l."host" ASC, l."path" ASC, l."status" ASC`
	items, err := s.queryAccessLogErrorGroups(ctx, siteID, where, args, orderBy, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (s *Server) queryAccessLogErrorGroups(ctx context.Context, siteID int64, where string, args []any, orderBy string, limit, offset int) ([]AccessLogErrorStat, error) {
	// The IP and last visit time must come from the same filtered group.
	queryArgs := append(append([]any{}, args...), args...)
	queryArgs = append(queryArgs, limit, offset)
	rows, err := s.accessLogDB().QueryContext(ctx, `SELECT
			l."host", l."path", l."status", COUNT(*), COUNT(DISTINCT l."ip"),
			COALESCE(SUM(CASE WHEN l."referer_kind" = 'internal' THEN 1 ELSE 0 END), 0),
			MAX(l."visited_at"),
			COALESCE((SELECT x."ip" || char(31) || x."country_code" || char(31) || x."region" || char(31) || x."city" FROM "`+db.AccessLogTable+`" x
				WHERE `+where+` AND x."host" = l."host" AND x."path" = l."path" AND x."status" = l."status"
				ORDER BY x."visited_at" DESC, x."id" DESC LIMIT 1), ''),
			COALESCE((SELECT x."referer" FROM "`+db.AccessLogTable+`" x
				WHERE x."site_id" = l."site_id" AND x."host" = l."host" AND x."path" = l."path" AND x."status" = l."status" AND x."referer" <> ''
				ORDER BY x."id" DESC LIMIT 1), ''),
			COALESCE((SELECT x."referer_kind" FROM "`+db.AccessLogTable+`" x
				WHERE x."site_id" = l."site_id" AND x."host" = l."host" AND x."path" = l."path" AND x."status" = l."status" AND x."referer" <> ''
				ORDER BY x."id" DESC LIMIT 1), 'none')
		FROM "`+db.AccessLogTable+`" l
		WHERE `+where+`
		GROUP BY l."host", l."path", l."status" ORDER BY `+orderBy+` LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []AccessLogErrorStat{}
	var addresses []string
	for rows.Next() {
		var item AccessLogErrorStat
		var last sql.NullString
		var lastSource string
		if err := rows.Scan(&item.Host, &item.Path, &item.Status, &item.Hits, &item.UniqueIPs, &item.InternalHits, &last, &lastSource, &item.LastReferer, &item.LastRefererKind); err != nil {
			return nil, err
		}
		if lastSource != "" {
			parts := strings.Split(lastSource, "\x1f")
			if len(parts) > 0 {
				item.LastIP = parts[0]
			}
			if len(parts) > 1 {
				item.LastCountryCode = parts[1]
			}
			if len(parts) > 2 {
				item.LastRegion = parts[2]
			}
			if len(parts) > 3 {
				item.LastCity = parts[3]
			}
		}
		item.LastVisitedAt = s.accessLogs.formatVisited(last.String)
		if ip, err := netip.ParseAddr(item.LastIP); err != nil || ip.Zone() != "" {
			item.LastIP = ""
		} else {
			item.LastIP = ip.Unmap().String()
			addresses = append(addresses, item.LastIP)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(addresses) > 0 && s.security != nil {
		blocked, err := s.security.BlockedIPs(ctx, siteID, addresses)
		if err != nil {
			return nil, err
		}
		for i := range items {
			items[i].LastIPBlocked = blocked[items[i].LastIP]
		}
	}
	return items, nil
}

func (s *Server) listAccessLogPages(ctx context.Context, siteID int64, filter AccessLogFilter, limit, offset int) ([]AccessLogPageStat, int64, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	filter = normalizeAccessLogFilter(filter)
	where, args := s.buildAccessLogWhere(siteID, AccessLogFilter{Window: filter.Window})
	where += ` AND "kind" = 'page' AND "status" = 200 AND "agent_kind" <> 'bot'`
	var total int64
	if err := s.accessLogDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT 1 FROM "`+db.AccessLogTable+`" WHERE `+where+` GROUP BY "path")`, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	queryArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.accessLogDB().QueryContext(ctx, `SELECT "path", COUNT(*), COUNT(DISTINCT "ip"), MAX("visited_at")
		FROM "`+db.AccessLogTable+`" WHERE `+where+`
		GROUP BY "path" ORDER BY COUNT(*) DESC, MAX("visited_at") DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []AccessLogPageStat{}
	for rows.Next() {
		var item AccessLogPageStat
		var last sql.NullString
		if err := rows.Scan(&item.Path, &item.Visits, &item.UniqueIPs, &last); err != nil {
			return nil, 0, err
		}
		item.LastVisitedAt = s.accessLogs.formatVisited(last.String)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

const accessLogGeoMaxCitiesPerCountry = 8

func normalizeAccessLogGeoMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "visitors":
		return "visitors"
	case "all", "errors", "bots":
		return strings.ToLower(strings.TrimSpace(mode))
	default:
		return "visitors"
	}
}

func (s *Server) accessLogGeoSummary(ctx context.Context, siteID int64, filter AccessLogFilter, mode string) (AccessLogGeoSummary, error) {
	resolvedMode := normalizeAccessLogGeoMode(mode)
	summary := AccessLogGeoSummary{
		SiteID:    siteID,
		Mode:      resolvedMode,
		Countries: []AccessLogGeoCountryStat{},
	}
	if s.accessLogDB() == nil {
		return summary, errors.New("access log database is unavailable")
	}
	filter = normalizeAccessLogFilter(filter)
	where, args := s.buildAccessLogWhere(siteID, AccessLogFilter{Window: filter.Window})
	switch resolvedMode {
	case "visitors":
		where += ` AND "kind" = 'page' AND "agent_kind" <> 'bot'`
	case "errors":
		where += ` AND "status" >= 400`
	case "bots":
		where += ` AND "agent_kind" = 'bot'`
	}
	var totals struct {
		totalVisits     sql.NullInt64
		totalVisitors   sql.NullInt64
		locatedVisits   sql.NullInt64
		locatedVisitors sql.NullInt64
		unknownVisits   sql.NullInt64
		unknownVisitors sql.NullInt64
	}
	if err := s.accessLogDB().QueryRowContext(ctx, `SELECT
			COUNT(*),
			COUNT(DISTINCT CASE WHEN "ip" <> '' THEN "ip" END),
			COALESCE(SUM(CASE WHEN "country_code" <> '' THEN 1 ELSE 0 END), 0),
			COUNT(DISTINCT CASE WHEN "country_code" <> '' AND "ip" <> '' THEN "ip" END),
			COALESCE(SUM(CASE WHEN "country_code" = '' THEN 1 ELSE 0 END), 0),
			COUNT(DISTINCT CASE WHEN "country_code" = '' AND "ip" <> '' THEN "ip" END)
		FROM "`+db.AccessLogTable+`" WHERE `+where, args...).Scan(
		&totals.totalVisits, &totals.totalVisitors,
		&totals.locatedVisits, &totals.locatedVisitors,
		&totals.unknownVisits, &totals.unknownVisitors,
	); err != nil {
		return summary, err
	}
	summary.TotalVisits = totals.totalVisits.Int64
	summary.TotalVisitors = totals.totalVisitors.Int64
	summary.LocatedVisits = totals.locatedVisits.Int64
	summary.LocatedVisitors = totals.locatedVisitors.Int64
	summary.UnknownVisits = totals.unknownVisits.Int64
	summary.UnknownVisitors = totals.unknownVisitors.Int64
	if summary.LocatedVisits == 0 {
		return summary, nil
	}

	countryRows, err := s.accessLogDB().QueryContext(ctx, `SELECT
			"country_code",
			COUNT(*),
			COUNT(DISTINCT CASE WHEN "ip" <> '' THEN "ip" END)
		FROM "`+db.AccessLogTable+`"
		WHERE `+where+` AND "country_code" <> ''
		GROUP BY "country_code"
		ORDER BY COUNT(DISTINCT CASE WHEN "ip" <> '' THEN "ip" END) DESC, COUNT(*) DESC, "country_code" ASC`, args...)
	if err != nil {
		return summary, err
	}
	countryIndex := map[string]int{}
	for countryRows.Next() {
		var item AccessLogGeoCountryStat
		if scanErr := countryRows.Scan(&item.CountryCode, &item.Visits, &item.Visitors); scanErr != nil {
			_ = countryRows.Close()
			return summary, scanErr
		}
		item.TopCities = []AccessLogGeoCityStat{}
		countryIndex[item.CountryCode] = len(summary.Countries)
		summary.Countries = append(summary.Countries, item)
	}
	if err := countryRows.Err(); err != nil {
		_ = countryRows.Close()
		return summary, err
	}
	_ = countryRows.Close()

	cityRows, err := s.accessLogDB().QueryContext(ctx, `SELECT
			"country_code",
			"region",
			"city",
			COUNT(*),
			COUNT(DISTINCT CASE WHEN "ip" <> '' THEN "ip" END)
		FROM "`+db.AccessLogTable+`"
		WHERE `+where+` AND "country_code" <> '' AND ("city" <> '' OR "region" <> '')
		GROUP BY "country_code", "region", "city"
		ORDER BY "country_code" ASC, COUNT(DISTINCT CASE WHEN "ip" <> '' THEN "ip" END) DESC, COUNT(*) DESC, "city" ASC, "region" ASC`, args...)
	if err != nil {
		return summary, err
	}
	defer cityRows.Close()
	for cityRows.Next() {
		var code string
		var city AccessLogGeoCityStat
		if scanErr := cityRows.Scan(&code, &city.Region, &city.City, &city.Visits, &city.Visitors); scanErr != nil {
			return summary, scanErr
		}
		idx, ok := countryIndex[code]
		if !ok || len(summary.Countries[idx].TopCities) >= accessLogGeoMaxCitiesPerCountry {
			continue
		}
		summary.Countries[idx].TopCities = append(summary.Countries[idx].TopCities, city)
	}
	if err := cityRows.Err(); err != nil {
		return summary, err
	}
	return summary, nil
}

// cleanupAccessLogs prunes expired rows in short transactions so requests can
// use the shared database connection between batches.
func (s *Server) cleanupAccessLogs(ctx context.Context) (int64, error) {
	if s == nil || s.accessLogDB() == nil || s.accessLogs == nil {
		return 0, nil
	}
	deleted, err := pruneAccessLogs(ctx, s.accessLogDB(), s.accessLogs.cutoff())
	if deleted > 0 {
		s.dashboardStats.invalidate(0)
	}
	return deleted, err
}

func pruneAccessLogs(ctx context.Context, database *sql.DB, cutoff string) (int64, error) {
	var deleted int64
	batchSize := accessLogCleanupBatchSize
	successfulBatches := 0
	for {
		batchCtx, cancel := context.WithTimeout(ctx, accessLogCleanupBatchTimeout)
		result, err := database.ExecContext(batchCtx, `DELETE FROM "`+db.AccessLogTable+`" WHERE "id" IN (
			SELECT "id" FROM "`+db.AccessLogTable+`" WHERE "visited_at" < ?
			ORDER BY "visited_at", "id" LIMIT ?
		)`, cutoff, batchSize)
		batchTimedOut := batchCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil
		cancel()
		pause := accessLogCleanupBatchPause
		if err == nil {
			affected, err := result.RowsAffected()
			if err != nil {
				return deleted, err
			}
			deleted += affected
			if affected < int64(batchSize) {
				return deleted, nil
			}
			if batchSize < accessLogCleanupBatchSize {
				successfulBatches++
				if successfulBatches == accessLogCleanupRecoveryRuns {
					batchSize = min(accessLogCleanupBatchSize, batchSize*2)
					successfulBatches = 0
				}
			}
		} else if batchTimedOut {
			// A slow disk or a busy connection can exhaust the batch's time budget.
			batchSize = max(1, batchSize/2)
			successfulBatches = 0
			pause = accessLogCleanupRetryPause
		} else {
			return deleted, err
		}
		select {
		case <-ctx.Done():
			return deleted, ctx.Err()
		case <-time.After(pause):
		}
	}
}

// StartAccessLogMaintenance prunes expired access log rows on boot and then
// periodically until the context is cancelled.
func (s *Server) StartAccessLogMaintenance(ctx context.Context) {
	if s == nil || s.accessLogDB() == nil || s.accessLogs == nil {
		return
	}
	s.accessLogClear.mu.Lock()
	s.accessLogClear.ctx = ctx
	s.accessLogClear.mu.Unlock()
	if s.accessLogDB() != s.database {
		// Keep the legacy copy through its retention period for rollback.
		// It ages out using the same throttled cleanup as the live store.
		go func() {
			for ctx.Err() == nil {
				if _, err := pruneAccessLogs(ctx, s.database, s.accessLogs.cutoff()); err != nil && ctx.Err() == nil {
					log.Printf("prune legacy access logs: %v", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(accessLogCleanupInterval):
				}
			}
		}()
	}
	go func() {
		for ctx.Err() == nil {
			deleted, err := s.cleanupAccessLogs(ctx)
			if deleted > 0 {
				log.Printf("pruned %d expired access log rows", deleted)
			}
			if err != nil && ctx.Err() == nil {
				log.Printf("prune access logs: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(accessLogCleanupInterval):
			}
		}
	}()
}
