package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

var ErrOrderChanged = errors.New("环境列表已变化，请重新排序")
var ErrInvalidOrder = errors.New("排序必须包含每个环境且只包含一次")

// Environment names can change without changing server membership. Removing an
// environment returns its servers to the ungrouped list through the foreign key.
func listEnvironments(db queryer, includeUngrouped bool) ([]map[string]any, error) {
	return queryRows(db, `WITH inventory(id,name) AS (
		SELECT id,name FROM environments UNION ALL SELECT 0,'未分组' WHERE ?
	), ranks AS (
		SELECT value AS id,key AS position
		FROM json_each((SELECT value FROM settings WHERE key='environment_order'))
	)
	SELECT i.id,i.name FROM inventory i LEFT JOIN ranks r ON r.id=i.id
	ORDER BY r.position IS NULL,r.position,i.id=0,i.id`, includeUngrouped)
}

func (s *Store) ListEnvironments(includeUngrouped bool) ([]map[string]any, error) {
	return listEnvironments(s.DB, includeUngrouped)
}

// Resolve names using the same collation as the environment name constraint.
func (s *Store) EnvironmentID(name string) (int64, error) {
	var id int64
	err := s.DB.QueryRow("SELECT id FROM environments WHERE name=?", name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrEnvironmentMissing
	}
	return id, err
}

// The order is a display preference. ID zero represents unassigned machines.
// Compare the caller's previous order in the same transaction as the write.
func (s *Store) ReorderEnvironments(previous, next []int64) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := listEnvironments(tx, true)
	if err != nil {
		return err
	}
	current := make([]int64, len(rows))
	for i, row := range rows {
		current[i] = row["id"].(int64)
	}
	if !slices.Equal(previous, current) {
		return ErrOrderChanged
	}
	sorted := slices.Clone(next)
	slices.Sort(sorted)
	slices.Sort(current)
	if !slices.Equal(sorted, current) {
		return ErrInvalidOrder
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO settings(key,value) VALUES('environment_order',?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(raw))
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CreateEnvironment(name string) (map[string]any, error) {
	row, err := queryOne(s.DB, "INSERT INTO environments(name) VALUES (?) RETURNING id,name", name)
	return row, inventoryError(err)
}

func (s *Store) RenameEnvironment(id int64, name string) (map[string]any, error) {
	row, err := queryOne(s.DB, "UPDATE environments SET name=? WHERE id=? RETURNING id,name", name, id)
	return row, inventoryError(err)
}

func (s *Store) DeleteEnvironment(id int64) error {
	return affected(s.DB.Exec("DELETE FROM environments WHERE id=?", id))
}

// updated_at is also the SSH connection revision. A move must not invalidate
// a connection or handshake that is using the same credentials and host key.
func (s *Store) MoveServer(id int64, environment *int64) error {
	return inventoryError(affected(s.DB.Exec("UPDATE servers SET environment_id=? WHERE id=?", environment, id)))
}
