package webui

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

var errStaleRevision = errors.New("display revision is no longer current")

// beginReveal reserves a generation before any database reads; a late response
// from an abandoned review cannot supersede a newer explicit reveal.
func (a *authStore) beginReveal(id sessionID, handle string) (handleEntry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.prune(now)
	s := a.sessions[id]
	if s == nil {
		return handleEntry{}, errUnauthorized
	}
	entry, ok := s.handles[handle]
	if !ok || !now.Before(entry.expires) {
		return handleEntry{}, errHandle
	}
	entry.revealGeneration++
	entry.revision = ""
	s.handles[handle] = entry
	return entry, nil
}

func (a *authStore) revealRevision(id sessionID, handle, tag string, generation uint64) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.prune(now)
	s := a.sessions[id]
	if s == nil {
		return "", errUnauthorized
	}
	entry, ok := s.handles[handle]
	if !ok || entry.tag != tag || !now.Before(entry.expires) {
		return "", errHandle
	}
	if generation == 0 || generation != entry.revealGeneration {
		return "", errStaleRevision
	}
	revision, err := randomToken()
	if err != nil {
		return "", err
	}
	entry.revision = revision
	s.handles[handle] = entry
	return revision, nil
}

// Serialize consumption and logout. The callback has bounded DB timeouts, and
// the revision is retired before an attempted write, including uncertain writes.
func (a *authStore) withResponseRevision(
	id sessionID, handle, revision string, respond func(handleEntry) (approve.ResponseReceipt, error),
) (approve.ResponseReceipt, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.prune(now)
	s := a.sessions[id]
	if s == nil {
		return approve.ResponseReceipt{}, errUnauthorized
	}
	entry, ok := s.handles[handle]
	if !ok {
		return approve.ResponseReceipt{}, errHandle
	}
	if !now.Before(entry.expires) {
		return approve.ResponseReceipt{}, approve.ErrPendingExpired
	}
	if entry.revision == "" || entry.revision != revision {
		return approve.ResponseReceipt{}, errStaleRevision
	}
	entry.revision = ""
	s.handles[handle] = entry
	return respond(entry)
}

type responseInput struct {
	revision string
	decision core.Decision
	scope    string
}

// decodeStringFields rejects duplicate, unknown, null and non-string JSON
// fields as well as trailing values.
func decodeStringFields(body io.Reader, names ...string) (map[string]string, error) {
	d := json.NewDecoder(body)
	first, err := d.Token()
	if err != nil {
		return nil, err
	}
	if first != json.Delim('{') {
		return nil, db.ErrReadQuery
	}
	fields := make(map[string]string, len(names))
	for d.More() {
		key, tokenErr := d.Token()
		if tokenErr != nil {
			return nil, tokenErr
		}
		name, ok := key.(string)
		if !ok {
			return nil, db.ErrReadQuery
		}
		if _, duplicate := fields[name]; duplicate {
			return nil, db.ErrReadQuery
		}
		known := false
		for _, allowed := range names {
			if name == allowed {
				known = true
				break
			}
		}
		if !known {
			return nil, db.ErrReadQuery
		}
		value, valueErr := d.Token()
		if valueErr != nil {
			return nil, valueErr
		}
		str, ok := value.(string)
		if !ok {
			return nil, db.ErrReadQuery
		}
		fields[name] = str
	}
	end, err := d.Token()
	if err != nil {
		return nil, err
	}
	if end != json.Delim('}') || len(fields) != len(names) {
		return nil, db.ErrReadQuery
	}
	if _, err = d.Token(); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, err
		}
		return nil, db.ErrReadQuery
	}
	return fields, nil
}

func decodeResponse(body io.Reader) (responseInput, error) {
	fields, err := decodeStringFields(body, "revision", "decision", "scope")
	if err != nil {
		return responseInput{}, err
	}
	if _, ok := tokenID(fields["revision"]); !ok {
		return responseInput{}, db.ErrReadQuery
	}
	input := responseInput{revision: fields["revision"], scope: fields["scope"]}
	switch fields["decision"] {
	case "approve":
		input.decision = core.DecisionApproval
	case "deny":
		input.decision = core.DecisionBlocked
	default:
		return responseInput{}, db.ErrReadQuery
	}
	switch input.scope {
	case "once", "command", "session", "forever":
	default:
		return responseInput{}, db.ErrReadQuery
	}
	if input.decision == core.DecisionBlocked && input.scope != "once" {
		return responseInput{}, db.ErrReadQuery
	}
	return input, nil
}

func boundedJSONBody(w http.ResponseWriter, r *http.Request) bool {
	if !requireMethod(w, r, http.MethodPost) {
		return false
	}
	if r.URL.RawQuery != "" {
		invalidQuery(w)
		return false
	}
	if r.ContentLength > maxRequestBody {
		webError(w, 413, "too_large", "Request too large")
		return false
	}
	media, params, err := mime.ParseMediaType(r.Header.Get(contentTypeHeader))
	if err != nil || media != "application/json" || (len(params) > 0 && (len(params) != 1 || !strings.EqualFold(params["charset"], "utf-8"))) {
		webError(w, 400, "invalid_body", "Expected JSON request")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	return true
}

func invalidJSONBody(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		webError(w, 413, "too_large", "Request too large")
		return
	}
	webError(w, 400, "invalid_body", "Invalid request")
}

func (h *Handler) pendingResponse(w http.ResponseWriter, r *http.Request, id sessionID, handle string) {
	if h.readOnly {
		webError(w, 403, "read_only", "Console is read-only")
		return
	}
	if !boundedJSONBody(w, r) {
		return
	}
	input, err := decodeResponse(r.Body)
	if err != nil {
		invalidJSONBody(w, err)
		return
	}
	receipt, err := h.auth.withResponseRevision(id, handle, input.revision, func(entry handleEntry) (approve.ResponseReceipt, error) {
		return h.reader.RespondPending(r.Context(), entry.localID, entry.tag, input.decision, input.scope)
	})
	if err != nil {
		switch {
		case errors.Is(err, errStaleRevision), errors.Is(err, db.ErrPendingNotCurrent), errors.Is(err, sql.ErrNoRows):
			webError(w, 409, "stale", "Request changed or resolved; refresh the pending queue")
		case errors.Is(err, approve.ErrResponseInvalid):
			webError(w, 403, "scope_refused", "Requested scope or display is not eligible")
		default:
			readError(w, err)
		}
		return
	}
	writeJSON(w, 200, receipt)
}
