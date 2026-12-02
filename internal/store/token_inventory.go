package store

import (
	"database/sql"
	"strings"
)

// TokenSummaries keeps potentially large name snapshots out of the token list.
// The complete editable scope is available from Token, on explicit request.
func (s *Store) TokenSummaries() ([]map[string]any, error) {
	rows, err := queryRows(s.DB, `SELECT id,name,prefix,tool_scope AS toolScope,
	 revoked,created_at AS createdAt,last_used_at AS lastUsedAt,
	 server_scope IS NULL AS allServers,
	 CASE WHEN server_scope IS NULL THEN NULL ELSE (SELECT COUNT(DISTINCT value) FROM json_each(server_scope)) END AS serverScopeCount
	 FROM api_tokens ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		row["revoked"] = row["revoked"] == int64(1)
		row["allServers"] = row["allServers"] == int64(1)
		if err = decodeStringList(row, "toolScope"); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// TokenServerPage includes names whose servers have since been removed. Those
// names still belong to a static token scope and must not disappear on editing.
func (s *Store) TokenServerPage(id int64, environment *int64, search string, page, size int, missing bool) (map[string]any, error) {
	page, size, offset, err := inventoryPage(page, size)
	if err != nil {
		return nil, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = checkEnvironment(tx, environment); err != nil {
		return nil, err
	}
	var raw sql.NullString
	if err := tx.QueryRow("SELECT server_scope FROM api_tokens WHERE id=?", id).Scan(&raw); err != nil {
		return nil, err
	}
	var scope any
	if raw.Valid {
		scope = raw.String
	}
	from := `WITH targets AS (
	 SELECT name FROM servers WHERE ? IS NULL
	 UNION SELECT value AS name FROM json_each(?)
	 ) SELECT %s FROM targets t LEFT JOIN servers s ON s.name=t.name
	 LEFT JOIN environments e ON e.id=s.environment_id`
	args := []any{scope, scope}
	clauses := []string{}
	if environment != nil {
		if *environment == 0 {
			clauses = append(clauses, "s.id IS NOT NULL AND s.environment_id IS NULL")
		} else {
			clauses = append(clauses, "s.environment_id=?")
			args = append(args, *environment)
		}
	}
	if missing {
		clauses = append(clauses, "s.id IS NULL")
	}
	if search = strings.TrimSpace(search); search != "" {
		clauses = append(clauses, `(instr(lower(t.name),lower(?))>0 OR instr(lower(COALESCE(s.host,'')),lower(?))>0 OR instr(lower(COALESCE(s.username,'')),lower(?))>0 OR instr(lower(COALESCE(s.username||'@'||s.host||':'||s.port,'')),lower(?))>0)`)
		args = append(args, search, search, search, search)
	}
	if len(clauses) > 0 {
		from += " WHERE " + strings.Join(clauses, " AND ")
	}
	var count int64
	if err := tx.QueryRow(strings.Replace(from, "%s", "COUNT(*)", 1), args...).Scan(&count); err != nil {
		return nil, err
	}
	columns := `t.name,CASE WHEN s.id IS NULL THEN '' ELSE s.username||'@'||s.host||':'||s.port END AS address,
	 COALESCE(s.enabled,0) AS enabled,s.id IS NOT NULL AS registered,s.environment_id AS environmentId,e.name AS environment`
	query := strings.Replace(from, "%s", columns, 1) + " ORDER BY t.name LIMIT ? OFFSET ?"
	rows, err := queryRows(tx, query, append(args, size, offset)...)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		row["enabled"] = row["enabled"] == int64(1)
		row["registered"] = row["registered"] == int64(1)
	}
	return map[string]any{"rows": rows, "total": count, "page": page, "pageSize": size}, tx.Commit()
}
