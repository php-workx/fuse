package approve

import (
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

var (
	ErrPendingIntegrity = errors.New("pending request failed review integrity verification")
	ErrPendingExpired   = errors.New("pending request expired")
)

// VerifiedReviewScopes verifies a stored request without signing or writing.
// A reviewer still needs the complete current display and exact-row transaction.
func VerifiedReviewScopes(secret []byte, p db.PendingRequest, now time.Time) ([]string, error) {
	if len(secret) != 32 || !verifyPending(secret, p) {
		return nil, ErrPendingIntegrity
	}
	if !validReviewIdentity(p) {
		return nil, ErrPendingIntegrity
	}
	created, err := time.Parse(db.TimestampMillisFormat, p.CreatedAt)
	if err != nil {
		return nil, ErrPendingIntegrity
	}
	expiry, err := time.Parse(db.TimestampMillisFormat, p.ExpiresAt)
	if err != nil || !expiry.After(created) || now.Before(created) {
		return nil, ErrPendingIntegrity
	}
	if !now.Before(expiry) {
		return nil, ErrPendingExpired
	}
	scopes := []string{"once"}
	if !core.IsScopedApprovalKey(p.DecisionKey) {
		scopes = append(scopes, "command")
		if strings.TrimSpace(p.SessionID) != "" {
			scopes = append(scopes, "session")
		}
		scopes = append(scopes, "forever")
	}
	return scopes, nil
}

func validReviewIdentity(p db.PendingRequest) bool {
	id, err := uuid.Parse(p.ID)
	if err != nil || id.String() != p.ID {
		return false
	}
	digest, ok := strings.CutPrefix(p.DecisionKey, "auth:v2:")
	if !ok {
		digest, ok = strings.CutPrefix(p.DecisionKey, "unverified:v2:")
	}
	if !ok || len(digest) != 64 {
		return false
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return false
	}
	switch p.ActionKind {
	case "shell", "native_file", "mcp_tool":
	default:
		return false
	}
	switch p.Source {
	case "hook", "run", "codex-shell", "mcp-proxy":
	default:
		return false
	}
	return strings.TrimSpace(p.Command) != ""
}
