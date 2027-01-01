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
	if allowRevoke && item.Revocable {
		if entry.revision == "" {
			revision, err := randomToken()
			if err != nil {
				return grantItem{}, err
			}
			entry.revision = revision
		}
	} else {
		entry.revision = ""
	}
	s.grantHandles[handle] = entry
	s.grantByLocal[local] = handle
	return grantItem{GrantSummary: item, Handle: handle, Revision: entry.revision}, nil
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
	for _, item := range page.Items {
		wire, err := h.auth.grantHandle(id, item, !h.readOnly)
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
	if !mutationBody(w, r) {
		return
	}
	fields, err := decodeStringFields(r.Body, "revision", "confirm")
	if err != nil {
		invalidMutation(w, err)
		return
	}
	_, valid := tokenID(fields["revision"])
	if !valid || fields["confirm"] != "revoke" {
		invalidMutation(w, db.ErrReadQuery)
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
