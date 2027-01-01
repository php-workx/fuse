package webui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/php-workx/fuse/internal/monitor"
)

const (
	apiPrefix         = "/api/v1/"
	maxResponse       = 1 << 20
	maxRequestBody    = 1024
	indexAsset        = "index.html"
	cacheHeader       = "Cache-Control"
	contentTypeHeader = "Content-Type"
	notFoundMessage   = "Not found"
)

type Handler struct {
	host, origin string
	readOnly     bool
	auth         *authStore
	feed         *changeFeed
	reader       *monitor.Reader
	index        []byte
	files        map[string]staticAsset
	concurrent   chan struct{}
}

type staticAsset struct {
	data        []byte
	contentType string
	immutable   bool
}

// NewHandler accepts an exact address resolved from the loopback listener.
// It starts read-only; the foreground server explicitly enables authorized mutations.
func NewHandler(host string, reader *monitor.Reader) (*Handler, error) {
	origin, err := localOrigin(host)
	if err != nil || reader == nil {
		return nil, errors.New("invalid local console address or reader")
	}
	h := &Handler{
		host: host, origin: origin, readOnly: true, auth: newAuth(time.Now), reader: reader,
		files: map[string]staticAsset{}, concurrent: make(chan struct{}, 16),
	}
	assets := Assets()
	err = fs.WalkDir(assets, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		contentType, immutable := assetType(name)
		if contentType == "" {
			return nil
		}
		data, err := fs.ReadFile(assets, name)
		if err != nil {
			return err
		}
		if name == indexAsset {
			h.index = data
		} else {
			h.files[name] = staticAsset{data: data, contentType: contentType, immutable: immutable}
		}
		return nil
	})
	if err != nil || len(h.index) == 0 || !bytes.Contains(h.index, []byte("</head>")) {
		return nil, errors.New("embedded console unavailable")
	}
	feed, err := newChangeFeed(h.reader, h.auth)
	if err != nil {
		return nil, err
	}
	h.feed = feed
	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	securityHeaders(w.Header(), "")
	if !h.allowedRequest(r) {
		webError(w, 403, "forbidden", "Local console request refused")
		return
	}
	// Long-lived authenticated streams have their own bounded subscriber pool.
	if r.URL.Path == apiPrefix+"stream" {
		h.serveAPI(w, r)
		return
	}
	select {
	case h.concurrent <- struct{}{}:
		defer func() { <-h.concurrent }()
	default:
		webError(w, 429, "busy", "Local console busy")
		return
	}
	if strings.HasPrefix(r.URL.Path, apiPrefix) {
		h.serveAPI(w, r)
		return
	}
	h.serveStatic(w, r)
}

func (h *Handler) allowedRequest(r *http.Request) bool {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || ip != "127.0.0.1" || r.Host != h.host || r.URL.IsAbs() || r.URL.Opaque != "" || r.Method == http.MethodOptions {
		return false
	}
	if !strings.HasPrefix(r.RequestURI, "/") || strings.Contains(r.URL.Path, "\\") || r.URL.RawPath != "" || path.Clean(r.URL.Path) != r.URL.Path {
		return false
	}
	for key := range r.Header {
		lower := strings.ToLower(key)
		if lower == "forwarded" || lower == "via" || lower == "x-real-ip" || strings.HasPrefix(lower, "x-forwarded-") || strings.HasPrefix(lower, "proxy-") {
			return false
		}
	}
	origins := r.Header.Values("Origin")
	if len(origins) > 1 || (len(origins) == 1 && origins[0] != h.origin) || (r.Method == http.MethodPost && len(origins) != 1) {
		return false
	}
	fetch := r.Header.Values("Sec-Fetch-Site")
	if len(fetch) > 1 {
		return false
	}
	if len(fetch) == 1 && fetch[0] != "same-origin" {
		// Only tokenless, navigational static GETs may be opened from the terminal.
		if strings.HasPrefix(r.URL.Path, apiPrefix) || fetch[0] != "none" || r.Method != http.MethodGet {
			return false
		}
	}
	return true
}

func securityHeaders(header http.Header, nonce string) {
	csp := "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'"
	if nonce != "" {
		csp += " 'nonce-" + nonce + "'"
	}
	csp += "; style-src-attr 'none'; img-src 'self' data:; font-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'"
	header.Set("Content-Security-Policy", csp)
	header.Set("X-Frame-Options", "DENY")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
	header.Set("Cross-Origin-Resource-Policy", "same-origin")
	header.Set(cacheHeader, "no-store")
}

