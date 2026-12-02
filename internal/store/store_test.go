package store

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestExistingNodeDatabaseRoundTrip(t *testing.T) {
	if os.Getenv("MCP_LEGACY_ROOT") == "" {
		t.Skip("set MCP_LEGACY_ROOT for legacy database interoperability")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node 24+ required for original-backend compatibility test")
	}
	version, err := exec.Command(node, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	major, _ := strconv.Atoi(strings.Split(strings.TrimPrefix(string(version), "v"), ".")[0])
	if major < 24 {
		t.Skip("original backend requires Node 24+")
	}
	dir := t.TempDir()
	runNode := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command(node, append([]string{"testdata/compat.mjs"}, args...)...)
		cmd.Env = append(os.Environ(), "DATA_DIR="+dir, "MASTER_KEY=", "ADMIN_USERNAME=fixture-admin", "ADMIN_PASSWORD=initial fixture password")
		var diagnostics bytes.Buffer
		cmd.Stderr = &diagnostics
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("Node fixture failed: %v: %s", err, diagnostics.String())
		}
		return out
	}
	var seed struct {
		ID    int64
		Token string
	}
	if err = json.Unmarshal(runNode("seed"), &seed); err != nil {
		t.Fatal(err)
	}
	// A SQLite snapshot includes committed WAL contents. Never copy just a live
	// database file when preparing the backup for a deployment rollback.
	dbPath := filepath.Join(dir, "mcp-shell.db")
	backupPath := filepath.Join(dir, "before-upgrade.sqlite")
	beforeUpgrade, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = beforeUpgrade.Exec("VACUUM INTO ?", backupPath); err != nil {
		t.Fatal(err)
	}
	if err = beforeUpgrade.Close(); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	key, err := LoadMasterKey(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(dbPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	legacy, err := s.ServerByName("legacy-fixture")
	if err != nil || legacy["secret"] != "fixture-key-海" || legacy["passphrase"] != "fixture-passphrase" || legacy["sudoPassword"] != "fixture-sudo" {
		t.Fatalf("legacy credential decode: %v", err)
	}
	public, err := s.Server(seed.ID)
	if err != nil || public["hasSecret"] != true || public["secret"] != nil || public["hostFingerprint"] != "SHA256:fixture" || public["defaultSudo"] != false {
		t.Fatalf("legacy public view: %v", err)
	}
	token, err := s.VerifyToken(seed.Token)
	if err != nil || !reflect.DeepEqual(token["serverScope"], []string{"legacy-fixture"}) || !reflect.DeepEqual(token["toolScope"], []string{}) {
		t.Fatalf("legacy token: %v %v", token, err)
	}
	var admin struct {
		Username     string `json:"username"`
		PasswordHash string `json:"passwordHash"`
	}
	found, err := s.GetSetting("admin", &admin)
	if err != nil || !found || !VerifyPassword("initial fixture password", admin.PasswordHash) {
		t.Fatal("legacy admin login failed", err)
	}
	stats, err := s.Stats(1)
	if err != nil || stats["totals"].(map[string]any)["ok"] != int64(1) {
		t.Fatalf("legacy stats: %v %v", stats, err)
	}
	admin.PasswordHash, err = HashPassword("updated fixture password")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetSetting("admin", admin); err != nil {
		t.Fatal(err)
	}
	if err = s.SetSetting("fixture-setting", map[string]int{"value": 42}); err != nil {
		t.Fatal(err)
	}
	public, err = s.UpdateServer(seed.ID, map[string]any{"host": "updated.invalid", "secret": "Go 密文", "sudoPassword": nil})
	if err != nil || public["hostFingerprint"] != nil {
		t.Fatalf("endpoint update: %v", err)
	}
	created, err := s.CreateToken("new", nil, []string{"list_servers"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.StartAudit(map[string]any{"source": "panel", "kind": "task", "action": "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.MarkInterrupted(); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	runNode("read", created["token"].(string))
	// Both runtimes are stopped before restoring the pre-upgrade database. The
	// original master.key is unchanged; later Go writes are absent after rollback.
	for _, suffix := range []string{"-wal", "-shm"} {
		if err = os.Remove(dbPath + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(dbPath, backup, 0600); err != nil {
		t.Fatal(err)
	}
	runNode("read-restored", seed.Token)
}

func TestMigrateVersionOneAndNewWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db with #.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(firstMigration + ";CREATE TABLE schema_version(version INTEGER NOT NULL);INSERT INTO schema_version VALUES(1);INSERT INTO api_tokens(name,token_hash,prefix,created_at) VALUES('old','hash','mcps_',1)")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var version int
	if err = s.DB.QueryRow("SELECT version FROM schema_version").Scan(&version); err != nil || version != 5 {
		t.Fatal(version, err)
	}
	old, err := s.Token(1)
	if err != nil || old["toolScope"] != nil {
		t.Fatal(old, err)
	}
	input := map[string]any{"name": "fixture", "host": "example.invalid", "username": "user", "secret": "password", "tags": []string{"one"}}
	row, err := s.CreateServer(input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateServer(input); !errors.Is(err, ErrConflict) {
		t.Fatal("expected name conflict", err)
	}
	id := row["id"].(int64)
	fp := "SHA256:example"
	if err = s.SetFingerprint(id, &fp); err != nil {
		t.Fatal(err)
	}
	row, err = s.UpdateServer(id, map[string]any{"name": "renamed", "port": 22})
	if err != nil || row["hostFingerprint"] != fp || row["hasSecret"] != true {
		t.Fatal(row, err)
	}
	created, err := s.CreateToken("test", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tokenID := created["record"].(map[string]any)["id"].(int64)
	if err = s.UpdateToken(tokenID, map[string]any{"serverScope": []string{}, "toolScope": []string{"list_servers"}}); err != nil {
		t.Fatal(err)
	}
	if err = s.RevokeToken(tokenID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.VerifyToken(created["token"].(string)); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("expected revoked token unavailable", err)
	}
	logID, err := s.StartAudit(map[string]any{"source": "panel", "kind": "exec", "action": "example", "command": "fixture 10%"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.FinishAudit(logID, map[string]any{"status": "ok", "durationMs": 5}); err != nil {
		t.Fatal(err)
	}
	logs, err := s.Audit(url.Values{"q": {"10%"}, "pageSize": {"10"}})
	if err != nil || logs["total"] != int64(1) {
		t.Fatal(logs, err)
	}
	logs, err = s.Audit(url.Values{"q": {"_none_"}})
	if err != nil || logs["total"] != int64(0) {
		t.Fatal(logs, err)
	}
}

func TestMasterKeyAndCiphertext(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadMasterKey(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadMasterKey(dir, "")
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal("master key changed", err)
	}
	fixed := make([]byte, 32)
	fromEnv, err := LoadMasterKey(dir, base64.StdEncoding.EncodeToString(fixed))
	if err != nil || !bytes.Equal(fixed, fromEnv) {
		t.Fatal("MASTER_KEY precedence", err)
	}
	sealed, err := Encrypt(fixed, "")
	if err != nil {
		t.Fatal(err)
	}
	clear, err := Decrypt(fixed, sealed)
	if err != nil || clear != "" {
		t.Fatal("empty authenticated ciphertext failed", err)
	}
	if _, err = Decrypt(first, sealed); err == nil {
		t.Fatal("wrong key accepted")
	}
	if _, err = LoadMasterKey(dir, "abc"); err == nil {
		t.Fatal("invalid key accepted")
	}
}

func TestMasterKeyBase64Formats(t *testing.T) {
	key := bytes.Repeat([]byte{0xfb, 0xff}, 16)
	for name, encoding := range map[string]*base64.Encoding{
		"standard": base64.StdEncoding, "standard-unpadded": base64.RawStdEncoding,
		"url": base64.URLEncoding, "url-unpadded": base64.RawURLEncoding,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			value := encoding.EncodeToString(key)
			got, err := LoadMasterKey(dir, value)
			if err != nil || !bytes.Equal(got, key) {
				t.Fatal("environment key did not decode", err)
			}
			if err := os.WriteFile(filepath.Join(dir, "master.key"), []byte(value+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			got, err = LoadMasterKey(dir, "")
			if err != nil || !bytes.Equal(got, key) {
				t.Fatal("key file did not decode", err)
			}
		})
	}
}

func TestMissingOrMismatchedMasterKeyPreservesLegacyDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp-shell.db")
	keyFile := filepath.Join(dir, "master.key")
	key := bytes.Repeat([]byte{0x61}, 32)
	wrong := bytes.Repeat([]byte{0x35}, 32)
	payload, err := Encrypt(key, "fixture credential")
	if err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = old.Exec(firstMigration + ";CREATE TABLE schema_version(version INTEGER NOT NULL); INSERT INTO schema_version VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	if _, err = old.Exec("INSERT INTO servers(name,host,username,auth_type,sudo_password_enc,created_at,updated_at) VALUES('fixture','example.invalid','user','password',?,1,1)", payload); err != nil {
		t.Fatal(err)
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = LoadMasterKey(dir, ""); err == nil || !strings.Contains(err.Error(), "no master.key") {
		t.Fatal("missing key accepted or unexplained", err)
	}
	if _, err = os.Stat(keyFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("new key created for existing database", err)
	}
	wrongFile := base64.StdEncoding.EncodeToString(wrong)
	if err = os.WriteFile(keyFile, []byte(wrongFile), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadMasterKey(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if opened, err := Open(path, loaded); err == nil {
		opened.Close()
		t.Fatal("mismatched key accepted")
	} else if !strings.Contains(err.Error(), "MASTER_KEY") || strings.Contains(err.Error(), payload) || strings.Contains(err.Error(), "fixture credential") {
		t.Fatal("expected a diagnostic without stored data", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("stored database changed during failed startup", err)
	}
	preserved, err := os.ReadFile(keyFile)
	if err != nil || string(preserved) != wrongFile {
		t.Fatal("supplied key file changed", err)
	}
	db, err := Open(path, key)
	if err != nil {
		t.Fatal("valid key did not reopen the original database", err)
	}
	defer db.Close()
	var version int
	if err = db.DB.QueryRow("SELECT version FROM schema_version").Scan(&version); err != nil || version != 5 {
		t.Fatal("verified database did not migrate", version, err)
	}
	rec, err := db.ServerByName("fixture")
	if err != nil || rec["sudoPassword"] != "fixture credential" || rec["environmentId"] != nil {
		t.Fatal("original encrypted credential unavailable", err)
	}
}
