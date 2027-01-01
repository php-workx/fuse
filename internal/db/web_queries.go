package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

var (
	ErrReadSchema = errors.New("incompatible monitor database schema")
	ErrReadQuery  = errors.New("invalid monitor query")
)

// ReadDB exposes bounded observation queries, not the writable state API.
type ReadDB struct{ db *sql.DB }

// OpenReadDB opens an existing database; it never creates or migrates state.
func OpenReadDB(ctx context.Context, path string) (*ReadDB, error) {
	database, err := openExistingSQLite(ctx, path, false)
	if err != nil {
		return nil, err
	}
	return &ReadDB{db: database}, nil
}

// OpenExistingWriter opens current private state for verified responses without initialization.
func OpenExistingWriter(ctx context.Context, path string) (*DB, error) {
	database, err := openExistingSQLite(ctx, path, true)
	if err != nil {
		return nil, err
	}
	return &DB{db: database}, nil
}

func openExistingSQLite(ctx context.Context, path string, writable bool) (*sql.DB, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return nil, errors.New("monitor database must be a private regular file")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	slash := filepath.ToSlash(absolute)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	uri := url.URL{Scheme: "file", Path: slash, RawQuery: "mode=ro&_pragma=busy_timeout(250)&_pragma=query_only(1)"}
	if writable {
		uri.RawQuery = "mode=rw&_pragma=busy_timeout(250)&_pragma=foreign_keys(1)&_txlock=immediate"
	}
	database, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	database.SetMaxOpenConns(2)
	database.SetMaxIdleConns(2)
	if writable {
		database.SetMaxOpenConns(1)
		database.SetMaxIdleConns(1)
	}
	var version string
	err = database.QueryRowContext(ctx, "SELECT value FROM schema_meta WHERE key='version'").Scan(&version)
	if err != nil || version != currentSchemaVersion() {
		_ = database.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) && !strings.Contains(err.Error(), "no such table: schema_meta") {
			return nil, err
		}
		return nil, ErrReadSchema
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) || !current.Mode().IsRegular() || (runtime.GOOS != "windows" && current.Mode().Perm()&0o077 != 0) {
		_ = database.Close()
		return nil, errors.New("monitor database changed during open")
	}
	return database, nil
}

func (d *ReadDB) Close() error { return d.db.Close() }

type ReadWindow struct{ From, Until time.Time }

func (w ReadWindow) bounds() (string, string, error) {
	if w.From.IsZero() || !w.Until.After(w.From) || w.Until.Sub(w.From) > 90*24*time.Hour {
		return "", "", ErrReadQuery
	}
	return ceilMillis(w.From), ceilMillis(w.Until), nil
}

func (w ReadWindow) Validate() error { _, _, err := w.bounds(); return err }

func ceilMillis(t time.Time) string {
	rounded := t.Truncate(time.Millisecond)
	if rounded.Before(t) {
		rounded = rounded.Add(time.Millisecond)
	}
	return rounded.UTC().Format(TimestampMillisFormat)
}

type ReadEventQuery struct {
	Window                                  ReadWindow
	Before                                  int64
	Limit                                   int
	Source, Agent, Decision, AnalysisStatus string
}

type ReadEvent struct {
	EventAnalysis
	ID                 int64  `json:"id"`
	Timestamp          string `json:"timestamp"`
	Decision           string `json:"decision"`
	StructuralDecision string `json:"structural_decision"`
	Source             string `json:"source"`
	Agent              string `json:"agent"`
	Profile            string `json:"profile"`
	Mode               string `json:"mode"`
	Response           string `json:"observed_response"`
	EffectiveDecision  string `json:"effective_decision"`
}

type ReadEventPage struct {
	Events     []ReadEvent `json:"events"`
	NextBefore int64       `json:"next_before,omitempty"`
}

