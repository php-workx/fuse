package monitor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

type PendingQuery struct {
	After int64
	Limit int
}

// PendingSummary exposes metadata only; LocalID belongs to a server-side handle map.
type PendingSummary struct {
	localID    string
	localTag   string
	CreatedAt  string `json:"created_at"`
	ExpiresAt  string `json:"expires_at"`
	Source     string `json:"source"`
	ActionKind string `json:"action_kind"`
}

func (p PendingSummary) LocalID() string { return p.localID }

// LocalTag binds an opaque server-side handle to the exact verified signed row.
func (p PendingSummary) LocalTag() string { return p.localTag }

type PendingPage struct {
	Items     []PendingSummary `json:"items"`
	Database  string           `json:"database"`
	Secret    string           `json:"secret"`
	Rejected  int              `json:"rejected_in_page"`
	NextAfter int64            `json:"-"`
}

func (r *Reader) Pending(ctx context.Context, q PendingQuery) (PendingPage, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	page := PendingPage{Items: []PendingSummary{}, Database: "missing", Secret: "unknown"}
	if q.After < 0 || q.Limit < 0 || q.Limit > 100 {
		return page, db.ErrReadQuery
	}
	database, err := db.OpenReadDB(ctx, r.databasePath)
	if errors.Is(err, os.ErrNotExist) {
		return page, nil
	}
	if err != nil {
		return page, err
	}
	defer database.Close()
	page.Database = "ready"
	key, err := db.ReadExistingApprovalSecret(r.secretPath)
	if err != nil {
		page.Secret = "unavailable"
		return page, nil
	}
	defer clear(key)
	page.Secret = "available"
	records, err := database.PendingRows(ctx, q.After, q.Limit)
	if err != nil {
		return page, err
	}
	page.NextAfter = records.NextAfter
	for i := range records.Rows {
		row := &records.Rows[i]
		if _, err := reviewScopes(key, row); err != nil {
			if !errors.Is(err, approve.ErrPendingExpired) {
				page.Rejected++
			}
			continue
		}
		p := row.Request
		page.Items = append(page.Items, pendingSummary(p))
	}
	return page, nil
}

func reviewScopes(key []byte, row *db.ReadPendingRow) ([]string, error) {
	if row.Oversized {
		return nil, approve.ErrPendingIntegrity
	}
	return approve.VerifiedReviewScopes(key, row.Request, time.Now())
}

type PendingDetail struct {
	Summary   PendingSummary `json:"summary"`
	Command   string         `json:"command"`
	Reason    string         `json:"reason"`
	Cwd       string         `json:"cwd"`
	Workspace string         `json:"workspace"`
	Complete  bool           `json:"complete"`
	Scopes    []string       `json:"scopes"`
}

// RevealPending is a local explicit-reveal use case, never a list/export result.
// A later response must independently re-read and compare the signed snapshot.
func (r *Reader) RevealPending(ctx context.Context, id string) (PendingDetail, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	database, err := db.OpenReadDB(ctx, r.databasePath)
	if err != nil {
		return PendingDetail{}, err
	}
	defer database.Close()
	key, err := db.ReadExistingApprovalSecret(r.secretPath)
	if err != nil {
		return PendingDetail{}, approve.ErrPendingIntegrity
	}
	defer clear(key)
	row, err := database.PendingRow(ctx, id)
	if err != nil {
		return PendingDetail{}, err
	}
	scopes, err := reviewScopes(key, &row)
	if err != nil {
		return PendingDetail{}, err
	}
	return pendingDetail(row.Request, scopes), nil
}

func pendingDetail(p db.PendingRequest, scopes []string) PendingDetail {
	result := PendingDetail{Summary: pendingSummary(p), Complete: true, Scopes: scopes}
	for _, field := range []struct {
		value string
		dest  *string
	}{{p.Command, &result.Command}, {p.Reason, &result.Reason}, {p.Cwd, &result.Cwd}, {p.WorkspaceRoot, &result.Workspace}} {
		text, complete := reviewText(field.value)
		*field.dest = text
		result.Complete = result.Complete && complete
	}
	if !result.Complete {
		result.Scopes = []string{}
	}
	return result
}

// Escape control/format characters visibly instead of silently removing them.
// Existing pending storage already scrubs known credentials: never approve an
// incomplete redacted display as if it represented the full signed operation.
func reviewText(raw string) (string, bool) {
	clean := db.ScrubCredentials(raw)
	complete := utf8.ValidString(raw) && clean == raw && !strings.Contains(clean, "[REDACTED")
	if len(clean) > 16384 {
		return "[display too large; use local review]", false
	}
	var out strings.Builder
	for _, r := range clean {
		switch {
		case r == '\\':
			out.WriteString(`\\`)
		case r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'):
			if r <= 0xffff {
				fmt.Fprintf(&out, `\u%04x`, r)
			} else {
				fmt.Fprintf(&out, `\U%08x`, r)
			}
		default:
			out.WriteRune(r)
		}
	}
	return out.String(), complete
}

func pendingSummary(p db.PendingRequest) PendingSummary {
	return PendingSummary{localID: p.ID, localTag: p.HMAC, CreatedAt: p.CreatedAt, ExpiresAt: p.ExpiresAt, Source: p.Source, ActionKind: p.ActionKind}
}

// RespondPending re-reads the exact signed request before opening existing state
// for the shared response authority. A redacted display can only be denied.
func (r *Reader) RespondPending(ctx context.Context, id, tag string, decision core.Decision, scope string) (approve.ResponseReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	database, err := db.OpenReadDB(ctx, r.databasePath)
	if err != nil {
		return approve.ResponseReceipt{}, err
	}
	defer database.Close()
	key, err := db.ReadExistingApprovalSecret(r.secretPath)
	if err != nil {
		return approve.ResponseReceipt{}, approve.ErrPendingIntegrity
	}
	defer clear(key)
	row, err := database.PendingRow(ctx, id)
	if err != nil {
		return approve.ResponseReceipt{}, err
	}
	scopes, err := reviewScopes(key, &row)
	if err != nil {
		return approve.ResponseReceipt{}, err
	}
	if row.Request.HMAC != tag {
		return approve.ResponseReceipt{}, db.ErrPendingNotCurrent
	}
	detail := pendingDetail(row.Request, scopes)
	if decision == core.DecisionApproval && (!detail.Complete || !slices.Contains(detail.Scopes, scope)) {
		return approve.ResponseReceipt{}, approve.ErrResponseInvalid
	}
	writer, err := db.OpenExistingWriter(ctx, r.databasePath)
	if err != nil {
		return approve.ResponseReceipt{}, err
	}
	defer writer.Close()
	manager, err := approve.NewManager(writer, key)
	if err != nil {
		return approve.ResponseReceipt{}, err
	}
	return manager.RespondPending(ctx, row.Request, decision, scope, approve.ResponseWeb, "")
}
