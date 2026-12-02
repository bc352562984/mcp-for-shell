package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

const DefaultInventoryPageSize = 20
const MaxInventoryPageSize = 100

var ErrInvalidInventoryQuery = errors.New("目录查询参数无效")

// ServerQuery applies authorization and filtering before counting or paging.
// A nil scope means all servers; an explicitly empty scope means no servers.
// EnvironmentID nil means all environments and zero means ungrouped.
type ServerQuery struct {
	EnvironmentID *int64
	Scope         []string
	EnabledOnly   bool
	Query         string
	Tag           string
	Status        string
	Access        string
	Page          int
	PageSize      int
}

type EnvironmentQuery struct {
	Scope            []string
	EnabledOnly      bool
	Query            string
	Page             int
	PageSize         int
	IncludeUngrouped bool
}

func inventoryPage(page, size int) (int, int, int, error) {
	if page == 0 {
		page = 1
	}
	if size == 0 {
		size = DefaultInventoryPageSize
	}
	if page < 1 || size < 1 || size > MaxInventoryPageSize || page-1 > int(^uint(0)>>1)/size {
		return 0, 0, 0, ErrInvalidInventoryQuery
	}
	return page, size, (page - 1) * size, nil
}

func scopeCondition(scope []string, clauses *[]string, args *[]any) {
	if scope != nil {
		encoded, _ := json.Marshal(scope)
		*clauses = append(*clauses, "name IN (SELECT value FROM json_each(?))")
		*args = append(*args, string(encoded))
	}
}

func serverConditions(q ServerQuery) (string, []any, error) {
	clauses := []string{"1"}
	args := []any{}
	if q.EnvironmentID != nil {
		if *q.EnvironmentID < 0 {
			return "", nil, ErrInvalidInventoryQuery
		}
		if *q.EnvironmentID == 0 {
			clauses = append(clauses, "environment_id IS NULL")
		} else {
			clauses = append(clauses, "environment_id=?")
			args = append(args, *q.EnvironmentID)
		}
	}
	scopeCondition(q.Scope, &clauses, &args)
	if q.EnabledOnly {
		clauses = append(clauses, "enabled=1")
	}
	if term := strings.TrimSpace(q.Query); term != "" {
		// instr treats %, _ and backslashes as literal search text.
		fields := []string{"name", "host", "username", "description", "tags", "username || '@' || host || ':' || port"}
		search := make([]string, 0, len(fields))
		for _, field := range fields {
			search = append(search, "instr(lower("+field+"),lower(?))>0")
			args = append(args, term)
		}
		clauses = append(clauses, "("+strings.Join(search, " OR ")+")")
	}
	if q.Tag != "" {
		clauses = append(clauses, "EXISTS (SELECT 1 FROM json_each(servers.tags) WHERE value=?)")
		args = append(args, q.Tag)
	}
	switch q.Status {
	case "":
	case "enabled":
		clauses = append(clauses, "enabled=1")
	case "disabled":
		clauses = append(clauses, "enabled=0")
	case "pending":
		clauses = append(clauses, "COALESCE(host_fingerprint,'')=''")
	case "trusted":
		clauses = append(clauses, "COALESCE(host_fingerprint,'')!=''")
	default:
		return "", nil, ErrInvalidInventoryQuery
	}
	switch q.Access {
	case "":
	case "readonly":
		clauses = append(clauses, "readonly=1")
	case "sudo":
		clauses = append(clauses, "default_sudo=1")
	case "root":
		clauses = append(clauses, "username='root'")
	default:
		return "", nil, ErrInvalidInventoryQuery
	}
	return strings.Join(clauses, " AND "), args, nil
}

func checkEnvironment(db queryer, id *int64) error {
	if id == nil || *id == 0 {
		return nil
	}
	_, err := queryOne(db, "SELECT id FROM environments WHERE id=?", *id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrEnvironmentMissing
	}
	return err
}