const (
	readDecision  = `CASE WHEN decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED') THEN decision ELSE 'unknown' END`
	readEffective = `CASE WHEN effective_decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED') THEN effective_decision
 WHEN decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED') THEN decision ELSE 'unknown' END`
	readSource        = `CASE WHEN source IN ('hook','run','codex-shell','mcp-proxy','shell','tui','web') THEN source ELSE 'unknown' END`
	readAgent         = `CASE WHEN agent IN ('claude','codex','manual') THEN agent ELSE 'unknown' END`
	readProfile       = `CASE WHEN profile IN ('relaxed','balanced','strict','custom') THEN profile ELSE 'unknown' END`
	readStatus        = `CASE WHEN analysis_status IN ('complete','incomplete','unknown_simple') THEN analysis_status ELSE 'unknown' END`
	readPolicy        = `CASE WHEN policy_state IN ('primary','default','last_known_good','invalid') THEN policy_state ELSE 'unknown' END`
	readStructural    = `CASE WHEN structural_decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED') THEN structural_decision ELSE 'unknown' END`
	readMode          = `CASE WHEN metadata='dry-run' THEN 'dry_run' ELSE 'unknown' END`
	readHumanApproval = `((source='tui' AND user_response IN ('approved_via_tui (scope: once)',
 'approved_via_tui (scope: command)','approved_via_tui (scope: session)','approved_via_tui (scope: forever)'))
 OR (source='web' AND user_response IN ('approved_via_web (scope: once)',
 'approved_via_web (scope: command)','approved_via_web (scope: session)','approved_via_web (scope: forever)')))`
	readResponse = `CASE WHEN ` + readHumanApproval + ` THEN 'approved'
 WHEN (source='tui' AND user_response='denied_via_tui') OR (source='web' AND user_response='denied_via_web') THEN 'denied'
 ELSE 'unknown' END`
	readEventColumns = `id, substr(timestamp,1,32), ` + readDecision + `, ` + readStructural + `, ` + readSource + `, ` + readAgent + `, ` +
		readProfile + `, ` + readMode + `, ` + readResponse + `, ` + readEffective + `, COALESCE(substr(effective_decision,1,16),''), ` + readStatus +
		`, COALESCE(substr(minimum_decision,1,16),''), COALESCE(substr(analysis_reason_codes,1,4096),'[]'), ` + readPolicy + `, analysis_subcommands, analysis_inputs`
)

func (q ReadEventQuery) query() (string, []any, int, error) {
	from, until, err := q.Window.bounds()
	if err != nil || q.Before < 0 || q.Limit < 0 || q.Limit > 100 {
		return "", nil, 0, ErrReadQuery
	}
	limit := q.Limit
	if limit == 0 {
		limit = 50
	}
	args := []any{from, until}
	where := `timestamp>=? AND timestamp<?`
	if q.Before > 0 {
		where += ` AND id<?`
		args = append(args, q.Before)
	}
	filters := []struct {
		value, expression string
		allowed           []string
	}{
		{q.Source, readSource, []string{"hook", "run", "codex-shell", "mcp-proxy", "shell", "tui", "web", "unknown"}},
		{q.Agent, readAgent, []string{"claude", "codex", "manual", "unknown"}},
		{q.Decision, readEffective, []string{"SAFE", "CAUTION", "APPROVAL", "BLOCKED", "unknown"}},
		{q.AnalysisStatus, readStatus, []string{"complete", "incomplete", "unknown_simple", "unknown"}},
	}
	for _, f := range filters {
		if f.value == "" {
			continue
		}
		if !slices.Contains(f.allowed, f.value) {
			return "", nil, 0, ErrReadQuery
		}
		where += " AND (" + f.expression + ")=?"
		args = append(args, f.value)
	}
	return `SELECT ` + readEventColumns + ` FROM events WHERE ` + where + ` ORDER BY id DESC LIMIT ?`, append(args, limit+1), limit, nil
}

func (q ReadEventQuery) Validate() error { _, _, _, err := q.query(); return err }

func (d *ReadDB) Events(ctx context.Context, q ReadEventQuery) (ReadEventPage, error) {
	page := ReadEventPage{Events: []ReadEvent{}}
	query, args, limit, err := q.query()
	if err != nil {
		return page, err
	}
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		e, err := scanReadEvent(rows)
		if err != nil {
			return ReadEventPage{}, err
		}
		if len(page.Events) == limit {
			page.NextBefore = page.Events[limit-1].ID
			break
		}
		page.Events = append(page.Events, e)
	}
	return page, rows.Err()
}

func scanReadEvent(rows pendingScanner) (ReadEvent, error) {
	var e ReadEvent
	var reasons, effective string
	if err := rows.Scan(&e.ID, &e.Timestamp, &e.Decision, &e.StructuralDecision, &e.Source, &e.Agent, &e.Profile, &e.Mode, &e.Response,
		&effective, &e.EventAnalysis.EffectiveDecision, &e.AnalysisStatus, &e.MinimumDecision, &reasons, &e.PolicyState,
		&e.AnalysisSubcommands, &e.AnalysisInputs); err != nil {
		return e, err
	}
	if ts, err := time.Parse(time.RFC3339Nano, e.Timestamp); err != nil {
		e.Timestamp = ""
	} else {
		e.Timestamp = ts.UTC().Format(time.RFC3339Nano)
	}
	e.AnalysisReasonCodes = decodeAnalysisCodes(reasons)
	e.normalize()
	e.EffectiveDecision = effective
	return e, nil
}

type ReadSummary struct {
	legacyApprovalsBySourceAgent map[string]int64
	Judge                        ReadJudgeSummary `json:"judge"`
	Buckets                      []ReadBucket     `json:"buckets"`
	UnknownBucket                int64            `json:"unknown_bucket"`
	BySourceAgent                map[string]int64 `json:"by_source_agent"`
	ApprovalBySourceAgent        map[string]int64 `json:"approval_by_source_agent"`
	AnalysisBySourceAgent        map[string]int64 `json:"analysis_by_source_agent"`
	Total                        int64            `json:"total"`
	ApprovalRequired             int64            `json:"approval_required"`
	ObservedApprovals            int64            `json:"observed_approvals"`
	ObservedDenials              int64            `json:"observed_denials"`
	DryRun                       int64            `json:"dry_run"`
	ByDecision                   map[string]int64 `json:"by_decision"`
	ByEffectiveDecision          map[string]int64 `json:"by_effective_decision"`
	BySource                     map[string]int64 `json:"by_source"`
	ByAgent                      map[string]int64 `json:"by_agent"`
	ByAnalysisStatus             map[string]int64 `json:"by_analysis_status"`
	ByPolicyState                map[string]int64 `json:"by_policy_state"`
}

