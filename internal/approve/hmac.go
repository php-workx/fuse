// Package approve implements the approval manager and TUI prompt for fuse.
package approve

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strconv"

	"github.com/php-workx/fuse/internal/db"
)

const approvalSignatureVersion = 2

// signRecord authenticates the complete immutable grant, including the version
// and context-bound authorization key. Expiry absence is explicit.
func signRecord(secret []byte, a db.Approval) string {
	fields := []string{
		"fuse:approval-envelope:v2", strconv.Itoa(a.SignatureVersion), a.ID, a.DecisionKey,
		a.Decision, a.Scope, a.SessionID, a.PendingID, a.CreatedAt,
	}
	if a.ExpiresAt == nil {
		fields = append(fields, "none")
	} else {
		fields = append(fields, "expiry", *a.ExpiresAt)
	}
	return signFields(secret, fields)
}

func signFields(secret []byte, fields []string) string {
	mac := hmac.New(sha256.New, secret)
	for _, field := range fields {
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(field)))
		mac.Write(length[:])
		mac.Write([]byte(field))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyRecord(secret []byte, a db.Approval) bool {
	return a.SignatureVersion == approvalSignatureVersion && hmac.Equal([]byte(signRecord(secret, a)), []byte(a.HMAC))
}

func signPending(secret []byte, p db.PendingRequest) string {
	return signFields(secret, []string{
		"fuse:pending-envelope:v2", strconv.Itoa(p.AuthorizationVersion), p.ID, p.DecisionKey,
		p.Command, p.Reason, p.Source, p.SessionID, p.Cwd, p.WorkspaceRoot, p.ActionKind, p.CreatedAt, p.ExpiresAt,
	})
}

func verifyPending(secret []byte, p db.PendingRequest) bool {
	return p.AuthorizationVersion == 2 && hmac.Equal([]byte(signPending(secret, p)), []byte(p.HMAC))
}
