package webui

import (
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/php-workx/fuse/internal/db"
)

func parseQuery(raw string, allowed ...string) (url.Values, error) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return nil, db.ErrReadQuery
	}
	for key, v := range values {
		if !slices.Contains(allowed, key) || len(v) != 1 || v[0] == "" {
			return nil, db.ErrReadQuery
		}
	}
	return values, nil
}

func parseWindow(v url.Values, now time.Time) (db.ReadWindow, error) {
	var w db.ReadWindow
	if v.Has("from") || v.Has("until") {
		if !v.Has("from") || !v.Has("until") || v.Has("range") {
			return w, db.ErrReadQuery
		}
		from, err := time.Parse(time.RFC3339Nano, v.Get("from"))
		if err != nil {
			return w, db.ErrReadQuery
		}
		until, err := time.Parse(time.RFC3339Nano, v.Get("until"))
		if err != nil {
			return w, db.ErrReadQuery
		}
		w = db.ReadWindow{From: from, Until: until}
	} else {
		duration := 24 * time.Hour
		switch v.Get("range") {
		case "", "24h":
		case "1h":
			duration = time.Hour
		case "7d":
			duration = 7 * 24 * time.Hour
		case "30d":
			duration = 30 * 24 * time.Hour
		case "90d":
			duration = 90 * 24 * time.Hour
		default:
			return w, db.ErrReadQuery
		}
		w = db.ReadWindow{From: now.Add(-duration), Until: now}
	}
	return w, w.Validate()
}

func parseLimit(v url.Values) (int, error) {
	if !v.Has("limit") {
		return 50, nil
	}
	n, err := strconv.Atoi(v.Get("limit"))
	if err != nil || n < 1 || n > 100 {
		return 0, db.ErrReadQuery
	}
	return n, nil
}

func parseEvents(raw string, now time.Time) (db.ReadEventQuery, error) {
	var q db.ReadEventQuery
	values, err := parseQuery(raw, "from", "until", "range", "limit", "before", "source", "agent", "decision", "analysis_status")
	if err != nil {
		return q, err
	}
	q.Window, err = parseWindow(values, now)
	if err != nil {
		return q, err
	}
	q.Limit, err = parseLimit(values)
	if err != nil {
		return q, err
	}
	if values.Has("before") {
		q.Before, err = strconv.ParseInt(values.Get("before"), 10, 64)
		if err != nil || q.Before < 1 {
			return q, db.ErrReadQuery
		}
	}
	q.Source, q.Agent, q.Decision, q.AnalysisStatus = values.Get("source"), values.Get("agent"), values.Get("decision"), values.Get("analysis_status")
	return q, q.Validate()
}

func parseRange(raw string, now time.Time) (db.ReadWindow, error) {
	values, err := parseQuery(raw, "range", "from", "until")
	if err != nil {
		return db.ReadWindow{}, err
	}
	return parseWindow(values, now)
}
