package monitor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/db"
)

// RevisionSnapshot is internal to the coalescing worker, never a browser DTO.
// A pending fingerprint binds only verified signed-row identities and counts.
type RevisionSnapshot struct {
	Database        string         `json:"-"`
	Events          db.EventBounds `json:"-"`
	Pending         [32]byte       `json:"-"`
	VerifiedPending int            `json:"-"`
	PendingOverflow bool           `json:"-"`
	file            os.FileInfo
}

func (r RevisionSnapshot) SameDatabase(other RevisionSnapshot) bool {
	if r.Database != other.Database {
		return false
	}
	if r.file == nil || other.file == nil {
		return r.file == nil && other.file == nil
	}
	return os.SameFile(r.file, other.file)
}

func (r *Reader) Revision(ctx context.Context) (RevisionSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	info, err := os.Lstat(r.databasePath)
	if errors.Is(err, os.ErrNotExist) {
		return RevisionSnapshot{Database: "missing"}, nil
	}
	if err != nil {
		return RevisionSnapshot{}, err
	}
	database, err := db.OpenReadDB(ctx, r.databasePath)
	if err != nil {
		return RevisionSnapshot{}, err
	}
	defer database.Close()
	bounds, err := database.Revision(ctx)
	if err != nil {
		return RevisionSnapshot{}, err
	}
	current, err := os.Lstat(r.databasePath)
	if err != nil || !os.SameFile(current, info) {
		return RevisionSnapshot{}, errors.New("monitor database replaced during revision")
	}
	result := RevisionSnapshot{Database: "ready", Events: bounds.Events, file: info, PendingOverflow: bounds.PendingTotal > 100}
	result.Pending, result.VerifiedPending = r.pendingRevision(bounds)
	return result, nil
}

type pendingRevision struct {
	Total, First, Last int64
	Verified           []string
	Rejected           int
	Expired            int
	Verification       string
}

func (r *Reader) pendingRevision(bounds db.RevisionBounds) ([32]byte, int) {
	revision := pendingRevision{Total: bounds.PendingTotal, First: bounds.PendingFirst, Last: bounds.PendingLast, Verification: "unknown"}
	if bounds.PendingTotal > 0 {
		key, err := db.ReadExistingApprovalSecret(r.secretPath)
		if err != nil {
			revision.Verification = "unavailable"
		} else {
			revision.Verification = "available"
			defer clear(key)
			for i := range bounds.PendingRows {
				row := &bounds.PendingRows[i]
				if _, err := reviewScopes(key, row); err != nil {
					if errors.Is(err, approve.ErrPendingExpired) {
						revision.Expired++
					} else {
						revision.Rejected++
					}
					continue
				}
				revision.Verified = append(revision.Verified, row.Request.HMAC)
			}
		}
	}
	// No raw prompt content enters the fingerprint, even for an invalid row.
	encoded, _ := json.Marshal(revision)
	return sha256.Sum256(encoded), len(revision.Verified)
}
