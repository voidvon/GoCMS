package generator

import (
	_ "embed"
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
	contentProtectionScript = `<script defer src="/` + contentProtectionAsset + `"`
)

var removeCopyMarkers = strings.NewReplacer(protectedBodyStart, "", protectedBodyEnd, "")

func (c *content) addContentProtectionAssets() error {
	detectDevTools := c.settings[db.DevToolsDetectionSetting] == "true"
	assets := []struct {
		path    string
		source  string
		enabled bool
	}{
		{contentProtectionAsset, contentProtectionJS, detectDevTools || c.settings[db.ContentCopyProtectionSetting] == "true"},
		{devToolsDetectorAsset, devToolsDetectorJS, detectDevTools},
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
		return AddDevToolsDetection(marked, c.lang)
	}
	if marked != page {
		return insertContentProtectionScripts(marked, contentProtectionScript+`></script>`)
	}
	return page
}

// AddDevToolsDetection adds the published detector and its page integration.
func AddDevToolsDetection(page, language string) string {
	scripts := `<script defer src="/` + devToolsDetectorAsset + `"></script>` +
		contentProtectionScript
	if !strings.Contains(page, protectedBodyStart) {
		scripts += ` data-gocms-devtools-only`
	}
	scripts += ` data-gocms-devtools-lang="` + esc(language) + `"></script>`
	return insertContentProtectionScripts(page, scripts)
}

// DevToolsDetectionPublished reports whether a public output directory has both scripts.
func DevToolsDetectionPublished(web string) bool {
	for _, asset := range []string{devToolsDetectorAsset, contentProtectionAsset} {
		info, err := os.Stat(filepath.Join(web, filepath.FromSlash(asset)))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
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
