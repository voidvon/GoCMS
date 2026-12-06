package site

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestAccessLogCapturesGeoHeadersOnlyFromTrustedProxy(t *testing.T) {
	server, database, _, siteDir := newSiteAdminTestServer(t)
	if err := os.WriteFile(filepath.Join(siteDir, "index.html"), []byte("<!doctype html><html><body>ok</body></html>"), 0644); err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()

	send := func(remoteAddr, path string, headers map[string]string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://example.test"+path, nil)
		req.RemoteAddr = remoteAddr
		req.Header.Set("User-Agent", accessLogChromeUA)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK && rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d", path, rec.Code)
		}
	}

	// Trusted local proxy (127.0.0.1 is trusted by default) forwarding Cloudflare headers.
	send("127.0.0.1:41001", "/?case=cf-trusted", map[string]string{
		"X-Forwarded-For": "203.0.113.10",
		"CF-IPCountry":    "us",
		"CF-Region":       " California\r\n",
		"CF-IPCity":       "San   Jose",
	})
	// Untrusted direct connection trying to spoof Cloudflare geo headers must be ignored.
	send("198.51.100.44:51234", "/?case=spoofed", map[string]string{
		"CF-IPCountry": "DE",
		"CF-Region":    "Bavaria",
		"CF-IPCity":    "Munich",
	})
	// Cloudflare unknown code XX must normalize to empty.
	send("127.0.0.1:41002", "/?case=cf-unknown", map[string]string{
		"X-Forwarded-For": "203.0.113.11",
		"CF-IPCountry":    "XX",
		"CF-Region":       "Ignored",
		"CF-IPCity":       "Ignored",
	})
	// Cloudflare Tor exit code T1 is kept as country code.
	send("127.0.0.1:41003", "/?case=cf-tor", map[string]string{
		"X-Forwarded-For": "203.0.113.12",
		"CF-IPCountry":    "t1",
	})
	// Standard reverse proxy fallback headers also work when from trusted proxy.
	send("127.0.0.1:41004", "/?case=generic-proxy", map[string]string{
		"X-Forwarded-For": "203.0.113.13",
		"X-Country-Code":  "jp",
		"X-Region-Name":   "Tokyo",
		"X-City-Name":     "Shibuya",
	})

	type row struct {
		ip, country, region, city string
	}
	cases := map[string]row{
		"case=cf-trusted":    {ip: "203.0.113.10", country: "US", region: "California", city: "San Jose"},
		"case=spoofed":       {ip: "198.51.100.44", country: "", region: "", city: ""},
		"case=cf-unknown":    {ip: "203.0.113.11", country: "", region: "", city: ""},
		"case=cf-tor":        {ip: "203.0.113.12", country: "T1", region: "", city: ""},
		"case=generic-proxy": {ip: "203.0.113.13", country: "JP", region: "Tokyo", city: "Shibuya"},
	}
	for query, want := range cases {
		var got row
		if err := database.QueryRow(`SELECT "ip", "country_code", "region", "city" FROM "gocms_access_log" WHERE "query" = ?`, query).
			Scan(&got.ip, &got.country, &got.region, &got.city); err != nil {
			t.Fatalf("query %s: %v", query, err)
		}
		if got != want {
			t.Fatalf("%s: got %+v, want %+v", query, got, want)
		}
	}
}

