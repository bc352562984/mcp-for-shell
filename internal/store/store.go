package store

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema_v1.sql
var firstMigration string

var ErrConflict = errors.New("duplicate name")
var ErrEnvironmentMissing = errors.New("environment no longer exists")

type Store struct {
	DB  *sql.DB
	key []byte
}

// Open accepts the exact SQLite file and the raw 32-byte credential key.
func Open(dbPath string, masterKey []byte) (*Store, error) {
	if len(masterKey) != 32 {
		return nil, errors.New("master key must contain 32 bytes")
	}
	dsn := dbPath
	if dbPath != ":memory:" {
		absolute, err := filepath.Abs(dbPath)
		if err != nil {
			return nil, err
		}
		p := filepath.ToSlash(absolute)
		if filepath.VolumeName(absolute) != "" && p[0] != '/' {
			p = "/" + p
		}
		params := url.Values{"_pragma": {"busy_timeout(5000)", "foreign_keys(1)"}}
		u := url.URL{Scheme: "file", Path: p, RawQuery: params.Encode()}
		dsn = u.String()
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// A single writer also gives :memory: databases and per-connection pragmas
	// the same semantics as DatabaseSync in the original backend.
	db.SetMaxOpenConns(1)
	if err = verifyStoredCredentials(db, masterKey); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON; PRAGMA journal_mode=WAL"); err == nil {
		err = migrate(db)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{DB: db, key: append([]byte(nil), masterKey...)}, nil
}

func (s *Store) Close() error { return s.DB.Close() }

// Check the authenticated ciphertext before any journal-mode or schema changes.
// A new database or one without encrypted fields has no stored key verifier.
func verifyStoredCredentials(db *sql.DB, key []byte) error {
	var exists bool
	if err := db.QueryRow("SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type='table' AND name='servers')").Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return nil
	}
	rows, err := db.Query("SELECT secret_enc,passphrase_enc,sudo_password_enc FROM servers")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var fields [3]sql.NullString
		if err = rows.Scan(&fields[0], &fields[1], &fields[2]); err != nil {
			return err
		}
		for _, f := range fields {
			if !f.Valid || f.String == "" {
				continue
			}
			if _, err := Decrypt(key, f.String); err != nil {
				return errors.New("cannot decrypt existing server credentials; verify the original MASTER_KEY or master.key and database backup")
			}
		}
	}
	return rows.Err()
}

func migrate(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)"); err != nil {
		return err
	}
	var version int
	err = tx.QueryRow("SELECT version FROM schema_version").Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.Exec("INSERT INTO schema_version (version) VALUES (0)")
	}
	if err != nil {
		return err
	}
	migrations := []string{
		firstMigration,
		"ALTER TABLE api_tokens ADD COLUMN tool_scope TEXT",
		"ALTER TABLE servers ADD COLUMN default_sudo INTEGER NOT NULL DEFAULT 0 CHECK(default_sudo IN (0,1))",
		`CREATE TABLE environments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL COLLATE NOCASE UNIQUE
		);
		INSERT INTO environments(name) VALUES ('生产环境'), ('测试环境');
		ALTER TABLE servers ADD COLUMN environment_id INTEGER REFERENCES environments(id) ON DELETE SET NULL;
		CREATE INDEX servers_by_environment ON servers(environment_id);`,
		`ALTER TABLE environments ADD COLUMN description TEXT NOT NULL DEFAULT '';
		CREATE INDEX servers_by_environment_enabled_name ON servers(environment_id,enabled,name);
		CREATE INDEX servers_by_environment_name ON servers(environment_id,name);`,
	}
	if version < 0 || version > len(migrations) {
		return fmt.Errorf("unsupported database schema version %d", version)
	}
	for version < len(migrations) {
		if _, err = tx.Exec(migrations[version]); err != nil {
			return fmt.Errorf("applying database migration %d: %w", version+1, err)
		}
		version++
		if _, err = tx.Exec("UPDATE schema_version SET version = ?", version); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) GetSetting(key string, dst any) (bool, error) {
	var raw string
	err := s.DB.QueryRow("SELECT value FROM settings WHERE key=?", key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), dst)
}

func (s *Store) SetSetting(key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec("INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, string(raw))
	return err
}

type queryer interface {
	Query(string, ...any) (*sql.Rows, error)
}

func queryRows(db queryer, query string, args ...any) ([]map[string]any, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := make([]map[string]any, 0)
	for rows.Next() {
		values, dest := make([]any, len(cols)), make([]any, len(cols))
		for i := range values {
			dest[i] = &values[i]
		}
		if err = rows.Scan(dest...); err != nil {
			return nil, err
		}
		record := make(map[string]any, len(cols))
		for i, name := range cols {
			record[name] = values[i]
		}
		result = append(result, record)
	}
	return result, rows.Err()
}

func queryOne(db queryer, query string, args ...any) (map[string]any, error) {
	records, err := queryRows(db, query, args...)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, sql.ErrNoRows
	}
	return records[0], nil
}

func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

func decodeStringList(row map[string]any, key string) error {
	if row[key] == nil {
		return nil
	}
	raw, ok := row[key].(string)
	if !ok {
		return fmt.Errorf("invalid database value for %s", key)
	}
	var list []string
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return fmt.Errorf("invalid %s: %w", key, err)
	}
	row[key] = list
	return nil
}

func now() int64 { return time.Now().UnixMilli() }
