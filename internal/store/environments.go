package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf16"
)

var ErrOrderChanged = errors.New("环境列表已变化，请重新排序")
var ErrInvalidOrder = errors.New("排序必须包含每个环境且只包含一次")
var ErrInvalidEnvironmentName = errors.New("请输入 1 到 64 个字符的单行环境名称，且不能使用保留名称“未分组”")

// NormalizeEnvironmentName shares the panel's single-line and UTF-16 length
// rules with implicit creation through server management tools.
func NormalizeEnvironmentName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "未分组" || len(utf16.Encode([]rune(name))) > 64 || strings.ContainsAny(name, "\r\n\x00") {
		return "", ErrInvalidEnvironmentName
	}
	return name, nil
}

// Environment names can change without changing server membership. Removing an
// environment returns its servers to the ungrouped list through the foreign key.
func listEnvironments(db queryer, includeUngrouped bool) ([]map[string]any, error) {
	return queryRows(db, `WITH inventory(id,name,description) AS (
		SELECT id,name,description FROM environments UNION ALL SELECT 0,'未分组','尚未分配环境的服务器' WHERE ?
	), ranks AS (
		SELECT value AS id,key AS position
		FROM json_each((SELECT value FROM settings WHERE key='environment_order'))
	)
	SELECT i.id,i.name,i.description FROM inventory i LEFT JOIN ranks r ON r.id=i.id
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
	return s.CreateEnvironmentWithDescription(name, "")
}

func (s *Store) CreateEnvironmentWithDescription(name, description string) (map[string]any, error) {
	name, err := NormalizeEnvironmentName(name)
	if err != nil {
		return nil, err
	}
	row, err := queryOne(s.DB, "INSERT INTO environments(name,description) VALUES (?,?) RETURNING id,name,description", name, description)
	return row, inventoryError(err)
}

func (s *Store) RenameEnvironment(id int64, name string) (map[string]any, error) {
	name, err := NormalizeEnvironmentName(name)
	if err != nil {
		return nil, err
	}
	row, err := queryOne(s.DB, "UPDATE environments SET name=? WHERE id=? RETURNING id,name,description", name, id)
	return row, inventoryError(err)
}

func (s *Store) UpdateEnvironment(id int64, name, description string) (map[string]any, error) {
	name, err := NormalizeEnvironmentName(name)
	if err != nil {
		return nil, err
	}
	row, err := queryOne(s.DB, "UPDATE environments SET name=?,description=? WHERE id=? RETURNING id,name,description", name, description, id)
	return row, inventoryError(err)
}

// ensureEnvironment is always called inside the server mutation's transaction.
// A failed server mutation therefore cannot leave a newly created empty group.
func ensureEnvironment(tx *sql.Tx, value any) (any, bool, error) {
	if value == nil {
		return nil, false, nil
	}
	name, ok := value.(string)
	if !ok {
		return nil, false, ErrInvalidEnvironmentName
	}
	name = strings.TrimSpace(name)
	if name == "未分组" {
		return nil, false, nil
	}
	name, err := NormalizeEnvironmentName(name)
	if err != nil {
		return nil, false, err
	}
	res, err := tx.Exec("INSERT INTO environments(name) VALUES (?) ON CONFLICT(name) DO NOTHING", name)
	if err != nil {
		return nil, false, inventoryError(err)
	}
	created, err := res.RowsAffected()
	if err != nil {
		return nil, false, err
	}
	var id int64
	err = tx.QueryRow("SELECT id FROM environments WHERE name=?", name).Scan(&id)
	return id, created == 1, err
}

func (s *Store) DeleteEnvironment(id int64) error {
	return affected(s.DB.Exec("DELETE FROM environments WHERE id=?", id))
}

// updated_at is also the SSH connection revision. A move must not invalidate
// a connection or handshake that is using the same credentials and host key.
func (s *Store) MoveServer(id int64, environment *int64) error {
	return inventoryError(affected(s.DB.Exec("UPDATE servers SET environment_id=? WHERE id=?", environment, id)))
}
