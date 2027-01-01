// Package monitor provides typed, privacy-bounded local observation use cases.
package monitor

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/php-workx/fuse/internal/db"
)

type Reader struct {
	databasePath, secretPath string
	inventory                InventoryProvider
}

func NewReader(databasePath, secretPath string) *Reader {
	return &Reader{databasePath: databasePath, secretPath: secretPath}
}

func (r *Reader) Events(ctx context.Context, q db.ReadEventQuery) (db.ReadEventPage, error) {
	if err := q.Validate(); err != nil {
		return db.ReadEventPage{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	database, err := db.OpenReadDB(ctx, r.databasePath)
	if errors.Is(err, os.ErrNotExist) {
		return db.ReadEventPage{Events: []db.ReadEvent{}}, nil
	}
	if err != nil {
		return db.ReadEventPage{}, err
	}
	defer database.Close()
	return database.Events(ctx, q)
}

func (r *Reader) Summary(ctx context.Context, w db.ReadWindow) (db.ReadSummary, error) {
	if err := w.Validate(); err != nil {
		return db.ReadSummary{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	database, err := db.OpenReadDB(ctx, r.databasePath)
	if errors.Is(err, os.ErrNotExist) {
		return db.EmptyReadSummary(), nil
	}
	if err != nil {
		return db.ReadSummary{}, err
	}
	defer database.Close()
	return database.Summary(ctx, w)
}

func (r *Reader) Event(ctx context.Context, id int64) (db.ReadEvent, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	database, err := db.OpenReadDB(ctx, r.databasePath)
	if err != nil {
		return db.ReadEvent{}, err
	}
	defer database.Close()
	return database.Event(ctx, id)
}

type EventDetail struct {
	Command   string `json:"command"`
	Reason    string `json:"reason"`
	Cwd       string `json:"cwd"`
	Workspace string `json:"workspace"`
	Complete  bool   `json:"complete"`
}

func (r *Reader) RevealEvent(ctx context.Context, id int64) (EventDetail, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	database, err := db.OpenReadDB(ctx, r.databasePath)
	if err != nil {
		return EventDetail{}, err
	}
	defer database.Close()
	text, err := database.EventText(ctx, id)
	if err != nil {
		return EventDetail{}, err
	}
	detail := EventDetail{Complete: !text.Truncated}
	if text.Truncated {
		return detail, nil
	}
	for _, field := range []struct {
		value string
		dest  *string
	}{{text.Command, &detail.Command}, {text.Reason, &detail.Reason}, {text.Cwd, &detail.Cwd}, {text.Workspace, &detail.Workspace}} {
		value, complete := reviewText(field.value)
		*field.dest = value
		detail.Complete = detail.Complete && complete
	}
	return detail, nil
}

func (r *Reader) StatsV2(ctx context.Context, w db.ReadWindow) (db.EventSummary, error) {
	if err := w.Validate(); err != nil {
		return db.EventSummary{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	database, err := db.OpenReadDB(ctx, r.databasePath)
	if errors.Is(err, os.ErrNotExist) {
		empty := db.EmptyReadSummary().StatsSource()
		empty.ByAnalysisReason = map[string]int{}
		return SafeStatsV2(empty), nil
	}
	if err != nil {
		return db.EventSummary{}, err
	}
	defer database.Close()
	summary, err := database.StatsV2Source(ctx, w)
	if err != nil {
		return db.EventSummary{}, err
	}
	return SafeStatsV2(summary), nil
}
