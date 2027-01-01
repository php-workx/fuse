package approve

import (
	"crypto/hmac"
	"strconv"

	"github.com/php-workx/fuse/internal/db"
)

// The context uses a separate domain and includes stable grant fields. PendingID
// changes at activation; ConsumedAt is a mutable observation, neither changes
// this display signature. The current grant envelope must verify independently.
func signGrantDisplay(secret []byte, a db.Approval, d db.GrantDisplay) string {
	fields := []string{"fuse:grant-display:v1", strconv.Itoa(a.SignatureVersion), a.ID, a.DecisionKey, a.Decision, a.Scope, a.SessionID, a.CreatedAt}
	if a.ExpiresAt == nil {
		fields = append(fields, "none")
	} else {
		fields = append(fields, "expiry", *a.ExpiresAt)
	}
	fields = append(fields, d.GrantID, d.Command, d.Reason, d.Cwd, d.WorkspaceRoot, d.ActionKind)
	return signFields(secret, fields)
}

func grantDisplay(secret []byte, a db.Approval, p *db.PendingRequest) *db.GrantDisplay {
	if p == nil || p.Command == "" {
		return nil
	}
	switch p.ActionKind {
	case "shell", "native_file", "mcp_tool":
	default:
		return nil
	}
	for _, value := range []string{p.Command, p.Reason, p.Cwd, p.WorkspaceRoot} {
		if len(value) > db.MaxGrantDisplayField {
			return nil
		}
	}
	d := db.GrantDisplay{GrantID: a.ID, Command: p.Command, Reason: p.Reason, Cwd: p.Cwd, WorkspaceRoot: p.WorkspaceRoot, ActionKind: p.ActionKind}
	d.HMAC = signGrantDisplay(secret, a, d)
	return &d
}

func VerifiedGrantDisplay(secret []byte, a db.Approval, d db.GrantDisplay) error {
	if len(secret) != 32 || !verifyRecord(secret, a) || d.GrantID != a.ID || !hmac.Equal([]byte(signGrantDisplay(secret, a, d)), []byte(d.HMAC)) {
		return ErrPendingIntegrity
	}
	return validateRecord(a)
}
