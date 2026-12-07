package site

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gocms/internal/db"
)

func (s *Server) serveAdminApp(w http.ResponseWriter, r *http.Request) {
	base := s.adminBasePath()
	if strings.EqualFold(r.URL.Path, base) {
		http.Redirect(w, r, base+"/", http.StatusTemporaryRedirect)
		return
	}
	if s.frontendDevProxy != nil && base == db.DefaultAdminPath {
		s.frontendDevProxy.ServeHTTP(w, r)
		return
	}
	s.serveStaticAdminApp(w, r)
}

func trimAdminPrefix(urlPath, base string) (string, bool) {
	prefix := base + "/"
	if len(urlPath) < len(prefix) || !strings.EqualFold(urlPath[:len(prefix)], prefix) {
		return "", false
	}
	return urlPath[len(prefix):], true
}

func renderAdminIndexHTML(raw []byte, base string) []byte {
	const headTag = "<head>"
	idx := bytes.Index(raw, []byte(headTag))
	if idx < 0 {
		return raw
	}
	baseJSON, err := json.Marshal(base)
	if err != nil {
		return raw
	}
	injection := `<base href="` + base + `/" /><script>window.__GOCMS_ADMIN_BASE__=` + string(baseJSON) + `</script>`
	out := make([]byte, 0, len(raw)+len(injection))
	out = append(out, raw[:idx+len(headTag)]...)
	out = append(out, injection...)
	out = append(out, raw[idx+len(headTag):]...)
	return out
}

func writeAdminIndexHTML(w http.ResponseWriter, raw []byte, base string) {
	rendered := renderAdminIndexHTML(raw, base)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(rendered)
}

func (s *Server) serveStaticAdminApp(w http.ResponseWriter, r *http.Request) {
	if s.frontendFS != nil {
		s.serveEmbeddedAdminApp(w, r)
		return
	}
	base := s.adminBasePath()
	rel, ok := trimAdminPrefix(r.URL.Path, base)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if rel == "" {
		rel = "index.html"
	}
	if strings.Contains(rel, "..") {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(s.frontendRoot, filepath.FromSlash(rel))
	isIndex := rel == "index.html"
	if info, e := os.Stat(p); e != nil || info.IsDir() {
		if filepath.Ext(rel) != "" {
			http.NotFound(w, r)
			return
		}
		p = filepath.Join(s.frontendRoot, "index.html")
		isIndex = true
	}
	if isIndex {
		data, err := os.ReadFile(p)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		writeAdminIndexHTML(w, data, base)
		return
	}
	http.ServeFile(w, r, p)
}

func (s *Server) serveEmbeddedAdminApp(w http.ResponseWriter, r *http.Request) {
	base := s.adminBasePath()
	if strings.EqualFold(r.URL.Path, base) {
		http.Redirect(w, r, base+"/", http.StatusTemporaryRedirect)
		return
	}
	relative, ok := trimAdminPrefix(r.URL.Path, base)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if relative == "" {
		relative = "index.html"
	}
	clean := path.Clean(relative)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(relative, "/") {
		http.NotFound(w, r)
		return
	}
	info, err := fs.Stat(s.frontendFS, clean)
	if err != nil || info.IsDir() {
		if filepath.Ext(clean) != "" {
			http.NotFound(w, r)
			return
		}
		clean = "index.html"
	}
	if clean == "index.html" {
		data, err := fs.ReadFile(s.frontendFS, clean)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		writeAdminIndexHTML(w, data, base)
		return
	}
	request := r.Clone(r.Context())
	request.URL.Path = "/" + clean
	request.URL.RawPath = ""
	http.FileServer(http.FS(s.frontendFS)).ServeHTTP(w, request)
}

func (s *Server) ConfigureEmbeddedFrontend(frontend fs.FS) {
	s.frontendFS = frontend
}

func (s *Server) ConfigureFrontendDev(targetURL string) error {
	trimmed := strings.TrimSpace(targetURL)
	if trimmed == "" {
		s.frontendDevProxy = nil
		return nil
	}
	target, err := url.Parse(trimmed)
	if err != nil {
		return err
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalDirector(req)
		req.Host = target.Host
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, req *http.Request, err error) {
		s.serveStaticAdminApp(w, req)
	}
	s.frontendDevProxy = proxy
	return nil
}
