package webui

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/monitor"
)

type sessionView struct {
	ReadOnly      bool      `json:"read_only"`
	ExpiresAt     time.Time `json:"expires_at"`
	IdleExpiresAt time.Time `json:"idle_expires_at"`
	ServerTime    time.Time `json:"server_time"`
}

func (a *authStore) view(id sessionID) (sessionView, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.prune(now)
	s := a.sessions[id]
	if s == nil {
		return sessionView{}, errUnauthorized
	}
	return sessionView{ReadOnly: true, ExpiresAt: s.created.Add(absoluteTTL), IdleExpiresAt: s.lastActivity.Add(idleTTL), ServerTime: now}, nil
}

func (h *Handler) serveAPI(w http.ResponseWriter, r *http.Request) {
	route := strings.TrimPrefix(r.URL.Path, apiPrefix)
	if route == "session/pair" {
		h.pairRoute(w, r)
		return
	}
	id, err := h.authorization(r)
	if err != nil {
		authError(w, err)
		return
	}
	switch route {
	case "session":
		if !requireMethod(w, r, http.MethodGet) || !noParameters(w, r) {
			return
		}
		view, err := h.auth.view(id)
		if err != nil {
			authError(w, err)
			return
		}
		view.ReadOnly = h.readOnly
		writeJSON(w, 200, view)
	case "session/logout":
		if !requireMethod(w, r, http.MethodPost) || !noParameters(w, r) {
			return
		}
		h.auth.revoke(id)
		if h.auth.activeCount() == 0 {
			h.feed.summary.reset()
		}
		writeJSON(w, 200, struct {
			LoggedOut bool `json:"logged_out"`
		}{true})
	case "stream":
		h.streamRoute(w, r, id)
	case "status":
		if !requireMethod(w, r, http.MethodGet) || !noParameters(w, r) {
			return
		}
		writeJSON(w, 200, h.reader.Status(r.Context()))
	case "summary", "exports/stats":
		h.summaryRoute(w, r, route == "exports/stats")
	case "events", "exports/events":
		h.eventsRoute(w, r, route == "exports/events")
	case "pending":
		h.pendingRoute(w, r, id)
	case "grants":
		h.grantsRoute(w, r, id)
	default:
		h.dynamicRoute(w, r, id, route)
	}
}

func (h *Handler) pairRoute(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if r.URL.RawQuery != "" {
		invalidQuery(w)
		return
	}
	if r.ContentLength > maxRequestBody {
		webError(w, 413, "too_large", "Request too large")
		return
	}
	media, params, err := mime.ParseMediaType(r.Header.Get(contentTypeHeader))
	if err != nil || media != "application/json" || (len(params) > 0 && (len(params) != 1 || !strings.EqualFold(params["charset"], "utf-8"))) {
		webError(w, 400, "invalid_body", "Expected JSON pairing request")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	code, err := decodePairCode(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			webError(w, 413, "too_large", "Request too large")
		} else {
			webError(w, 400, "invalid_body", "Invalid pairing request")
		}
		return
	}
	token, err := h.auth.pair(code)
	if err != nil {
		authError(w, err)
		return
	}
	id, _ := tokenID(token)
	view, err := h.auth.view(id)
	if err != nil {
		authError(w, err)
		return
	}
	view.ReadOnly = h.readOnly
	writeJSON(w, 200, struct {
		sessionView
		Token string `json:"token"`
	}{view, token})
}

// A streaming decoder enforces exactly one named string field, rejecting duplicate
// keys and trailing JSON instead of permitting last-key-wins interpretation.
func decodePairCode(body io.Reader) (string, error) {
	d := json.NewDecoder(body)
	first, err := d.Token()
	if err != nil {
		return "", err
	}
	if first != json.Delim('{') {
		return "", db.ErrReadQuery
	}
	name, err := d.Token()
	if err != nil {
		return "", err
	}
	if name != "code" {
		return "", db.ErrReadQuery
	}
	var code string
	if decodeErr := d.Decode(&code); decodeErr != nil {
		return "", decodeErr
	}
	end, err := d.Token()
	if err != nil {
		return "", err
	}
	if end != json.Delim('}') {
		return "", db.ErrReadQuery
	}
	if _, err = d.Token(); !errors.Is(err, io.EOF) {
		if err != nil {
			return "", err
		}
		return "", db.ErrReadQuery
	}
	return code, nil
}

func (h *Handler) summaryRoute(w http.ResponseWriter, r *http.Request, export bool) {
	if !requireMethod(w, r, http.MethodGet) || !noBody(w, r) {
		return
	}
	window, err := parseRange(r.URL.RawQuery, time.Now().UTC())
	if err != nil {
		invalidQuery(w)
		return
	}
	if export {
		summary, readErr := h.reader.StatsV2(r.Context(), window)
		if readErr != nil {
			readError(w, readErr)
			return
		}
		writeJSON(w, 200, struct {
			SchemaVersion int             `json:"schema_version"`
			Report        db.EventSummary `json:"report"`
		}{2, summary})
		return
	}
	summary, err := h.feed.summary.get(r.Context(), window, !r.URL.Query().Has("from"))
	if err != nil {
		readError(w, err)
		return
	}
	writeJSON(w, 200, summary)
}

func (h *Handler) eventsRoute(w http.ResponseWriter, r *http.Request, export bool) {
	if !requireMethod(w, r, http.MethodGet) || !noBody(w, r) {
		return
	}
	query, err := parseEvents(r.URL.RawQuery, time.Now().UTC())
	if err != nil {
		invalidQuery(w)
		return
	}
	page, err := h.reader.Events(r.Context(), query)
	if err != nil {
		readError(w, err)
		return
	}
	if export {
		writeJSON(w, 200, monitor.EventsV2FromRead(page))
		return
	}
	writeJSON(w, 200, struct {
		db.ReadEventPage
		From  time.Time `json:"from"`
		Until time.Time `json:"until"`
	}{ReadEventPage: page, From: query.Window.From, Until: query.Window.Until})
}

