package db

import "context"

// The same bounded metadata projection as the paginated list, with an indexed exact ID lookup.
const readEventByID = `SELECT ` + readEventColumns + ` FROM events WHERE id=?`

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
