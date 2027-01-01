package monitor

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"time"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/db"
)

type GrantSummary struct {
	localID, localTag string
	Decision          string  `json:"decision"`
	Scope             string  `json:"scope"`
	Status            string  `json:"status"`
	CreatedAt         string  `json:"created_at"`
	ExpiresAt         *string `json:"expires_at"`
	Revocable         bool    `json:"revocable"`
}

func (g GrantSummary) LocalID() string  { return g.localID }
func (g GrantSummary) LocalTag() string { return g.localTag }

type GrantPage struct {
	Items    []GrantSummary `json:"items"`
	Database string         `json:"database"`
	Secret   string         `json:"secret"`
	Rejected int            `json:"rejected_in_page"`
}

func grantSummary(key []byte, row *db.ReadGrantRow) (GrantSummary, error) {
	if row.Oversized {
		return GrantSummary{}, approve.ErrPendingIntegrity
	}
	a := row.Grant
	status, err := approve.VerifiedGrantStatus(key, a, time.Now())
	if err != nil {
		return GrantSummary{}, err
	}
	return GrantSummary{
		localID: a.ID, localTag: a.HMAC, Decision: a.Decision, Scope: a.Scope, Status: status,
		CreatedAt: a.CreatedAt, ExpiresAt: a.ExpiresAt, Revocable: status == "active" || status == "recorded",
	}, nil
}

func (r *Reader) Grants(ctx context.Context, limit int) (GrantPage, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	page := GrantPage{Items: []GrantSummary{}, Database: "missing", Secret: "unknown"}
	if limit < 1 || limit > 100 {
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
	rows, err := database.GrantRows(ctx, limit)
	if err != nil {
		return page, err
	}
	for i := range rows {
		summary, err := grantSummary(key, &rows[i])
		if err != nil {
			page.Rejected++
			continue
		}
		page.Items = append(page.Items, summary)
	}
	return page, nil
}

func (r *Reader) RevokeGrant(ctx context.Context, id, tag string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	database, err := db.OpenReadDB(ctx, r.databasePath)
	if err != nil {
		return err
	}
	defer database.Close()
	key, err := db.ReadExistingApprovalSecret(r.secretPath)
	if err != nil {
		return approve.ErrPendingIntegrity
	}
	defer clear(key)
	row, err := database.GrantRow(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return db.ErrGrantNotCurrent
	}
	if err != nil {
		return err
	}
	summary, err := grantSummary(key, &row)
	if err != nil {
		return err
	}
	if !summary.Revocable || tag != summary.LocalTag() {
		return db.ErrGrantNotCurrent
	}
	writer, err := db.OpenExistingWriter(ctx, r.databasePath)
	if err != nil {
		return err
	}
	defer writer.Close()
	manager, err := approve.NewManager(writer, key)
	if err != nil {
		return err
	}
	return manager.RevokeGrant(ctx, row.Grant)
}
