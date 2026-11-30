package store

import "strings"

const tokenColumns = `id,name,prefix,server_scope AS serverScope,tool_scope AS toolScope,
 revoked,created_at AS createdAt,last_used_at AS lastUsedAt`

func tokenView(row map[string]any) error {
	row["revoked"] = row["revoked"] == int64(1)
	if err := decodeStringList(row, "serverScope"); err != nil {
		return err
	}
	return decodeStringList(row, "toolScope")
}

func (s *Store) ListTokens() ([]map[string]any, error) {
	rows, err := queryRows(s.DB, "SELECT "+tokenColumns+" FROM api_tokens ORDER BY created_at DESC")
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if err := tokenView(row); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

func getToken(db queryer, id int64) (map[string]any, error) {
	row, err := queryOne(db, "SELECT "+tokenColumns+" FROM api_tokens WHERE id=?", id)
	if err != nil {
		return nil, err
	}
	return row, tokenView(row)
}

func (s *Store) Token(id int64) (map[string]any, error) { return getToken(s.DB, id) }

func (s *Store) CreateToken(name string, serverScope, toolScope []string) (map[string]any, error) {
	random, err := RandomToken(32)
	if err != nil {
		return nil, err
	}
	plain := "mcps_" + random
	servers, err := encodeList(serverScope, true)
	if err != nil {
		return nil, err
	}
	tools, err := encodeList(toolScope, true)
	if err != nil {
		return nil, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec("INSERT INTO api_tokens(name,token_hash,prefix,server_scope,tool_scope,created_at) VALUES(?,?,?,?,?,?)", name, tokenHash(plain), plain[:11], servers, tools, now())
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	row, err := getToken(tx, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"token": plain, "record": row}, tx.Commit()
}

func (s *Store) UpdateToken(id int64, changes map[string]any) error {
	var sets []string
	var params []any
	for _, f := range []struct{ key, col string }{{"serverScope", "server_scope"}, {"toolScope", "tool_scope"}} {
		if v, ok := changes[f.key]; ok {
			encoded, err := encodeList(v, true)
			if err != nil {
				return err
			}
			sets = append(sets, f.col+"=?")
			params = append(params, encoded)
		}
	}
	if len(sets) == 0 {
		_, err := s.Token(id)
		return err
	}
	params = append(params, id)
	return affected(s.DB.Exec("UPDATE api_tokens SET "+strings.Join(sets, ",")+" WHERE id=?", params...))
}

func (s *Store) VerifyToken(plain string) (map[string]any, error) {
	// RETURNING performs the revocation check and last-used update atomically.
	row, err := queryOne(s.DB, "UPDATE api_tokens SET last_used_at=? WHERE token_hash=? AND revoked=0 RETURNING "+tokenColumns, now(), tokenHash(plain))
	if err != nil {
		return nil, err
	}
	return row, tokenView(row)
}

func (s *Store) RevokeToken(id int64) error {
	return affected(s.DB.Exec("UPDATE api_tokens SET revoked=1 WHERE id=?", id))
}

func (s *Store) DeleteToken(id int64) error {
	return affected(s.DB.Exec("DELETE FROM api_tokens WHERE id=?", id))
}
