// Package instance serializes public server processes sharing a data directory.
package instance

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

var ErrInUse = errors.New("another mcp-for-shell process is using this data directory")

type lock struct {
	db *sql.DB
	tx *sql.Tx
}

// Acquire holds an exclusive SQLite transaction on a file separate from the
// application database. The OS releases it even if the process is killed.
// Leave the file in place so all future processes coordinate on the same inode.
func Acquire(dataDir string) (io.Closer, error) {
	file, err := filepath.Abs(filepath.Join(dataDir, ".mcp-shell-instance.sqlite"))
	if err != nil {
		return nil, err
	}
	path := filepath.ToSlash(file)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	query := url.Values{"_txlock": {"exclusive"}, "_pragma": {"busy_timeout(0)"}}
	location := url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}
	db, err := sql.Open("sqlite", location.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	tx, err := db.Begin()
	if err != nil {
		db.Close()
		var sqliteErr interface{ Code() int }
		if errors.As(err, &sqliteErr) {
			switch sqliteErr.Code() & 255 {
			case 5, 6: // SQLITE_BUSY, SQLITE_LOCKED
				return nil, fmt.Errorf("%w: %s", ErrInUse, dataDir)
			}
		}
		return nil, fmt.Errorf("lock data directory %s: %w", dataDir, err)
	}
	return &lock{db: db, tx: tx}, nil
}

func (l *lock) Close() error {
	err := l.tx.Rollback()
	if errors.Is(err, sql.ErrTxDone) {
		err = nil
	}
	return errors.Join(err, l.db.Close())
}