func (h *Handler) dynamicRoute(w http.ResponseWriter, r *http.Request, id sessionID, route string) {
	parts := strings.Split(route, "/")
	if len(parts) < 2 || len(parts) > 3 {
		webError(w, 404, "not_found", notFoundMessage)
		return
	}
	reveal := len(parts) == 3 && parts[2] == "reveal"
	if len(parts) == 3 && !reveal {
		if parts[0] == "pending" && parts[2] == "response" {
			h.pendingResponse(w, r, id, parts[1])
			return
		}
		if parts[0] == "grants" && parts[2] == "revoke" {
			h.grantRevoke(w, r, id, parts[1])
			return
		}
		webError(w, 404, "not_found", notFoundMessage)
		return
	}
	method := http.MethodGet
	if reveal {
		method = http.MethodPost
	}
	if !requireMethod(w, r, method) || !noParameters(w, r) {
		return
	}
	switch parts[0] {
	case "events":
		h.eventDetail(w, r, parts[1], reveal)
	case "pending":
		h.pendingDetail(w, r, id, parts[1], reveal)
	default:
		webError(w, 404, "not_found", notFoundMessage)
	}
}

func (h *Handler) eventDetail(w http.ResponseWriter, r *http.Request, value string, reveal bool) {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id < 1 {
		invalidQuery(w)
		return
	}
	if reveal {
		detail, readErr := h.reader.RevealEvent(r.Context(), id)
		if readErr != nil {
			readError(w, readErr)
			return
		}
		writeJSON(w, 200, detail)
		return
	}
	detail, err := h.reader.Event(r.Context(), id)
	if err != nil {
		readError(w, err)
		return
	}
	writeJSON(w, 200, detail)
}

type (
	pendingItem struct {
		monitor.PendingSummary
		Handle string `json:"handle"`
	}
	pendingPage struct {
		Items      []pendingItem `json:"items"`
		Database   string        `json:"database"`
		Secret     string        `json:"secret"`
		Rejected   int           `json:"rejected_in_page"`
		NextCursor string        `json:"next_cursor,omitempty"`
	}
)

func (h *Handler) pendingRoute(w http.ResponseWriter, r *http.Request, id sessionID) {
	if !requireMethod(w, r, http.MethodGet) || !noBody(w, r) {
		return
	}
	values, err := parseQuery(r.URL.RawQuery, "limit", "cursor")
	if err != nil {
		invalidQuery(w)
		return
	}
	limit, err := parseLimit(values)
	if err != nil {
		invalidQuery(w)
		return
	}
	after, err := h.auth.resolveCursor(id, values.Get("cursor"))
	if err != nil {
		invalidQuery(w)
		return
	}
	page, err := h.reader.Pending(r.Context(), monitor.PendingQuery{After: after, Limit: limit})
	if err != nil {
		readError(w, err)
		return
	}
	result := pendingPage{Items: []pendingItem{}, Database: page.Database, Secret: page.Secret, Rejected: page.Rejected}
	for _, item := range page.Items {
		handle, handleErr := h.auth.pendingHandle(id, item)
		if errors.Is(handleErr, errHandle) {
			continue
		}
		if handleErr != nil {
			readError(w, handleErr)
			return
		}
		result.Items = append(result.Items, pendingItem{PendingSummary: item, Handle: handle})
	}
	result.NextCursor, err = h.auth.pendingCursor(id, page.NextAfter)
	if err != nil {
		readError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func (h *Handler) pendingDetail(w http.ResponseWriter, r *http.Request, id sessionID, handle string, reveal bool) {
	entry, err := h.auth.resolveHandle(id, handle)
	if err != nil {
		readError(w, err)
		return
	}
	detail, err := h.reader.RevealPending(r.Context(), entry.localID)
	if err != nil {
		readError(w, err)
		return
	}
	if detail.Summary.LocalTag() != entry.tag {
		webError(w, 409, "stale", "Request changed; refresh the pending queue")
		return
	}
	if _, err = h.auth.resolveHandle(id, handle); err != nil {
		readError(w, err)
		return
	}
	item := pendingItem{PendingSummary: detail.Summary, Handle: handle}
	if !reveal {
		writeJSON(w, 200, struct {
			Summary  pendingItem `json:"summary"`
			Complete bool        `json:"complete"`
			Scopes   []string    `json:"scopes"`
		}{item, detail.Complete, detail.Scopes})
		return
	}
	var revision string
	if !h.readOnly {
		revision, err = h.auth.revealRevision(id, handle, entry.tag)
		if err != nil {
			readError(w, err)
			return
		}
	}
	// The embedding shadow prevents the server-local identity from being sent.
	writeJSON(w, 200, struct {
		monitor.PendingDetail
		Summary  pendingItem `json:"summary"`
		Revision string      `json:"revision,omitempty"`
	}{detail, item, revision})
}

func readError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrReadQuery):
		invalidQuery(w)
	case errors.Is(err, sql.ErrNoRows) || errors.Is(err, os.ErrNotExist) || errors.Is(err, errHandle):
		webError(w, 404, "not_found", "Not found or no longer pending")
	case errors.Is(err, approve.ErrPendingExpired):
		webError(w, 410, "expired", "Pending request expired")
	case errors.Is(err, errRate) || errors.Is(err, errUnauthorized):
		authError(w, err)
	default:
		webError(w, 503, "unavailable", "Local data unavailable or failed integrity verification")
	}
}
