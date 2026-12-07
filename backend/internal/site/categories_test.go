package site

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"gocms/internal/db"
)

func newCategoryTestServer(t *testing.T) (*Server, *sql.DB, string) {
	t.Helper()
	database, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSchema(context.Background(), database); err != nil {
		database.Close()
		t.Fatal(err)
	}
	server, err := New(database, t.TempDir())
	if err != nil {
		database.Close()
		t.Fatal(err)
	}
	seedTestAdmin(t, server)
	token, err := server.createSession("gocms")
	if err != nil {
		database.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return server, database, token
}

func categoryRequest(t *testing.T, server *Server, token, method, path, payload string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, bytes.NewBufferString(payload))
	request.Header.Set("Content-Type", "application/json")
	request.AddCookie(&http.Cookie{Name: "gocms_admin", Value: token})
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	return response
}

func categoryID(t *testing.T, database *sql.DB, name string) int64 {
	t.Helper()
	var id int64
	if err := database.QueryRow(`SELECT "id" FROM "gocms_category" WHERE "name" = ?`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCategoryManagement(t *testing.T) {
	server, database, token := newCategoryTestServer(t)

	if response := categoryRequest(t, server, token, http.MethodPost, "/api/admin/categories", `{"name":"根分类","parent_id":0,"order_id":0}`); response.Code != http.StatusOK {
		t.Fatalf("create root returned %d: %s", response.Code, response.Body.String())
	}
	rootID := categoryID(t, database, "根分类")
	childPayload := `{"name":"子分类","parent_id":` + strconv.FormatInt(rootID, 10) + `,"order_id":0}`
	if response := categoryRequest(t, server, token, http.MethodPost, "/api/admin/categories", childPayload); response.Code != http.StatusOK {
		t.Fatalf("create child returned %d: %s", response.Code, response.Body.String())
	}
	childID := categoryID(t, database, "子分类")

	response := categoryRequest(t, server, token, http.MethodGet, "/api/admin/categories", "")
	if response.Code != http.StatusOK {
		t.Fatalf("list returned %d: %s", response.Code, response.Body.String())
	}
	var categories []CategoryItem
	if err := json.Unmarshal(response.Body.Bytes(), &categories); err != nil {
		t.Fatal(err)
	}
	if len(categories) != 2 || categories[1].ParentID != rootID {
		t.Fatalf("unexpected category tree data: %#v", categories)
	}
	if categories[0].ListPath != "category" || categories[0].ListTemplate != "category_list.html" || categories[0].DetailPath != "content" || categories[0].DetailTemplate != "content_detail.html" || categories[0].DetailFilePattern != "{id}.html" {
		t.Fatalf("unexpected root route defaults: %#v", categories[0])
	}
	if categories[1].ListTemplate != "category_list.html" || categories[1].DetailTemplate != "content_detail.html" {
		t.Fatalf("unexpected child template defaults: %#v", categories[1])
	}
	customPayload := `{"name":"子分类","parent_id":` + strconv.FormatInt(rootID, 10) + `,"order_id":0,"list_path":"catalog","list_file_pattern":"{id}.htm","list_template":"custom-list.html","detail_path":"content-detail","detail_file_pattern":"item-{id}.html","detail_template":"custom-detail.html"}`
	if response := categoryRequest(t, server, token, http.MethodPut, "/api/admin/categories/"+strconv.FormatInt(childID, 10), customPayload); response.Code != http.StatusOK {
		t.Fatalf("custom route update returned %d: %s", response.Code, response.Body.String())
	}
	var route struct {
		ListPath          string
		ListFilePattern   string
		ListTemplate      string
		DetailPath        string
		DetailFilePattern string
		DetailTemplate    string
	}
	if err := database.QueryRow(`SELECT "list_path", "list_file_pattern", "list_template", "detail_path", "detail_file_pattern", "detail_template" FROM "gocms_category" WHERE "id" = ?`, childID).
		Scan(&route.ListPath, &route.ListFilePattern, &route.ListTemplate, &route.DetailPath, &route.DetailFilePattern, &route.DetailTemplate); err != nil {
		t.Fatal(err)
	}
	if route.ListPath != "catalog" || route.ListFilePattern != "{id}.htm" || route.ListTemplate != "custom-list.html" || route.DetailPath != "content-detail" || route.DetailFilePattern != "item-{id}.html" || route.DetailTemplate != "custom-detail.html" {
		t.Fatalf("custom route was not persisted: %#v", route)
	}
	invalidPayload := `{"name":"子分类","parent_id":` + strconv.FormatInt(rootID, 10) + `,"order_id":0,"list_path":"../outside","list_file_pattern":"{id}.html","detail_path":"content","detail_file_pattern":"{id}.html"}`
	if response := categoryRequest(t, server, token, http.MethodPut, "/api/admin/categories/"+strconv.FormatInt(childID, 10), invalidPayload); response.Code != http.StatusBadRequest {
		t.Fatalf("invalid route update returned %d: %s", response.Code, response.Body.String())
	}

	cyclePayload := `{"name":"根分类","parent_id":` + strconv.FormatInt(childID, 10) + `,"order_id":0}`
	if response := categoryRequest(t, server, token, http.MethodPut, "/api/admin/categories/"+strconv.FormatInt(rootID, 10), cyclePayload); response.Code != http.StatusBadRequest {
		t.Fatalf("cycle update returned %d: %s", response.Code, response.Body.String())
	}
	if response := categoryRequest(t, server, token, http.MethodDelete, "/api/admin/categories/"+strconv.FormatInt(rootID, 10), ""); response.Code != http.StatusConflict {
		t.Fatalf("delete parent with child returned %d: %s", response.Code, response.Body.String())
	}

	if _, err := database.Exec(`INSERT INTO "gocms_content" ("id", "category_id", "route_key", "title") VALUES (1, ?, '1', '测试内容')`, childID); err != nil {
		t.Fatal(err)
	}
	if response := categoryRequest(t, server, token, http.MethodDelete, "/api/admin/categories/"+strconv.FormatInt(childID, 10), ""); response.Code != http.StatusConflict {
		t.Fatalf("delete category with content returned %d: %s", response.Code, response.Body.String())
	}
	if _, err := database.Exec(`DELETE FROM "gocms_content" WHERE "id" = 1`); err != nil {
		t.Fatal(err)
	}
	if response := categoryRequest(t, server, token, http.MethodDelete, "/api/admin/categories/"+strconv.FormatInt(childID, 10), ""); response.Code != http.StatusOK {
		t.Fatalf("delete child returned %d: %s", response.Code, response.Body.String())
	}
	if response := categoryRequest(t, server, token, http.MethodDelete, "/api/admin/categories/"+strconv.FormatInt(rootID, 10), ""); response.Code != http.StatusOK {
		t.Fatalf("delete root returned %d: %s", response.Code, response.Body.String())
	}
}

func TestContentDetailURLUsesCategoryRoute(t *testing.T) {
	server, database, _ := newCategoryTestServer(t)
	if _, err := database.Exec(`
		INSERT INTO "gocms_category"
		("id", "name", "parent_id", "route_id", "list_path", "list_file_pattern", "list_template", "detail_path", "detail_file_pattern", "detail_template")
		VALUES (9, '自定义分类', 0, 9, 'catalog', '{id}.html', 'category_list.html', 'content-detail', 'item-{id}.htm', 'content_detail.html')`); err != nil {
		t.Fatal(err)
	}
	url, err := server.contentDetailURL(context.Background(), 9, "", 185)
	if err != nil {
		t.Fatal(err)
	}
	if url != "/content-detail/item-185.htm" {
		t.Fatalf("content detail URL = %q", url)
	}
}

func TestCoverCategoryManagement(t *testing.T) {
	server, database, token := newCategoryTestServer(t)
	payload := `{"name":"联系我们","parent_id":0,"order_id":0,"page_type":"cover","list_path":"","list_file_pattern":"contact.html","list_template":"category_list.html","cover_template":"contact.html","detail_path":"content","detail_file_pattern":"{id}.html","detail_template":"content_detail.html"}`
	response := categoryRequest(t, server, token, http.MethodPost, "/api/admin/categories", payload)
	if response.Code != http.StatusOK {
		t.Fatalf("create cover category returned %d: %s", response.Code, response.Body.String())
	}

	var category CategoryItem
	if err := database.QueryRow(`
		SELECT "id", "parent_id", "page_type", "list_path", "list_file_pattern", "cover_template"
		FROM "gocms_category" WHERE "name" = ?`, "联系我们").
		Scan(&category.ID, &category.ParentID, &category.PageType, &category.ListPath, &category.ListFilePattern, &category.CoverTemplate); err != nil {
		t.Fatal(err)
	}
	if category.ID == 0 || category.ParentID != 0 || category.PageType != "cover" || category.ListPath != "" || category.ListFilePattern != "contact.html" || category.CoverTemplate != "contact.html" {
		t.Fatalf("unexpected cover category: %+v", category)
	}

	invalid := `{"name":"联系我们","parent_id":0,"page_type":"list","list_path":"","list_file_pattern":"contact.html","list_template":"category_list.html","cover_template":"contact.html","detail_path":"content","detail_file_pattern":"{id}.html","detail_template":"content_detail.html"}`
	response = categoryRequest(t, server, token, http.MethodPut, "/api/admin/categories/"+strconv.FormatInt(category.ID, 10), invalid)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid list route for cover category returned %d: %s", response.Code, response.Body.String())
	}
}

func TestLinkCategoryManagement(t *testing.T) {
	server, database, token := newCategoryTestServer(t)

	// Enable English language as well
	_, _ = database.Exec(`INSERT INTO "gocms_language" ("code", "name", "is_default", "is_enabled", "is_fallback", "sort_order", "path_prefix") VALUES ('en', 'English', 0, 1, 0, 2, 'en')`)

	payload := `{
		"name": "首页",
		"parent_id": 0,
		"order_id": 1,
		"page_type": "link",
		"link_url": "/",
		"translations": {
			"zh-CN": {"name": "首页", "link_url": "/"},
			"en": {"name": "Home", "link_url": "/en/"}
		}
	}`
	response := categoryRequest(t, server, token, http.MethodPost, "/api/admin/categories", payload)
	if response.Code != http.StatusOK {
		t.Fatalf("create link category returned %d: %s", response.Code, response.Body.String())
	}

	catID := categoryID(t, database, "首页")

	// Verify database row
	var pageType, linkURL string
	if err := database.QueryRow(`SELECT "page_type", "link_url" FROM "gocms_category" WHERE "id" = ?`, catID).Scan(&pageType, &linkURL); err != nil {
		t.Fatal(err)
	}
	if pageType != "link" || linkURL != "/" {
		t.Fatalf("database link category: page_type=%q, link_url=%q", pageType, linkURL)
	}

	// Verify translation query zh-CN
	resZh := categoryRequest(t, server, token, http.MethodGet, "/api/admin/categories?lang=zh-CN", "")
	if resZh.Code != http.StatusOK {
		t.Fatalf("get zh returned %d: %s", resZh.Code, resZh.Body.String())
	}
	var catsZh []CategoryItem
	if err := json.Unmarshal(resZh.Body.Bytes(), &catsZh); err != nil {
		t.Fatal(err)
	}
	if len(catsZh) != 1 || catsZh[0].Name != "首页" || catsZh[0].LinkURL != "/" || catsZh[0].PageType != "link" {
		t.Fatalf("unexpected catsZh: %+v", catsZh)
	}

	// Verify translation query en
	resEn := categoryRequest(t, server, token, http.MethodGet, "/api/admin/categories?lang=en", "")
	if resEn.Code != http.StatusOK {
		t.Fatalf("get en returned %d: %s", resEn.Code, resEn.Body.String())
	}
	var catsEn []CategoryItem
	if err := json.Unmarshal(resEn.Body.Bytes(), &catsEn); err != nil {
		t.Fatal(err)
	}
	if len(catsEn) != 1 || catsEn[0].Name != "Home" || catsEn[0].LinkURL != "/en/" || catsEn[0].PageType != "link" {
		t.Fatalf("unexpected catsEn: %+v", catsEn)
	}

	// Verify that creating content in a link category is rejected
	contentPayload := `{"category_id":` + strconv.FormatInt(catID, 10) + `,"title":"测试文章","body":"<p>测试</p>"}`
	contentResp := categoryRequest(t, server, token, http.MethodPost, "/api/admin/content", contentPayload)
	if contentResp.Code != http.StatusBadRequest {
		t.Fatalf("content creation in link category should fail with 400, got %d: %s", contentResp.Code, contentResp.Body.String())
	}
	if !strings.Contains(contentResp.Body.String(), "链接类型栏目不能发布内容") {
		t.Fatalf("unexpected error message: %s", contentResp.Body.String())
	}
}

func TestCategoryNavPosition(t *testing.T) {
	server, database, token := newCategoryTestServer(t)

	// 1. Create with nav_position = "top"
	topPayload := `{"name":"联系我们","parent_id":0,"order_id":1,"nav_position":"top"}`
	res := categoryRequest(t, server, token, http.MethodPost, "/api/admin/categories", topPayload)
	if res.Code != http.StatusOK {
		t.Fatalf("create top category failed: %d %s", res.Code, res.Body.String())
	}

	// 2. Create without nav_position, should default to "main"
	defaultPayload := `{"name":"产品中心","parent_id":0,"order_id":2}`
	res = categoryRequest(t, server, token, http.MethodPost, "/api/admin/categories", defaultPayload)
	if res.Code != http.StatusOK {
		t.Fatalf("create default category failed: %d %s", res.Code, res.Body.String())
	}

	// 3. Create with invalid nav_position, should normalize to "main"
	invalidPayload := `{"name":"新闻中心","parent_id":0,"order_id":3,"nav_position":"invalid_pos"}`
	res = categoryRequest(t, server, token, http.MethodPost, "/api/admin/categories", invalidPayload)
	if res.Code != http.StatusOK {
		t.Fatalf("create invalid nav_position category failed: %d %s", res.Code, res.Body.String())
	}

	// Verify all created categories via GET
	getRes := categoryRequest(t, server, token, http.MethodGet, "/api/admin/categories", "")
	if getRes.Code != http.StatusOK {
		t.Fatalf("get categories failed: %d %s", getRes.Code, getRes.Body.String())
	}
	var cats []CategoryItem
	if err := json.Unmarshal(getRes.Body.Bytes(), &cats); err != nil {
		t.Fatal(err)
	}
	if len(cats) != 3 {
		t.Fatalf("expected 3 categories, got %d", len(cats))
	}
	catMap := make(map[string]CategoryItem)
	for _, c := range cats {
		catMap[c.Name] = c
	}
	if catMap["联系我们"].NavPosition != "top" {
		t.Fatalf("expected top nav_position, got %q", catMap["联系我们"].NavPosition)
	}
	if catMap["产品中心"].NavPosition != "main" {
		t.Fatalf("expected main nav_position for default, got %q", catMap["产品中心"].NavPosition)
	}
	if catMap["新闻中心"].NavPosition != "main" {
		t.Fatalf("expected normalized main nav_position, got %q", catMap["新闻中心"].NavPosition)
	}

	// 4. Update nav_position to "footer"
	contactID := catMap["联系我们"].ID
	updatePayload := `{"name":"联系我们","parent_id":0,"order_id":1,"nav_position":"footer"}`
	updateRes := categoryRequest(t, server, token, http.MethodPut, "/api/admin/categories/"+strconv.FormatInt(contactID, 10), updatePayload)
	if updateRes.Code != http.StatusOK {
		t.Fatalf("update nav_position failed: %d %s", updateRes.Code, updateRes.Body.String())
	}

	var updatedPos string
	if err := database.QueryRow(`SELECT "nav_position" FROM "gocms_category" WHERE "id" = ?`, contactID).Scan(&updatedPos); err != nil {
		t.Fatal(err)
	}
	if updatedPos != "footer" {
		t.Fatalf("expected updated nav_position to be footer, got %q", updatedPos)
	}

	// 5. Update nav_position to "none"
	nonePayload := `{"name":"联系我们","parent_id":0,"order_id":1,"nav_position":"none"}`
	noneRes := categoryRequest(t, server, token, http.MethodPut, "/api/admin/categories/"+strconv.FormatInt(contactID, 10), nonePayload)
	if noneRes.Code != http.StatusOK {
		t.Fatalf("update nav_position to none failed: %d %s", noneRes.Code, noneRes.Body.String())
	}
	if err := database.QueryRow(`SELECT "nav_position" FROM "gocms_category" WHERE "id" = ?`, contactID).Scan(&updatedPos); err != nil {
		t.Fatal(err)
	}
	if updatedPos != "none" {
		t.Fatalf("expected updated nav_position to be none, got %q", updatedPos)
	}
}

func TestCustomRouteIDAndRouteKey(t *testing.T) {
	server, database, token := newCategoryTestServer(t)

	// 1. Create category with custom route_id
	catPayload := `{"name":"疏水阀","parent_id":0,"order_id":1,"route_id":100,"list_path":"valve","detail_path":"product"}`
	resp := categoryRequest(t, server, token, http.MethodPost, "/api/admin/categories", catPayload)
	if resp.Code != http.StatusOK {
		t.Fatalf("create category failed: %d %s", resp.Code, resp.Body.String())
	}
	catID := categoryID(t, database, "疏水阀")
	var routeID int64
	if err := database.QueryRow(`SELECT "route_id" FROM "gocms_category" WHERE "id" = ?`, catID).Scan(&routeID); err != nil {
		t.Fatal(err)
	}
	if routeID != 100 {
		t.Fatalf("expected route_id 100, got %d", routeID)
	}

	// 2. Update category with new custom route_id
	updateCat := `{"name":"疏水阀","parent_id":0,"order_id":1,"route_id":88,"list_path":"valve","detail_path":"product"}`
	updateResp := categoryRequest(t, server, token, http.MethodPut, "/api/admin/categories/"+strconv.FormatInt(catID, 10), updateCat)
	if updateResp.Code != http.StatusOK {
		t.Fatalf("update category failed: %d %s", updateResp.Code, updateResp.Body.String())
	}
	if err := database.QueryRow(`SELECT "route_id" FROM "gocms_category" WHERE "id" = ?`, catID).Scan(&routeID); err != nil {
		t.Fatal(err)
	}
	if routeID != 88 {
		t.Fatalf("expected updated route_id 88, got %d", routeID)
	}

	// 3. Create content with custom route_key
	contentPayload := `{"title":"BTM7疏水阀","category_id":` + strconv.FormatInt(catID, 10) + `,"route_key":"412"}`
	contentResp := categoryRequest(t, server, token, http.MethodPost, "/api/admin/content", contentPayload)
	if contentResp.Code != http.StatusOK {
		t.Fatalf("create content failed: %d %s", contentResp.Code, contentResp.Body.String())
	}
	var contentID int64
	var routeKey string
	if err := database.QueryRow(`SELECT "id", "route_key" FROM "gocms_content" WHERE "title" = 'BTM7疏水阀'`).Scan(&contentID, &routeKey); err != nil {
		t.Fatal(err)
	}
	if routeKey != "412" {
		t.Fatalf("expected route_key 412, got %q", routeKey)
	}

	// 4. Update content with new custom route_key
	updateContent := `{"title":"BTM7疏水阀","category_id":` + strconv.FormatInt(catID, 10) + `,"route_key":"btm7-valve"}`
	updateContentResp := categoryRequest(t, server, token, http.MethodPut, "/api/admin/content/"+strconv.FormatInt(contentID, 10), updateContent)
	if updateContentResp.Code != http.StatusOK {
		t.Fatalf("update content failed: %d %s", updateContentResp.Code, updateContentResp.Body.String())
	}
	if err := database.QueryRow(`SELECT "route_key" FROM "gocms_content" WHERE "id" = ?`, contentID).Scan(&routeKey); err != nil {
		t.Fatal(err)
	}
	if routeKey != "btm7-valve" {
		t.Fatalf("expected updated route_key btm7-valve, got %q", routeKey)
	}

	// 5. Verify illegal route_key rejected
	invalidPayload := `{"title":"非法路径文章","category_id":` + strconv.FormatInt(catID, 10) + `,"route_key":"../bad/key"}`
	invalidResp := categoryRequest(t, server, token, http.MethodPost, "/api/admin/content", invalidPayload)
	if invalidResp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for illegal route_key, got %d", invalidResp.Code)
	}
}

