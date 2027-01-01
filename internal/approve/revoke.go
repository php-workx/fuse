package approve

import (
	"context"
	"time"

	"github.com/php-workx/fuse/internal/db"
)

// VerifiedGrantStatus verifies the immutable envelope. ConsumedAt is an
// observed local database state (not part of the immutable signature).
func VerifiedGrantStatus(secret []byte, a db.Approval, now time.Time) (string, error) {
	if len(secret) != 32 || !verifyRecord(secret, a) {
		return "", ErrPendingIntegrity
	}
	if err := validateRecord(a); err != nil {
		return "", err
	}
	created, _ := time.Parse(db.TimestampMillisFormat, a.CreatedAt)
	if now.Before(created) {
		return "", ErrPendingIntegrity
	}
	if a.ConsumedAt != nil {
		consumed, err := time.Parse(db.TimestampMillisFormat, *a.ConsumedAt)
		if err != nil || consumed.Before(created) || now.Before(consumed) {
			return "", ErrPendingIntegrity
		}
		return "consumed", nil
	}
	if a.ExpiresAt != nil {
		expiry, _ := time.Parse(db.TimestampMillisFormat, *a.ExpiresAt)
		if !expiry.After(created) {
			return "", ErrPendingIntegrity
		}
		if !now.Before(expiry) {
			return "expired", nil
		}
	}
	if a.PendingID != "" {
		return "recorded", nil
	}
	return "active", nil
}

func (m *Manager) RevokeGrant(ctx context.Context, expected db.Approval) error {
	return m.db.RevokeVerifiedGrant(ctx, expected, m.verifyApproval)
}

// RepairInvalidGrant is exposed only through explicitly confirmed local repair.
// It never removes a valid envelope or creates a replacement authorization.
func (m *Manager) RepairInvalidGrant(ctx context.Context, expected db.Approval) error {
	return m.db.RepairInvalidGrant(ctx, expected, m.verifyApproval)
}
