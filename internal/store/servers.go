package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

const serverColumns = `id,name,host,port,username,auth_type AS authType,host_fingerprint AS hostFingerprint,
 tags,description,default_cwd AS defaultCwd,readonly,default_sudo AS defaultSudo,blocked_paths AS blockedPaths,enabled,environment_id AS environmentId,
 created_at AS createdAt,updated_at AS updatedAt`
const publicColumns = serverColumns + `, (SELECT e.name FROM environments e WHERE e.id=servers.environment_id) AS environment,
 COALESCE(secret_enc != '',0) AS hasSecret,
 COALESCE(passphrase_enc != '',0) AS hasPassphrase,COALESCE(sudo_password_enc != '',0) AS hasSudoPassword`

func serverView(row map[string]any) error {
	for _, k := range []string{"readonly", "defaultSudo", "enabled", "hasSecret", "hasPassphrase", "hasSudoPassword"} {
		if v, ok := row[k]; ok {
			row[k] = v == int64(1)
		}
	}
	if err := decodeStringList(row, "tags"); err != nil {
		return err
	}
	return decodeStringList(row, "blockedPaths")
}

func (s *Store) ListServers() ([]map[string]any, error) {
	rows, err := queryRows(s.DB, "SELECT "+publicColumns+" FROM servers ORDER BY name")
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if err := serverView(row); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

func publicServer(db queryer, id int64) (map[string]any, error) {
	row, err := queryOne(db, "SELECT "+publicColumns+" FROM servers WHERE id=?", id)
	if err != nil {
		return nil, err
	}
	return row, serverView(row)
}

func (s *Store) Server(id int64) (map[string]any, error) { return publicServer(s.DB, id) }

// PublicServerByName is for discovery. Unlike ServerByName, it never reads or
// decrypts authentication material.
func (s *Store) PublicServerByName(name string) (map[string]any, error) {
	row, err := queryOne(s.DB, "SELECT "+publicColumns+" FROM servers WHERE name=?", name)
	if err != nil {
		return nil, err
	}
	return row, serverView(row)
}

// ServerByName is for internal use and returns decrypted credentials.
func (s *Store) ServerByName(name string) (map[string]any, error) {
	row, err := queryOne(s.DB, "SELECT "+serverColumns+", secret_enc AS secret,passphrase_enc AS passphrase,sudo_password_enc AS sudoPassword FROM servers WHERE name=?", name)
	if err != nil {
		return nil, err
	}
	if err = serverView(row); err != nil {
		return nil, err
	}
	for _, col := range []string{"secret", "passphrase", "sudoPassword"} {
		if raw, ok := row[col].(string); ok && raw != "" {
			row[col], err = Decrypt(s.key, raw)
			if err != nil {
				return nil, fmt.Errorf("decrypting %s: %w", col, err)
			}
		} else {
			row[col] = nil
		}
	}
	return row, nil
}

func encodeList(value any, nullable bool) (any, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var items []string
	if err = json.Unmarshal(encoded, &items); err != nil {
		return nil, err
	}
	if items == nil {
		if nullable {
			return nil, nil
		}
		return "[]", nil
	}
	return string(encoded), nil
}

// prepareServer normalizes JSON fields and stages encrypted credential updates.
// Omitted credentials retain the original ciphertext; explicit null clears it.
func (s *Store) prepareServer(data, input map[string]any) error {
	for _, k := range []string{"name", "host", "port", "username", "authType", "description", "defaultCwd", "enabled", "readonly", "defaultSudo", "environmentId"} {
		if v, ok := input[k]; ok {
			data[k] = v
		}
	}
	if data["readonly"] == true || data["readonly"] == int64(1) {
		data["defaultSudo"] = false
	}
	for _, k := range []string{"tags", "blockedPaths"} {
		if v, ok := input[k]; ok {
			encoded, err := encodeList(v, false)
			if err != nil {
				return err
			}
			data[k] = encoded
		}
	}
	for _, k := range []string{"secret", "sudoPassword", "passphrase"} {
		v, present := input[k]
		if !present {
			continue
		}
		if v == nil || v == "" {
			data[k] = nil
			continue
		}
		plain, ok := v.(string)
		if !ok {
			return fmt.Errorf("%s must be a string or null", k)
		}
		encrypted, err := Encrypt(s.key, plain)
		if err != nil {
			return err
		}
		data[k] = encrypted
	}
	return nil
}

func inventoryError(err error) error {
	var sqliteErr interface{ Code() int }
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() {
		case 2067: // SQLITE_CONSTRAINT_UNIQUE
			return ErrConflict
		case 787: // SQLITE_CONSTRAINT_FOREIGNKEY on servers.environment_id
			return ErrEnvironmentMissing
		}
	}
	return err
}

