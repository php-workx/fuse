package cli

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/php-workx/fuse/internal/db"
)

// VACUUM INTO gives a consistent SQLite copy, including committed WAL rows.
// OpenDB may migrate the copy, but never opens the source for writing.
func openReplaySnapshot(source string) (*db.DB, func(), error) {
	dir, err := os.MkdirTemp("", "fuse-replay-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	absolute, err := filepath.Abs(source)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	path := filepath.ToSlash(absolute)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(10000)"}
	handle, err := sql.Open("sqlite", uri.String())
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	copyPath := filepath.Join(dir, "events.db")
	_, err = handle.Exec("VACUUM INTO ?", copyPath)
	_ = handle.Close()
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("copy replay database: %w", err)
	}
	database, err := db.OpenDB(copyPath)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return database, func() { _ = database.Close(); cleanup() }, nil
}