// Group by bounded numeric labels instead of retaining arbitrary text or sorting
// wide strings. A single query gives all dimensions the same read snapshot.
var summaryLabels = [][]string{
	{"unknown", "SAFE", "CAUTION", "APPROVAL", "BLOCKED"},
	{"unknown", "SAFE", "CAUTION", "APPROVAL", "BLOCKED"},
	{"unknown", "hook", "run", "codex-shell", "mcp-proxy", "shell", "tui", "web"},
	{"unknown", "claude", "codex", "manual"},
	{"unknown", "complete", "incomplete", "unknown_simple"},
	{"unknown", "primary", "default", "last_known_good", "invalid"},
}

func summaryCode(column string, labels []string) string {
	var b strings.Builder
	b.WriteString("CASE " + column)
	for i, label := range labels[1:] {
		fmt.Fprintf(&b, " WHEN '%s' THEN %d", label, i+1)
	}
	b.WriteString(" ELSE 0 END")
	return b.String()
}

var readSummaryQuery = func() string {
	decision := summaryCode("decision", summaryLabels[0])
	effective := summaryCode("effective_decision", summaryLabels[1])
	// The outcome is a fallback for legacy rows, not a second event.
	effective = `CASE WHEN effective_decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED') THEN ` + effective + ` ELSE ` + decision + ` END`
	groups := []string{
		decision, effective, summaryCode("source", summaryLabels[2]), summaryCode("agent", summaryLabels[3]),
		summaryCode("analysis_status", summaryLabels[4]), summaryCode("policy_state", summaryLabels[5]),
	}
	return `SELECT ` + strings.Join(groups, ", ") + `, COUNT(*), SUM(CASE WHEN metadata='dry-run' THEN 1 ELSE 0 END),
 SUM(CASE WHEN (` + readResponse + `)='approved' THEN 1 ELSE 0 END), SUM(CASE WHEN (` + readResponse + `)='denied' THEN 1 ELSE 0 END)
 FROM events WHERE timestamp>=? AND timestamp<? GROUP BY 1,2,3,4,5,6`
}()

func readSummaryCore(ctx context.Context, tx *sql.Tx, from, until string) (ReadSummary, error) {
	s := EmptyReadSummary()
	rows, err := tx.QueryContext(ctx, readSummaryQuery, from, until)
	if err != nil {
		return s, fmt.Errorf("monitor summary: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var codes [6]int
		var count, dry, approved, denied int64
		if err := rows.Scan(&codes[0], &codes[1], &codes[2], &codes[3], &codes[4], &codes[5], &count, &dry, &approved, &denied); err != nil {
			return ReadSummary{}, err
		}
		var labels [6]string
		for i, code := range codes {
			if code < 0 || code >= len(summaryLabels[i]) {
				return ReadSummary{}, errors.New("invalid summary dimension")
			}
			labels[i] = summaryLabels[i][code]
		}
		s.Total += count
		s.DryRun += dry
		s.ObservedApprovals += approved
		s.ObservedDenials += denied
		s.ByDecision[labels[0]] += count
		s.ByEffectiveDecision[labels[1]] += count
		s.BySource[labels[2]] += count
		s.ByAgent[labels[3]] += count
		s.ByAnalysisStatus[labels[4]] += count
		s.ByPolicyState[labels[5]] += count
		pair := labels[2] + "/" + labels[3]
		s.BySourceAgent[pair] += count
		s.AnalysisBySourceAgent[pair+" / "+labels[4]] += count
		if labels[1] == "APPROVAL" {
			s.legacyApprovalsBySourceAgent[pair] += count
			if labels[2] != "tui" && labels[2] != "web" {
				s.ApprovalRequired += count
				s.ApprovalBySourceAgent[pair] += count
			}
		}
	}
	return s, rows.Err()
}

func EmptyReadSummary() ReadSummary {
	return ReadSummary{
		legacyApprovalsBySourceAgent: map[string]int64{},
		Buckets:                      []ReadBucket{}, BySourceAgent: map[string]int64{}, ApprovalBySourceAgent: map[string]int64{},
		AnalysisBySourceAgent: map[string]int64{}, ByDecision: map[string]int64{}, ByEffectiveDecision: map[string]int64{},
		BySource: map[string]int64{}, ByAgent: map[string]int64{}, ByAnalysisStatus: map[string]int64{}, ByPolicyState: map[string]int64{},
	}
}
