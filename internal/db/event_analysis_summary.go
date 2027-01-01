package db

import (
	"fmt"
)

func (d *DB) summarizeEventAnalysis(summary *EventSummary) error {
	summary.ByAnalysisStatus = make(map[string]int)
	summary.ByAnalysisReason = make(map[string]int)
	summary.ByPolicyState = make(map[string]int)
	summary.AnalysisBySourceAgent = make(map[string]int)
	summary.ApprovalBySourceAgent = make(map[string]int)
	queries := []struct {
		sql  string
		dest map[string]int
	}{
		{`SELECT analysis_status,COUNT(*) FROM events GROUP BY analysis_status`, summary.ByAnalysisStatus},
		{`SELECT policy_state,COUNT(*) FROM events GROUP BY policy_state`, summary.ByPolicyState},
		{`SELECT code.value,COUNT(DISTINCT events.id) FROM events,
   json_each(CASE WHEN json_valid(analysis_reason_codes) THEN analysis_reason_codes ELSE '[]' END) AS code
   WHERE code.type='text' GROUP BY code.value`, summary.ByAnalysisReason},
	}
	for _, query := range queries {
		if err := d.countAnalysisDimension(query.sql, query.dest); err != nil {
			return err
		}
	}
	for reason := range summary.ByAnalysisReason {
		if !isEvidenceCode(reason) {
			delete(summary.ByAnalysisReason, reason)
		}
	}
	return d.countAnalysisBySourceAgent(summary)
}

func (d *DB) countAnalysisDimension(query string, counts map[string]int) error {
	rows, err := d.db.Query(query)
	if err != nil {
		return fmt.Errorf("summarize analysis: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var count int
		if err := rows.Scan(&key, &count); err != nil {
			return err
		}
		counts[key] = count
	}
	return rows.Err()
}

func (d *DB) countAnalysisBySourceAgent(summary *EventSummary) error {
	rows, err := d.db.Query(`SELECT COALESCE(source,''),COALESCE(agent,''),analysis_status,COUNT(*),
 SUM(CASE WHEN effective_decision='APPROVAL' OR
   (COALESCE(effective_decision,'') NOT IN ('SAFE','CAUTION','APPROVAL','BLOCKED') AND decision='APPROVAL')
   THEN 1 ELSE 0 END) FROM events GROUP BY source,agent,analysis_status`)
	if err != nil {
		return fmt.Errorf("summarize analysis source/agent: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var source, agent, status string
		var count, approvals int
		if err := rows.Scan(&source, &agent, &status, &count, &approvals); err != nil {
			return err
		}
		key := sourceAgentKey(source, agent)
		summary.AnalysisBySourceAgent[key+" / "+status] += count
		if approvals > 0 {
			summary.ApprovalBySourceAgent[key] += approvals
		}
	}
	return rows.Err()
}