func (s *Store) CreateServer(input map[string]any) (map[string]any, error) {
	data := map[string]any{"port": 22, "authType": "password", "description": "", "readonly": false, "defaultSudo": false, "enabled": true, "tags": "[]", "blockedPaths": "[]"}
	if err := s.prepareServer(data, input); err != nil {
		return nil, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	created, err := prepareEnvironment(tx, data, input)
	if err != nil {
		return nil, err
	}
	ts := now()
	res, err := tx.Exec(`INSERT INTO servers (name,host,port,username,auth_type,secret_enc,passphrase_enc,sudo_password_enc,tags,description,default_cwd,readonly,default_sudo,blocked_paths,enabled,environment_id,created_at,updated_at)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, data["name"], data["host"], data["port"], data["username"], data["authType"], data["secret"], data["passphrase"], data["sudoPassword"], data["tags"], data["description"], data["defaultCwd"], data["readonly"], data["defaultSudo"], data["blockedPaths"], data["enabled"], data["environmentId"], ts, ts)
	if err != nil {
		return nil, inventoryError(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return commitServerEnvironment(tx, id, input, created)
}

func prepareEnvironment(tx *sql.Tx, data, input map[string]any) (bool, error) {
	value, set := input["environment"]
	if !set {
		return false, nil
	}
	if _, alsoID := input["environmentId"]; alsoID {
		return false, errors.New("environment 和 environmentId 不能同时指定")
	}
	id, created, err := ensureEnvironment(tx, value)
	if err == nil {
		data["environmentId"] = id
	}
	return created, err
}

func commitServerEnvironment(tx *sql.Tx, id int64, input map[string]any, created bool) (map[string]any, error) {
	row, err := commitServer(tx, id)
	if err == nil {
		if _, set := input["environment"]; set {
			row["environment_created"] = created
		}
	}
	return row, err
}

func commitServer(tx *sql.Tx, id int64) (map[string]any, error) {
	row, err := publicServer(tx, id)
	if err != nil {
		return nil, err
	}
	return row, tx.Commit()
}

func (s *Store) UpdateServer(id int64, input map[string]any) (map[string]any, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	data, err := queryOne(tx, "SELECT "+serverColumns+",secret_enc AS secret,passphrase_enc AS passphrase,sudo_password_enc AS sudoPassword FROM servers WHERE id=?", id)
	if err != nil {
		return nil, err
	}
	if err = s.prepareServer(data, input); err != nil {
		return nil, err
	}
	created, err := prepareEnvironment(tx, data, input)
	if err != nil {
		return nil, err
	}
	_, namedEnvironment := input["environment"]
	_, environmentID := input["environmentId"]
	if len(input) == 1 && (namedEnvironment || environmentID) {
		// A metadata-only move must not change the connection revision.
		if err = affected(tx.Exec("UPDATE servers SET environment_id=? WHERE id=?", data["environmentId"], id)); err != nil {
			return nil, inventoryError(err)
		}
		return commitServerEnvironment(tx, id, input, created)
	}
	_, err = tx.Exec(`UPDATE servers SET host_fingerprint=CASE WHEN host=? AND port=? THEN host_fingerprint ELSE NULL END,
 name=?,host=?,port=?,username=?,auth_type=?,secret_enc=?,passphrase_enc=?,sudo_password_enc=?,tags=?,description=?,default_cwd=?,readonly=?,default_sudo=?,blocked_paths=?,enabled=?,environment_id=?,updated_at=? WHERE id=?`,
		data["host"], data["port"], data["name"], data["host"], data["port"], data["username"], data["authType"], data["secret"], data["passphrase"], data["sudoPassword"], data["tags"], data["description"], data["defaultCwd"], data["readonly"], data["defaultSudo"], data["blockedPaths"], data["enabled"], data["environmentId"], now(), id)
	if err != nil {
		return nil, inventoryError(err)
	}
	return commitServerEnvironment(tx, id, input, created)
}

func (s *Store) SetFingerprint(id int64, fp *string) error {
	return affected(s.DB.Exec("UPDATE servers SET host_fingerprint=?,updated_at=? WHERE id=?", fp, now(), id))
}

// PinInitialFingerprint refuses to overwrite an existing pin or to pin a
// different server configuration if the inventory changed during the probe.
func (s *Store) PinInitialFingerprint(id int64, name, host string, port, revision int64, fp string) (bool, error) {
	res, err := s.DB.Exec(`UPDATE servers SET host_fingerprint=?,updated_at=MAX(updated_at+1,?)
		WHERE id=? AND name=? AND host=? AND port=? AND updated_at=? AND enabled=1
		AND COALESCE(host_fingerprint,'')=''`, fp, now(), id, name, host, port, revision)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) DeleteServer(id int64) error {
	return affected(s.DB.Exec("DELETE FROM servers WHERE id=?", id))
}
