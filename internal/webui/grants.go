package webui

import (
	"errors"
	"net/http"
	"time"

	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/monitor"
)

const grantHandleTTL = 5 * time.Minute

type grantItem struct {
	monitor.GrantSummary
	Handle   string `json:"handle"`
	Revision string `json:"revision,omitempty"`
}

func (a *authStore) grantHandle(id sessionID, item monitor.GrantSummary, allowRevoke bool) (grantItem, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.prune(now)
	s := a.sessions[id]
	if s == nil {
		return grantItem{}, errUnauthorized
	}
	for handle, entry := range s.grantHandles {
		if !now.Before(entry.expires) {
			delete(s.grantHandles, handle)
			delete(s.grantByLocal, entry.localID+"\x00"+entry.tag)
		}
	}
	local := item.LocalID() + "\x00" + item.LocalTag()
	handle := s.grantByLocal[local]
	entry := s.grantHandles[handle]
	if handle == "" {
		if len(s.grantHandles) >= maxHandles {
			return grantItem{}, errRate
		}
		var err error
		handle, err = randomToken()
		if err != nil {
			return grantItem{}, err
		}
		entry = handleEntry{localID: item.LocalID(), tag: item.LocalTag(), expires: now.Add(grantHandleTTL)}
	}
	if !allowRevoke || !item.Revocable {
		entry.revision = ""
	}
	s.grantHandles[handle] = entry
	s.grantByLocal[local] = handle
	return grantItem{GrantSummary: item, Handle: handle}, nil
}

// Explicit grant reveal invalidates the previous revision and reserves a
// generation before reading sensitive metadata.
func (a *authStore) beginGrantReveal(id sessionID, handle string) (handleEntry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.prune(now)
	s := a.sessions[id]
	if s == nil {
		return handleEntry{}, errUnauthorized
	}
	entry, ok := s.grantHandles[handle]
	if !ok || !now.Before(entry.expires) {
		return handleEntry{}, errHandle
	}
	entry.revealGeneration++
	entry.revision = ""
	s.grantHandles[handle] = entry
	return entry, nil
}

func (a *authStore) finishGrantReveal(id sessionID, handle string, previous handleEntry, canRevoke bool) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.prune(now)
	s := a.sessions[id]
	if s == nil {
		return "", errUnauthorized
	}
	entry, ok := s.grantHandles[handle]
	if !ok || !now.Before(entry.expires) {
		return "", errHandle
	}
	if entry.tag != previous.tag || entry.revealGeneration != previous.revealGeneration {
		return "", errStaleRevision
	}
	if !canRevoke {
		return "", nil
	}
	revision, err := randomToken()
	if err != nil {
		return "", err
	}
	entry.revision = revision
	s.grantHandles[handle] = entry
	return revision, nil
}

func (h *Handler) grantReveal(w http.ResponseWriter, r *http.Request, id sessionID, handle string) {
	entry, err := h.auth.beginGrantReveal(id, handle)
	if err != nil {
		readError(w, err)
		return
	}
	detail, err := h.reader.RevealGrant(r.Context(), entry.localID, entry.tag)
	if err != nil {
		readError(w, err)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	revision, err := h.auth.finishGrantReveal(id, handle, entry, !h.readOnly && detail.Summary.Revocable)
	if err != nil {
		readError(w, err)
		return
	}
	writeJSON(w, 200, struct {
		monitor.GrantDetail
		Summary grantItem `json:"summary"`
	}{detail, grantItem{GrantSummary: detail.Summary, Handle: handle, Revision: revision}})
}

func (a *authStore) withGrantRevision(id sessionID, handle, revision string, revoke func(handleEntry) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.prune(now)
	s := a.sessions[id]
	if s == nil {
		return errUnauthorized
	}
	entry, ok := s.grantHandles[handle]
	if !ok {
		return errHandle
	}
	if !now.Before(entry.expires) || entry.revision == "" || entry.revision != revision {
		return errStaleRevision
	}
	entry.revision = ""
	s.grantHandles[handle] = entry
	return revoke(entry)
}

func (h *Handler) grantsRoute(w http.ResponseWriter, r *http.Request, id sessionID) {
	if !requireMethod(w, r, http.MethodGet) || !noBody(w, r) {
		return
	}
	values, err := parseQuery(r.URL.RawQuery, "limit")
	if err != nil {
		invalidQuery(w)
		return
	}
	limit, err := parseLimit(values)
	if err != nil {
		invalidQuery(w)
		return
	}
	page, err := h.reader.Grants(r.Context(), limit)
	if err != nil {
		readError(w, err)
		return
	}
	items := make([]grantItem, 0, len(page.Items))
	for i := range page.Items {
		wire, err := h.auth.grantHandle(id, page.Items[i], !h.readOnly)
		if err != nil {
			readError(w, err)
			return
		}
		items = append(items, wire)
	}
	writeJSON(w, 200, struct {
		monitor.GrantPage
		Items []grantItem `json:"items"`
	}{page, items})
}

func (h *Handler) grantRevoke(w http.ResponseWriter, r *http.Request, id sessionID, handle string) {
	if h.readOnly {
		webError(w, 403, "read_only", "Console is read-only")
		return
	}
	if !boundedJSONBody(w, r) {
		return
	}
	fields, err := decodeStringFields(r.Body, "revision", "confirm")
	if err != nil {
		invalidJSONBody(w, err)
		return
	}
	_, valid := tokenID(fields["revision"])
	if !valid || fields["confirm"] != "revoke" {
		invalidJSONBody(w, db.ErrReadQuery)
		return
	}
	err = h.auth.withGrantRevision(id, handle, fields["revision"], func(entry handleEntry) error {
		return h.reader.RevokeGrant(r.Context(), entry.localID, entry.tag)
	})
	if err != nil {
		if errors.Is(err, db.ErrGrantNotCurrent) || errors.Is(err, errStaleRevision) {
			webError(w, 409, "stale", "Grant changed, expired, consumed or no longer present")
			return
		}
		readError(w, err)
		return
	}
	writeJSON(w, 200, struct {
		Revoked bool `json:"revoked"`
	}{true})
}