func (s *Store) QueryServers(q ServerQuery) (map[string]any, error) {
	page, size, offset, err := inventoryPage(q.Page, q.PageSize)
	if err != nil {
		return nil, err
	}
	where, args, err := serverConditions(q)
	if err != nil {
		return nil, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = checkEnvironment(tx, q.EnvironmentID); err != nil {
		return nil, err
	}
	var total int64
	if err = tx.QueryRow("SELECT COUNT(*) FROM servers WHERE "+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := queryRows(tx, "SELECT "+publicColumns+" FROM servers WHERE "+where+" ORDER BY name,id LIMIT ? OFFSET ?", append(args, size, offset)...)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if err = serverView(row); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return map[string]any{"rows": rows, "total": total, "page": page, "pageSize": size}, nil
}

// ServerNames supplies a static selection snapshot for an administrator's
// explicit bulk-selection action. It reads names only, not server details.
func (s *Store) ServerNames(q ServerQuery) ([]string, error) {
	where, args, err := serverConditions(q)
	if err != nil {
		return nil, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = checkEnvironment(tx, q.EnvironmentID); err != nil {
		return nil, err
	}
	rows, err := queryRows(tx, "SELECT name FROM servers WHERE "+where+" ORDER BY name", args...)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row["name"].(string))
	}
	return names, tx.Commit()
}

// environmentInventory groups authorized server rows once. No credentials or
// server inventories are materialized to calculate these summaries.
func environmentInventory(q EnvironmentQuery, id *int64) (string, []any) {
	clauses := []string{"1"}
	scopeArgs := []any{}
	scopeCondition(q.Scope, &clauses, &scopeArgs)
	if q.EnabledOnly {
		clauses = append(clauses, "enabled=1")
	}
	if id != nil {
		if *id == 0 {
			clauses = append(clauses, "environment_id IS NULL")
		} else {
			clauses = append(clauses, "environment_id=?")
			scopeArgs = append(scopeArgs, *id)
		}
	}
	query := `WITH inventory(id,name,description) AS (
		SELECT id,name,description FROM environments
		UNION ALL SELECT 0,'未分组','尚未分配环境的服务器' WHERE ?
	), counts AS (
		SELECT COALESCE(environment_id,0) AS id, COUNT(*) AS serverCount,
		SUM(enabled=1) AS enabledCount,
		SUM(COALESCE(host_fingerprint,'')='') AS pendingFingerprintCount
		FROM servers WHERE ` + strings.Join(clauses, " AND ") + ` GROUP BY environment_id
	), ranks AS (
		SELECT value AS id,key AS position
		FROM json_each((SELECT value FROM settings WHERE key='environment_order'))
	), summaries AS (
		SELECT i.id,i.name,i.description,
		COALESCE(c.serverCount,0) AS serverCount,
		COALESCE(c.enabledCount,0) AS enabledCount,
		COALESCE(c.pendingFingerprintCount,0) AS pendingFingerprintCount,
		r.position AS position
		FROM inventory i LEFT JOIN counts c ON c.id=i.id LEFT JOIN ranks r ON r.id=i.id
		WHERE 1`
	args := append([]any{q.IncludeUngrouped}, scopeArgs...)
	if q.Scope != nil {
		query += " AND COALESCE(c.serverCount,0)>0"
	}
	if term := strings.TrimSpace(q.Query); term != "" {
		query += " AND (instr(lower(i.name),lower(?))>0 OR instr(lower(i.description),lower(?))>0)"
		args = append(args, term, term)
	}
	if id != nil {
		query += " AND i.id=?"
		args = append(args, *id)
	}
	return query + ") ", args
}

const environmentSummaryColumns = "id,name,description,serverCount,enabledCount,pendingFingerprintCount"
const environmentSummaryOrder = "position IS NULL,position,id=0,id"

func (s *Store) QueryEnvironments(q EnvironmentQuery) (map[string]any, error) {
	page, size, offset, err := inventoryPage(q.Page, q.PageSize)
	if err != nil {
		return nil, err
	}
	prefix, args := environmentInventory(q, nil)
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var total int64
	if err = tx.QueryRow(prefix+"SELECT COUNT(*) FROM summaries", args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := queryRows(tx, prefix+"SELECT "+environmentSummaryColumns+" FROM summaries ORDER BY "+environmentSummaryOrder+" LIMIT ? OFFSET ?", append(args, size, offset)...)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return map[string]any{"rows": rows, "total": total, "page": page, "pageSize": size}, nil
}

// EnvironmentSummary is an administrator-facing lookup including the virtual
// ungrouped environment. MCP discovery must use QueryEnvironments with a scope.
func (s *Store) EnvironmentSummary(id int64) (map[string]any, error) {
	if id < 0 {
		return nil, ErrInvalidInventoryQuery
	}
	prefix, args := environmentInventory(EnvironmentQuery{IncludeUngrouped: true}, &id)
	row, err := queryOne(s.DB, prefix+"SELECT "+environmentSummaryColumns+" FROM summaries", args...)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrEnvironmentMissing
	}
	return row, err
}