func TestAccessLogGeoSummaryAndFilters(t *testing.T) {
	server, database, token, _ := newSiteAdminTestServer(t)

	res, err := database.Exec(`INSERT INTO gocms_site (name, code, domain, output_dir) VALUES ('Other', 'other', 'other.test', 'other')`)
	if err != nil {
		t.Fatal(err)
	}
	otherSiteID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}

	// Seed site 1 traffic: human visits (US x2 same IP, US x1 other IP, DE x1, unknown x1),
	// bot visits (SG x2), error requests (RU x2), plus site 2 traffic (FR x1) to check isolation.
	_, err = database.Exec(`INSERT INTO "gocms_access_log"
		("site_id", "host", "day_key", "path", "status", "kind", "ip", "country_code", "region", "city", "agent_kind", "device_kind", "visited_at")
		VALUES
		(1, 'example.test', date('now'), '/', 200, 'page', '198.51.100.1', 'US', 'California', 'San Jose', 'browser', 'desktop', datetime('now', '-10 minutes')),
		(1, 'example.test', date('now'), '/about', 200, 'page', '198.51.100.1', 'US', 'California', 'San Jose', 'browser', 'desktop', datetime('now', '-9 minutes')),
		(1, 'example.test', date('now'), '/pricing', 200, 'page', '198.51.100.2', 'US', 'New York', 'New York', 'browser', 'mobile', datetime('now', '-8 minutes')),
		(1, 'example.test', date('now'), '/', 200, 'page', '198.51.100.3', 'DE', 'Berlin', 'Berlin', 'browser', 'desktop', datetime('now', '-7 minutes')),
		(1, 'example.test', date('now'), '/', 200, 'page', '198.51.100.4', '', '', '', 'browser', 'desktop', datetime('now', '-6 minutes')),
		(1, 'example.test', date('now'), '/', 200, 'page', '198.51.100.5', 'SG', '', 'Singapore', 'bot', 'other', datetime('now', '-5 minutes')),
		(1, 'example.test', date('now'), '/missing', 404, 'error', '198.51.100.6', 'RU', 'Moscow', 'Moscow', 'tool', 'other', datetime('now', '-4 minutes')),
		(1, 'example.test', date('now'), '/missing', 404, 'error', '198.51.100.6', 'RU', 'Moscow', 'Moscow', 'tool', 'other', datetime('now', '-3 minutes')),
		(?, 'other.test', date('now'), '/', 200, 'page', '198.51.100.9', 'FR', 'Ile-de-France', 'Paris', 'browser', 'desktop', datetime('now', '-2 minutes'))`, otherSiteID)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Default visitors mode: excludes bots and errors, isolates site 1.
	visitorsResp := siteAdminRequest(server, token, http.MethodGet, "/api/admin/access-logs/geo?window=24h&mode=visitors", "1", "")
	if visitorsResp.Code != http.StatusOK {
		t.Fatalf("GET geo visitors = %d: %s", visitorsResp.Code, visitorsResp.Body.String())
	}
	var geo AccessLogGeoSummary
	if err := json.Unmarshal(visitorsResp.Body.Bytes(), &geo); err != nil {
		t.Fatal(err)
	}
	if geo.TotalVisits != 5 || geo.TotalVisitors != 4 || geo.LocatedVisits != 4 || geo.LocatedVisitors != 3 || geo.UnknownVisits != 1 || geo.UnknownVisitors != 1 {
		t.Fatalf("unexpected visitors totals: %+v", geo)
	}
	if len(geo.Countries) != 2 || geo.Countries[0].CountryCode != "US" || geo.Countries[0].Visitors != 2 || geo.Countries[0].Visits != 3 {
		t.Fatalf("unexpected countries: %+v", geo.Countries)
	}
	if len(geo.Countries[0].TopCities) != 2 || geo.Countries[0].TopCities[0].City != "San Jose" || geo.Countries[0].TopCities[0].Visits != 2 {
		t.Fatalf("unexpected US cities: %+v", geo.Countries[0].TopCities)
	}
	if geo.Countries[1].CountryCode != "DE" || geo.Countries[1].Visitors != 1 {
		t.Fatalf("unexpected second country: %+v", geo.Countries[1])
	}

	// 2. Errors mode: only RU 404s.
	errorsGeoResp := siteAdminRequest(server, token, http.MethodGet, "/api/admin/access-logs/geo?window=24h&mode=errors", "1", "")
	if errorsGeoResp.Code != http.StatusOK {
		t.Fatalf("GET geo errors = %d: %s", errorsGeoResp.Code, errorsGeoResp.Body.String())
	}
	var errGeo AccessLogGeoSummary
	if err := json.Unmarshal(errorsGeoResp.Body.Bytes(), &errGeo); err != nil {
		t.Fatal(err)
	}
	if len(errGeo.Countries) != 1 || errGeo.Countries[0].CountryCode != "RU" || errGeo.Countries[0].Visits != 2 || errGeo.Countries[0].Visitors != 1 {
		t.Fatalf("unexpected errors geo: %+v", errGeo)
	}

	// 3. Bots mode: only SG bot.
	botsGeoResp := siteAdminRequest(server, token, http.MethodGet, "/api/admin/access-logs/geo?window=24h&mode=bots", "1", "")
	if botsGeoResp.Code != http.StatusOK {
		t.Fatalf("GET geo bots = %d: %s", botsGeoResp.Code, botsGeoResp.Body.String())
	}
	var botsGeo AccessLogGeoSummary
	if err := json.Unmarshal(botsGeoResp.Body.Bytes(), &botsGeo); err != nil {
		t.Fatal(err)
	}
	if len(botsGeo.Countries) != 1 || botsGeo.Countries[0].CountryCode != "SG" {
		t.Fatalf("unexpected bots geo: %+v", botsGeo)
	}

	// 4. Filter raw logs by country_code, unknown, and city search.
	usResp := siteAdminRequest(server, token, http.MethodGet, "/api/admin/access-logs?window=24h&country_code=us", "1", "")
	if usResp.Code != http.StatusOK {
		t.Fatalf("GET access-logs country_code=us = %d", usResp.Code)
	}
	var usList struct {
		Items []AccessLogItem `json:"items"`
		Total int64           `json:"total"`
	}
	if err := json.Unmarshal(usResp.Body.Bytes(), &usList); err != nil {
		t.Fatal(err)
	}
	if usList.Total != 3 || len(usList.Items) != 3 || usList.Items[0].CountryCode != "US" {
		t.Fatalf("unexpected US logs: total=%d items=%+v", usList.Total, usList.Items)
	}

	unknownResp := siteAdminRequest(server, token, http.MethodGet, "/api/admin/access-logs?window=24h&country_code=unknown", "1", "")
	if unknownResp.Code != http.StatusOK {
		t.Fatalf("GET access-logs country_code=unknown = %d", unknownResp.Code)
	}
	var unknownList struct {
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(unknownResp.Body.Bytes(), &unknownList); err != nil {
		t.Fatal(err)
	}
	if unknownList.Total != 1 {
		t.Fatalf("unknown country logs total = %d, want 1", unknownList.Total)
	}

	// 5. Grouped error endpoint includes last source location.
	errListResp := siteAdminRequest(server, token, http.MethodGet, "/api/admin/access-logs/errors?window=24h", "1", "")
	if errListResp.Code != http.StatusOK {
		t.Fatalf("GET access-logs/errors = %d", errListResp.Code)
	}
	var errList struct {
		Items []AccessLogErrorStat `json:"items"`
	}
	if err := json.Unmarshal(errListResp.Body.Bytes(), &errList); err != nil {
		t.Fatal(err)
	}
	if len(errList.Items) != 1 || errList.Items[0].LastCountryCode != "RU" || errList.Items[0].LastCity != "Moscow" {
		t.Fatalf("unexpected error stat geo: %+v", errList.Items)
	}
}
