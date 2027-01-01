package db

import (
	"context"
	"database/sql"
	"time"
)

type ReadBucket struct {
	Start string `json:"start"`
	Count int64  `json:"count"`
}

type ReadJudgeSummary struct {
	Evaluated        int64   `json:"evaluated"`
	Comparable       int64   `json:"comparable"`
	Agreed           int64   `json:"agreed"`
	Errors           int64   `json:"errors"`
	Applied          int64   `json:"applied"`
	LatencySamples   int64   `json:"latency_samples"`
	AverageLatencyMs float64 `json:"average_latency_ms"`
}

// Summary returns aggregates, time buckets and judge denominators from one read snapshot.
func (d *ReadDB) Summary(ctx context.Context, w ReadWindow) (ReadSummary, error) {
	from, until, err := w.bounds()
	if err != nil {
		return ReadSummary{}, err
	}
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ReadSummary{}, err
	}
	defer tx.Rollback()
	summary, err := readSummaryCore(ctx, tx, from, until)
	if err != nil {
		return ReadSummary{}, err
	}
	if err := readTimeBuckets(ctx, tx, from, until, w.Until.Sub(w.From), &summary); err != nil {
		return ReadSummary{}, err
	}
	if err := readJudgeSummary(ctx, tx, from, until, &summary.Judge); err != nil {
		return ReadSummary{}, err
	}
	return summary, tx.Commit()
}

func readTimeBuckets(ctx context.Context, tx *sql.Tx, from, until string, span time.Duration, s *ReadSummary) error {
	format := "%Y-%m-%dT%H:00:00Z"
	if span > 48*time.Hour {
		format = "%Y-%m-%dT00:00:00Z"
	}
	rows, err := tx.QueryContext(ctx, `SELECT strftime(?,timestamp),COUNT(*) FROM events WHERE timestamp>=? AND timestamp<? GROUP BY 1 ORDER BY 1`,
		format, from, until)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var start sql.NullString
		var count int64
		if err := rows.Scan(&start, &count); err != nil {
			return err
		}
		if !start.Valid {
			s.UnknownBucket += count
			continue
		}
		s.Buckets = append(s.Buckets, ReadBucket{Start: start.String, Count: count})
	}
	return rows.Err()
}

func readJudgeSummary(ctx context.Context, tx *sql.Tx, from, until string, j *ReadJudgeSummary) error {
	// Compare against the structural decision, not a possibly judge-adjusted or human response outcome.
	const query = `SELECT COUNT(*),
 COALESCE(SUM(CASE WHEN judge_decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED') AND COALESCE(judge_error,'')=''
 AND structural_decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED') THEN 1 ELSE 0 END),0),
 COALESCE(SUM(CASE WHEN judge_decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED') AND COALESCE(judge_error,'')=''
 AND structural_decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED')
 AND judge_decision=structural_decision THEN 1 ELSE 0 END),0),
 COALESCE(SUM(CASE WHEN COALESCE(judge_error,'')!='' THEN 1 ELSE 0 END),0),
 COALESCE(SUM(CASE WHEN judge_decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED') AND COALESCE(judge_error,'')='' AND judge_applied=1 THEN 1 ELSE 0 END),0),
 COUNT(CASE WHEN judge_latency_ms>0 THEN 1 END),COALESCE(AVG(CASE WHEN judge_latency_ms>0 THEN judge_latency_ms END),0)
 FROM events WHERE timestamp>=? AND timestamp<? AND (COALESCE(judge_decision,'')!='' OR COALESCE(judge_error,'')!='')`
	row := tx.QueryRowContext(ctx, query, from, until)
	return row.Scan(&j.Evaluated, &j.Comparable, &j.Agreed, &j.Errors, &j.Applied, &j.LatencySamples, &j.AverageLatencyMs)
}

// StatsV2Source provides the existing aggregate schema over a bounded range.
// This separate, on-demand query is not part of the dashboard polling path.
func (d *ReadDB) StatsV2Source(ctx context.Context, w ReadWindow) (EventSummary, error) {
	from, until, err := w.bounds()
	if err != nil {
		return EventSummary{}, err
	}
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return EventSummary{}, err
	}
	defer tx.Rollback()
	counts, err := readSummaryCore(ctx, tx, from, until)
	if err != nil {
		return EventSummary{}, err
	}
	result := counts.StatsSource()
	result.ByAnalysisReason, err = readReasonCounts(ctx, tx, from, until)
	if err != nil {
		return EventSummary{}, err
	}
	return result, tx.Commit()
}

func (s ReadSummary) StatsSource() EventSummary {
	return EventSummary{
		Total: int(s.Total), ByDecision: readCounts(s.ByDecision), ByAgent: readCounts(s.ByAgent), BySource: readCounts(s.BySource),
		BySourceAgent: readCounts(s.BySourceAgent), ByAnalysisStatus: readCounts(s.ByAnalysisStatus), ByPolicyState: readCounts(s.ByPolicyState),
		ApprovalBySourceAgent: readCounts(s.legacyApprovalsBySourceAgent), AnalysisBySourceAgent: readCounts(s.AnalysisBySourceAgent),
	}
}

func readCounts(counts map[string]int64) map[string]int {
	out := make(map[string]int, len(counts))
	for label, count := range counts {
		out[label] = int(count)
	}
	return out
}

func readReasonCounts(ctx context.Context, tx *sql.Tx, from, until string) (map[string]int, error) {
	// Only known evidence codes can enter the grouping; no free-form labels.
	rows, err := tx.QueryContext(ctx, `SELECT code.value,COUNT(DISTINCT events.id) FROM events,
 json_each(CASE WHEN length(analysis_reason_codes)<=4096 AND json_valid(analysis_reason_codes) THEN analysis_reason_codes ELSE '[]' END) AS code
 WHERE timestamp>=? AND timestamp<? AND code.type='text' AND code.value IN (SELECT value FROM json_each(?)) GROUP BY code.value`,
		from, until, encodeAnalysisCodes(evidenceCodeLabels))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var key string
		var count int
		if err := rows.Scan(&key, &count); err != nil {
			return nil, err
		}
		counts[key] = count
	}
	return counts, rows.Err()
}