func TestAdminCategoriesOmitsHeavyFieldsAndSupportsOptionsAndDetail(t *testing.T) {
	server, database, token := newCategoryTestServer(t)
	if _, err := database.Exec(`
		INSERT INTO gocms_language (code, name, is_enabled) VALUES ('en', 'English', 1), ('fr', 'Français', 1);
		INSERT INTO gocms_site (id, name, code, domain) VALUES (2, 'Second Site', 'site-two', 'two.example.test');
	`); err != nil {
		t.Fatal(err)
	}

	largeCover := "<section>" + strings.Repeat("<p>Rich cover page paragraph content.</p>", 1200) + "</section>"
	largeDesc := strings.Repeat("SEO meta description segment. ", 40)

	var firstCatID int64
	for i := 1; i <= 10; i++ {
		res, err := database.Exec(`
			INSERT INTO gocms_category (site_id, name, parent_id, order_id, page_type, route_id, seo_title, description, cover_content, model_id, commerce_enabled)
			VALUES (1, ?, 0, ?, 'cover', ?, 'Base SEO', ?, ?, 2, 1)`,
			"栏目"+strconv.Itoa(i), i, i, largeDesc, largeCover)
		if err != nil {
			t.Fatal(err)
		}
		cid, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		if firstCatID == 0 {
			firstCatID = cid
		}
		for _, lang := range []string{"zh-CN", "en", "fr"} {
			if _, err := database.Exec(`
				INSERT INTO gocms_category_translation (category_id, lang, name, seo_title, description, cover_content, link_url)
				VALUES (?, ?, ?, 'SEO Title', ?, ?, '')`,
				cid, lang, lang+" Category "+strconv.Itoa(i), largeDesc, largeCover); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Seed a category on site 2 as well to verify cross-site isolation.
	site2Res, err := database.Exec(`INSERT INTO gocms_category (site_id, name, parent_id, order_id, route_id, cover_content) VALUES (2, 'Other Site Cat', 0, 1, 1, ?)`, largeCover)
	if err != nil {
		t.Fatal(err)
	}
	site2CatID, _ := site2Res.LastInsertId()

	// 1. Lightweight options mode (?view=options) returns only 7 selector fields.
	optResp := categoryRequest(t, server, token, http.MethodGet, "/api/admin/categories?view=options&lang=en", "")
	if optResp.Code != http.StatusOK {
		t.Fatalf("options returned %d: %s", optResp.Code, optResp.Body.String())
	}
	var rawOptions []map[string]json.RawMessage
	if err := json.Unmarshal(optResp.Body.Bytes(), &rawOptions); err != nil {
		t.Fatal(err)
	}
	if len(rawOptions) != 10 {
		t.Fatalf("expected 10 category options, got %d", len(rawOptions))
	}
	wantOptionFields := []string{"id", "name", "parent_id", "order_id", "page_type", "model_id", "commerce_enabled"}
	for _, entry := range rawOptions {
		if len(entry) != len(wantOptionFields) {
			t.Fatalf("unexpected option fields: %v", entry)
		}
		for _, f := range wantOptionFields {
			if _, ok := entry[f]; !ok {
				t.Fatalf("missing option field %q in %v", f, entry)
			}
		}
	}
	if optResp.Body.Len() > 2048 {
		t.Fatalf("options payload unexpectedly large: %d bytes", optResp.Body.Len())
	}

	// 2. Default tree list omits cover_content, seo_title, description, and translations.
	listResp := categoryRequest(t, server, token, http.MethodGet, "/api/admin/categories?lang=en", "")
	if listResp.Code != http.StatusOK {
		t.Fatalf("list returned %d: %s", listResp.Code, listResp.Body.String())
	}
	var listItems []CategoryItem
	if err := json.Unmarshal(listResp.Body.Bytes(), &listItems); err != nil {
		t.Fatal(err)
	}
	if len(listItems) != 10 || listItems[0].Name != "en Category 1" {
		t.Fatalf("unexpected list items: %+v", listItems)
	}
	for _, item := range listItems {
		if item.CoverContent != "" || item.SEOTitle != "" || item.Description != "" || len(item.Translations) != 0 {
			t.Fatalf("tree list included heavy detail fields: %+v", item)
		}
	}
	if listResp.Body.Len() > 8192 {
		t.Fatalf("tree list payload unexpectedly large: %d bytes", listResp.Body.Len())
	}

	// 3. Single-category detail endpoint returns full cover_content, SEO fields, and all translations.
	detailResp := categoryRequest(t, server, token, http.MethodGet, "/api/admin/categories/"+strconv.FormatInt(firstCatID, 10)+"?lang=en", "")
	if detailResp.Code != http.StatusOK {
		t.Fatalf("detail returned %d: %s", detailResp.Code, detailResp.Body.String())
	}
	var detail CategoryItem
	if err := json.Unmarshal(detailResp.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.CoverContent != largeCover || detail.Description != largeDesc || len(detail.Translations) != 3 || detail.Translations["fr"].CoverContent != largeCover {
		t.Fatalf("detail missing cover_content, description, or translations: translations=%d", len(detail.Translations))
	}

	// Cross-site category detail must return 404.
	crossResp := categoryRequest(t, server, token, http.MethodGet, "/api/admin/categories/"+strconv.FormatInt(site2CatID, 10), "")
	if crossResp.Code != http.StatusNotFound {
		t.Fatalf("cross-site category detail returned %d, want 404", crossResp.Code)
	}

	// 4. Content-only editor can read options/list for content selector, but cannot read full category detail without categories permission.
	if _, err := database.Exec(`
		INSERT INTO gocms_admin_group (id, name, permissions) VALUES (10, 'ContentOnly', '["content","content.edit"]');
		INSERT INTO gocms_admin_user (username, password_hash, group_id, is_super, disabled) VALUES ('editor_only', 'x', 10, 0, 0);
	`); err != nil {
		t.Fatal(err)
	}
	editorToken, err := server.createSession("editor_only")
	if err != nil {
		t.Fatal(err)
	}
	if r := categoryRequest(t, server, editorToken, http.MethodGet, "/api/admin/categories?view=options&lang=en", ""); r.Code != http.StatusOK {
		t.Fatalf("content editor options returned %d: %s", r.Code, r.Body.String())
	}
	if r := categoryRequest(t, server, editorToken, http.MethodGet, "/api/admin/categories/"+strconv.FormatInt(firstCatID, 10), ""); r.Code != http.StatusForbidden {
		t.Fatalf("content editor detail without categories permission returned %d, want 403", r.Code)
	}
}
