package db

import "context"

// The same bounded metadata projection as the paginated list, with an indexed exact ID lookup.
const readEventByID = `SELECT id, substr(timestamp,1,32),
 CASE WHEN decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED') THEN decision ELSE 'unknown' END,
 CASE WHEN structural_decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED') THEN structural_decision ELSE 'unknown' END,
 CASE WHEN source IN ('hook','run','codex-shell','mcp-proxy','shell','tui','web') THEN source ELSE 'unknown' END,
 CASE WHEN agent IN ('claude','codex','manual') THEN agent ELSE 'unknown' END,
 CASE WHEN profile IN ('relaxed','balanced','strict','custom') THEN profile ELSE 'unknown' END,
 CASE WHEN metadata='dry-run' THEN 'dry_run' ELSE 'unknown' END,
 CASE WHEN (source='tui' AND user_response IN ('approved_via_tui (scope: once)',
 'approved_via_tui (scope: command)','approved_via_tui (scope: session)','approved_via_tui (scope: forever)'))
 OR (source='web' AND user_response IN ('approved_via_web (scope: once)',
 'approved_via_web (scope: command)','approved_via_web (scope: session)','approved_via_web (scope: forever)')) THEN 'approved'
 WHEN (source='tui' AND user_response='denied_via_tui') OR (source='web' AND user_response='denied_via_web') THEN 'denied'
 ELSE 'unknown' END,
 CASE WHEN effective_decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED') THEN effective_decision
 WHEN decision IN ('SAFE','CAUTION','APPROVAL','BLOCKED') THEN decision ELSE 'unknown' END,
 COALESCE(substr(effective_decision,1,16),''), CASE WHEN analysis_status IN ('complete','incomplete','unknown_simple') THEN analysis_status ELSE 'unknown' END,
 COALESCE(substr(minimum_decision,1,16),''), COALESCE(substr(analysis_reason_codes,1,4096),'[]'),
 CASE WHEN policy_state IN ('primary','default','last_known_good','invalid') THEN policy_state ELSE 'unknown' END,
 analysis_subcommands, analysis_inputs FROM events WHERE id=?`

func (d *ReadDB) Event(ctx context.Context, id int64) (ReadEvent, error) {
	if id <= 0 {
		return ReadEvent{}, ErrReadQuery
	}
	return scanReadEvent(d.db.QueryRowContext(ctx, readEventByID, id))
}

// ReadEventText is only for explicit local reveal; never include it in list/export DTOs.
type ReadEventText struct {
	Command   string `json:"-"`
	Reason    string `json:"-"`
	Cwd       string `json:"-"`
	Workspace string `json:"-"`
	Truncated bool   `json:"-"`
}

func (d *ReadDB) EventText(ctx context.Context, id int64) (ReadEventText, error) {
	if id <= 0 {
		return ReadEventText{}, ErrReadQuery
	}
	var e ReadEventText
	row := d.db.QueryRowContext(ctx, `SELECT COALESCE(CAST(substr(CAST(COALESCE(command,'') AS BLOB),1,16384) AS TEXT),''),
 COALESCE(CAST(substr(CAST(COALESCE(reason,'') AS BLOB),1,16384) AS TEXT),''),
 COALESCE(CAST(substr(CAST(COALESCE(cwd,'') AS BLOB),1,16384) AS TEXT),''),
 COALESCE(CAST(substr(CAST(COALESCE(workspace_root,'') AS BLOB),1,16384) AS TEXT),''),
 (length(CAST(COALESCE(command,'') AS BLOB))>16384 OR length(CAST(COALESCE(reason,'') AS BLOB))>16384 OR
 length(CAST(COALESCE(cwd,'') AS BLOB))>16384 OR length(CAST(COALESCE(workspace_root,'') AS BLOB))>16384) FROM events WHERE id=?`, id)
	err := row.Scan(&e.Command, &e.Reason, &e.Cwd, &e.Workspace, &e.Truncated)
	return e, err
}