func (h *Handler) serveStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		webError(w, 405, "method", "Method not supported")
		return
	}
	if r.URL.RawQuery != "" {
		webError(w, 404, "not_found", notFoundMessage)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" || name == indexAsset {
		h.serveIndex(w)
		return
	}
	asset, ok := h.files[name]
	if !ok {
		webError(w, 404, "not_found", notFoundMessage)
		return
	}
	w.Header().Set(contentTypeHeader, asset.contentType)
	if asset.immutable {
		w.Header().Set(cacheHeader, "public, max-age=31536000, immutable")
	}
	_, _ = io.Copy(w, bytes.NewReader(asset.data))
}

func assetType(name string) (string, bool) {
	switch {
	case name == indexAsset:
		return "text/html; charset=utf-8", false
	case name == "THIRD_PARTY_NOTICES.md":
		return "text/plain; charset=utf-8", false
	case strings.HasPrefix(name, "assets/") && strings.HasSuffix(name, ".css"):
		return "text/css; charset=utf-8", true
	case strings.HasPrefix(name, "assets/") && strings.HasSuffix(name, ".js"):
		return "application/javascript; charset=utf-8", true
	default:
		return "", false
	}
}

func (h *Handler) serveIndex(w http.ResponseWriter) {
	nonce, err := randomToken()
	if err != nil {
		webError(w, 503, "unavailable", "Console unavailable")
		return
	}
	securityHeaders(w.Header(), nonce)
	w.Header().Set(contentTypeHeader, "text/html; charset=utf-8")
	// The template is fixed embedded HTML; the only substitution is a random nonce.
	html := strings.Replace(string(h.index), "</head>", `<meta name="fuse-csp-nonce" content="`+nonce+`"></head>`, 1)
	_, _ = io.WriteString(w, html)
}

type publicError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func webError(w http.ResponseWriter, status int, code, message string) {
	// The response contains only fixed messages and an unrelated diagnostic ID.
	id, _ := randomToken()
	if len(id) > 16 {
		id = id[:16]
	}
	writeJSON(w, status, publicError{Code: code, Message: message, RequestID: id})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil || len(data) > maxResponse {
		status = http.StatusServiceUnavailable
		data = []byte(`{"code":"unavailable","message":"Response unavailable","request_id":""}`)
	}
	w.Header().Set(contentTypeHeader, "application/json; charset=utf-8")
	w.Header().Set(cacheHeader, "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func (h *Handler) authorization(r *http.Request) (sessionID, error) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return sessionID{}, errUnauthorized
	}
	token, ok := strings.CutPrefix(values[0], "Bearer ")
	if !ok {
		return sessionID{}, errUnauthorized
	}
	activity := r.Header.Values("X-Fuse-Activity")
	return h.auth.authenticate(token, len(activity) == 1 && activity[0] == "1")
}

func authError(w http.ResponseWriter, err error) {
	if errors.Is(err, errRate) {
		w.Header().Set("Retry-After", "60")
		webError(w, 429, "rate_limited", "Try again later")
		return
	}
	webError(w, 401, "unauthorized", "Pair with the local console")
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	webError(w, 405, "method", "Method not supported")
	return false
}

func invalidQuery(w http.ResponseWriter) { webError(w, 400, "invalid_query", "Invalid console query") }

// Reject any unexpected query string or a body on routes that take none.
func noParameters(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.RawQuery != "" {
		invalidQuery(w)
		return false
	}
	return noBody(w, r)
}

func noBody(w http.ResponseWriter, r *http.Request) bool {
	if r.ContentLength > maxRequestBody {
		webError(w, 413, "too_large", "Request too large")
		return false
	}
	if r.Body == nil || r.Body == http.NoBody {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	data, err := io.ReadAll(r.Body)
	if len(data) != 0 || err != nil {
		webError(w, 400, "invalid_body", "Unexpected request body")
		return false
	}
	return true
}

func (h *Handler) Close() {
	h.auth.close()
	if h.feed != nil {
		h.feed.close()
	}
}

func hostForPort(port int) string { return fmt.Sprintf("127.0.0.1:%d", port) }
