package generator

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"gocms/internal/db"

	"golang.org/x/net/html"
)

//go:embed content-protection.js
var contentProtectionJS string

//go:embed devtools-detector-2.0.25.js
var devToolsDetectorJS string

const (
	protectedBodyStart      = "<!--gocms-copy-start-->"
	protectedBodyEnd        = "<!--gocms-copy-end-->"
	contentProtectionAsset  = "_gocms/content-protection.js"
	devToolsDetectorAsset   = "_gocms/devtools-detector-2.0.25.js"
	devToolsGoogleAsset     = "_gocms/content-protection-google-search.js"
	devToolsSearchConfig    = "_gocms/devtools-search.json"
	contentProtectionScript = `<script defer src="/` + contentProtectionAsset + `"`
)

var removeCopyMarkers = strings.NewReplacer(protectedBodyStart, "", protectedBodyEnd, "")

type DevToolsSearch struct {
	Domain        string `json:"domain"`
	DebugShortcut string `json:"debug_shortcut,omitempty"`
}

func (c *content) addContentProtectionAssets() error {
	detectDevTools := c.settings[db.DevToolsDetectionSetting] == "true"
	redirect := detectDevTools && c.devToolsSearch.Domain != ""
	var searchConfig []byte
	if redirect {
		var err error
		searchConfig, err = json.Marshal(c.devToolsSearch)
		if err != nil {
			return err
		}
	}
	assets := []struct {
		path    string
		source  string
		enabled bool
	}{
		{contentProtectionAsset, contentProtectionJS, detectDevTools || c.settings[db.ContentCopyProtectionSetting] == "true"},
		{devToolsDetectorAsset, devToolsDetectorJS, detectDevTools},
		{devToolsGoogleAsset, contentProtectionJS, redirect},
		{devToolsSearchConfig, string(searchConfig), redirect},
	}
	for _, asset := range assets {
		if !asset.enabled {
			continue
		}
		if c.pages[asset.path] != nil || c.detailOwners[asset.path] != "" {
			return fmt.Errorf("内容保护资源与发布路径冲突: %s", asset.path)
		}
		c.pages[asset.path] = []byte(asset.source)
	}
	return nil
}

func (c *content) protectPage(tmpl *template.Template, row Row, page string, detail bool) string {
	marked := page
	if detail && c.settings[db.ContentCopyProtectionSetting] == "true" {
		marked = markProtectedBody(tmpl, row, page)
	}
	if c.settings[db.DevToolsDetectionSetting] == "true" {
		return AddDevToolsDetection(marked, c.lang, c.devToolsSearch)
	}
	if marked != page {
		return insertContentProtectionScripts(marked, contentProtectionScript+`></script>`)
	}
	return page
}

// AddDevToolsDetection adds the published detector and its page integration.
func AddDevToolsDetection(page, language string, search DevToolsSearch) string {
	scripts := `<script defer src="/` + devToolsDetectorAsset + `"></script>`
	if search.Domain != "" {
		// Published copies of the notice script can remain cached at its original URL.
		scripts += `<script defer src="/` + devToolsGoogleAsset + `" data-gocms-devtools-search-domain="` + esc(search.Domain) + `"`
		if search.DebugShortcut != "" {
			scripts += ` data-gocms-devtools-debug-shortcut="` + esc(search.DebugShortcut) + `"`
		}
	} else {
		scripts += contentProtectionScript
	}
	if !strings.Contains(page, protectedBodyStart) {
		scripts += ` data-gocms-devtools-only`
	}
	scripts += ` data-gocms-devtools-lang="` + esc(language) + `"></script>`
	return insertContentProtectionScripts(page, scripts)
}

// PublishedDevToolsDetection reports the detection mode active in an output directory.
func PublishedDevToolsDetection(web string) (enabled bool, search DevToolsSearch) {
	for _, asset := range []string{devToolsDetectorAsset, contentProtectionAsset} {
		info, err := os.Stat(filepath.Join(web, filepath.FromSlash(asset)))
		if err != nil || !info.Mode().IsRegular() {
			return false, DevToolsSearch{}
		}
	}
	config, err := os.ReadFile(filepath.Join(web, filepath.FromSlash(devToolsSearchConfig)))
	if err == nil && json.Unmarshal(config, &search) == nil && search.Domain != "" {
		if info, err := os.Stat(filepath.Join(web, filepath.FromSlash(devToolsGoogleAsset))); err == nil && info.Mode().IsRegular() {
			return true, search
		}
	}
	return true, DevToolsSearch{}
}

func insertContentProtectionScripts(page, scripts string) string {
	offset := contentProtectionScriptOffset(page)
	return page[:offset] + scripts + page[offset:]
}

func markProtectedBody(tmpl *template.Template, row Row, page string) string {
	if strings.TrimSpace(row["body"]) == "" || strings.Contains(page, protectedBodyStart) || strings.Contains(page, protectedBodyEnd) {
		return page
	}

	// Probe the template with marked content to identify where it actually emits
	// the body, even if the same text also appears in a title or other field.
	markedRow := maps.Clone(row)
	markedRow["body"] = protectedBodyStart + row["body"] + protectedBodyEnd
	markedRow["content"] = markedRow["body"]
	var output strings.Builder
	if err := tmpl.Execute(&output, markedRow); err != nil {
		return page
	}
	marked := output.String()
	if strings.Count(marked, protectedBodyStart) != 1 || strings.Count(marked, protectedBodyEnd) != 1 || removeCopyMarkers.Replace(marked) != page {
		return page
	}

	// Only sibling comments in the rendered body can delimit a normal selection.
	// The HTML parser also keeps markers inside attributes or raw text inert.
	doc, err := html.Parse(strings.NewReader(marked))
	if err != nil {
		return page
	}
	for node := range doc.Descendants() {
		if node.Type != html.CommentNode || node.Data != "gocms-copy-end" {
			continue
		}
		if hasProtectedBodyStart(node) {
			return marked
		}
		break
	}
	return page
}

func hasProtectedBodyStart(end *html.Node) bool {
	for parent := end.Parent; parent != nil && parent.Namespace == "" && parent.Data != "template"; parent = parent.Parent {
		if parent.Type != html.ElementNode || parent.Data != "body" {
			continue
		}
		for node := end.PrevSibling; node != nil; node = node.PrevSibling {
			if node.Type == html.CommentNode && node.Data == "gocms-copy-start" {
				return true
			}
		}
		break
	}
	return false
}

// Prefer the explicit head. With a fragment or an omitted head, put the script
// before the body so it does not affect the theme's body element selectors.
func contentProtectionScriptOffset(page string) int {
	tokens := html.NewTokenizer(strings.NewReader(page))
	offset, implicitHead := 0, 0
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return implicitHead
		case html.DoctypeToken:
			implicitHead = offset + len(tokens.Raw())
		case html.StartTagToken:
			name, _ := tokens.TagName()
			switch string(name) {
			case "html":
				implicitHead = offset + len(tokens.Raw())
			case "body":
				return implicitHead
			}
		case html.EndTagToken:
			name, _ := tokens.TagName()
			if string(name) == "head" {
				return offset
			}
		}
		offset += len(tokens.Raw())
	}
}
