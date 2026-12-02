package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func inventoryStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "inventory.sqlite"), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func inventoryServer(t *testing.T, s *Store, name string, input map[string]any) map[string]any {
	t.Helper()
	data := map[string]any{"name": name, "host": "192.0.2.10", "username": "ops"}
	for key, value := range input {
		data[key] = value
	}
	row, err := s.CreateServer(data)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func inventoryRows(t *testing.T, result map[string]any, err error, total int64) []map[string]any {
	t.Helper()
	if err != nil || result["total"] != total {
		t.Fatalf("query total = %v, want %d, err=%v", result, total, err)
	}
	return result["rows"].([]map[string]any)
}

func TestInventoryPaginationFiltersAndScopedCounts(t *testing.T) {
	s := inventoryStore(t)
	prod, err := s.EnvironmentID("生产环境")
	if err != nil {
		t.Fatal(err)
	}
	stage, err := s.CreateEnvironmentWithDescription("Staging", "自动化验收环境")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 45 {
		tag := "docker"
		if i%2 != 0 {
			tag = "db"
		}
		input := map[string]any{"environmentId": prod, "tags": []string{tag}, "enabled": i != 10}
		switch i {
		case 0:
			input["description"] = "compute 100%_safe"
		case 4:
			input["username"] = "root"
		case 7:
			input["readonly"] = true
		case 9:
			input["defaultSudo"] = true
		}
		row := inventoryServer(t, s, fmt.Sprintf("prod-%03d", i), input)
		if i == 1 {
			fp := "SHA256:fixture"
			if err := s.SetFingerprint(row["id"].(int64), &fp); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := range 3 {
		inventoryServer(t, s, fmt.Sprintf("stage-%03d", i), map[string]any{"environmentId": stage["id"], "tags": []string{"docker"}})
	}
	inventoryServer(t, s, "unassigned-on", nil)
	inventoryServer(t, s, "unassigned-off", map[string]any{"enabled": false})

	query := func(q ServerQuery, total int64) []map[string]any {
		t.Helper()
		result, err := s.QueryServers(q)
		return inventoryRows(t, result, err, total)
	}
	first := query(ServerQuery{EnvironmentID: &prod, EnabledOnly: true, PageSize: 7}, 44)
	if len(first) != 7 || first[0]["name"] != "prod-000" || first[6]["name"] != "prod-006" {
		t.Fatal("unexpected first page", first)
	}
	second := query(ServerQuery{EnvironmentID: &prod, EnabledOnly: true, PageSize: 7, Page: 2}, 44)
	if len(second) != 7 || second[0]["name"] != "prod-007" || second[6]["name"] != "prod-014" {
		t.Fatal("unexpected second page", second)
	}
	query(ServerQuery{EnvironmentID: &prod, EnabledOnly: true, Tag: "docker"}, 22)
	query(ServerQuery{EnvironmentID: &prod, Query: "%_"}, 1)
	query(ServerQuery{EnvironmentID: &prod, Query: "COMPUTE"}, 1)
	query(ServerQuery{EnvironmentID: &prod, Query: "ops@192.0.2.10:22"}, 44)
	query(ServerQuery{EnvironmentID: &prod, Query: "' OR 1=1 --"}, 0)
	query(ServerQuery{EnvironmentID: &prod, Tag: "dock"}, 0)
	query(ServerQuery{EnvironmentID: &prod, Status: "disabled"}, 1)
	query(ServerQuery{EnvironmentID: &prod, Status: "trusted"}, 1)
	query(ServerQuery{EnvironmentID: &prod, Status: "pending"}, 44)
	query(ServerQuery{EnvironmentID: &prod, Access: "readonly"}, 1)
	query(ServerQuery{EnvironmentID: &prod, Access: "sudo"}, 1)
	query(ServerQuery{EnvironmentID: &prod, Access: "root"}, 1)
	zero := int64(0)
	query(ServerQuery{EnvironmentID: &zero}, 2)
	query(ServerQuery{Scope: []string{}}, 0)
	scoped := query(ServerQuery{EnvironmentID: &prod, Scope: []string{"prod-040", "prod-044"}, PageSize: 1}, 2)
	if len(scoped) != 1 || scoped[0]["name"] != "prod-040" {
		t.Fatal("scope was not applied before paging", scoped)
	}

	scope := []string{"prod-000", "prod-010", "prod-044", "stage-000", "missing"}
	result, err := s.QueryEnvironments(EnvironmentQuery{Scope: scope, EnabledOnly: true, IncludeUngrouped: true})
	rows := inventoryRows(t, result, err, 2)
	if len(rows) != 2 || rows[0]["name"] != "生产环境" || rows[0]["serverCount"] != int64(2) || rows[1]["serverCount"] != int64(1) {
		t.Fatal("environment counts expose inaccessible or disabled servers", rows)
	}
	for _, row := range rows {
		if row["serverCount"] != row["enabledCount"] {
			t.Fatal("MCP enabled counts do not match", row)
		}
	}
	result, err = s.QueryEnvironments(EnvironmentQuery{Scope: []string{}, IncludeUngrouped: true})
	inventoryRows(t, result, err, 0)
	result, err = s.QueryEnvironments(EnvironmentQuery{IncludeUngrouped: true})
	rows = inventoryRows(t, result, err, 4)
	if rows[0]["serverCount"] != int64(45) || rows[0]["enabledCount"] != int64(44) || rows[0]["pendingFingerprintCount"] != int64(44) {
		t.Fatal("admin summary counts changed", rows[0])
	}
	result, err = s.QueryEnvironments(EnvironmentQuery{Query: "自动化", IncludeUngrouped: true})
	rows = inventoryRows(t, result, err, 1)
	if rows[0]["id"] != stage["id"] {
		t.Fatal("description search did not find the environment")
	}
	names, err := s.ServerNames(ServerQuery{EnvironmentID: &prod, Scope: scope, EnabledOnly: true})
	if err != nil || !reflect.DeepEqual(names, []string{"prod-000", "prod-044"}) {
		t.Fatal("names snapshot ignored scope or filters", names, err)
	}
	ungrouped, err := s.EnvironmentSummary(0)
	if err != nil || ungrouped["serverCount"] != int64(2) {
		t.Fatal("missing ungrouped summary", ungrouped, err)
	}
}

func TestInventoryBoundsOrderingAndLargeDirectory(t *testing.T) {
	s := inventoryStore(t)
	tx, err := s.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare("INSERT INTO servers(name,host,username,auth_type,environment_id,created_at,updated_at) VALUES (?,'192.0.2.1','ops','key',1,1,1)")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 10000 {
		if _, err = stmt.Exec(fmt.Sprintf("host-%05d", i)); err != nil {
			t.Fatal(err)
		}
	}
	stmt.Close()
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	id := int64(1)
	result, err := s.QueryServers(ServerQuery{EnvironmentID: &id, Page: 100, PageSize: 100})
	rows := inventoryRows(t, result, err, 10000)
	if len(rows) != 100 || rows[0]["name"] != "host-09900" || rows[99]["name"] != "host-09999" {
		t.Fatal("large directory page is incorrect")
	}
	result, err = s.QueryServers(ServerQuery{EnvironmentID: &id, Page: 101, PageSize: 100})
	if rows = inventoryRows(t, result, err, 10000); len(rows) != 0 {
		t.Fatal("out of range page is not empty")
	}
	for _, q := range []ServerQuery{{Page: -1}, {PageSize: 101}, {PageSize: -1}, {Page: int(^uint(0) >> 1), PageSize: 100}, {Status: "bad"}, {Access: "bad"}} {
		if _, err := s.QueryServers(q); !errors.Is(err, ErrInvalidInventoryQuery) {
			t.Fatal("invalid query accepted", q, err)
		}
	}
	missing := int64(9999)
	if _, err := s.QueryServers(ServerQuery{EnvironmentID: &missing}); !errors.Is(err, ErrEnvironmentMissing) {
		t.Fatal("missing environment was not rejected", err)
	}
	if _, err := s.EnvironmentSummary(missing); !errors.Is(err, ErrEnvironmentMissing) {
		t.Fatal("missing environment summary was not rejected", err)
	}
	if err := s.ReorderEnvironments([]int64{1, 2, 0}, []int64{0, 2, 1}); err != nil {
		t.Fatal(err)
	}
	result, err = s.QueryEnvironments(EnvironmentQuery{IncludeUngrouped: true, Page: 2, PageSize: 1})
	rows = inventoryRows(t, result, err, 3)
	if len(rows) != 1 || rows[0]["id"] != int64(2) {
		t.Fatal("environment paging did not preserve order", rows)
	}
}

func TestImplicitEnvironmentCreationIsAtomic(t *testing.T) {
	s := inventoryStore(t)
	row := inventoryServer(t, s, "test-server", map[string]any{"environment": "  Integration  ", "secret": "password-canary", "passphrase": "passphrase-canary", "sudoPassword": "sudo-canary"})
	if row["environment"] != "Integration" || row["environment_created"] != true {
		t.Fatal("environment was not created and normalized", row)
	}
	id := row["id"].(int64)
	environmentID := row["environmentId"]
	row2 := inventoryServer(t, s, "other-server", map[string]any{"environment": "integration"})
	if row2["environment_created"] != false || row2["environmentId"] != environmentID {
		t.Fatal("case-insensitive existing environment was not reused", row2)
	}
	public, err := s.PublicServerByName("test-server")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(public)
	if err != nil || strings.Contains(string(encoded), "-canary") {
		t.Fatal("public detail exposed credentials", err)
	}
	for _, key := range []string{"secret", "passphrase", "sudoPassword", "secret_enc", "passphrase_enc", "sudo_password_enc"} {
		if _, exists := public[key]; exists {
			t.Fatalf("public detail has credential field %s", key)
		}
	}
	if public["hasSecret"] != true || public["hasPassphrase"] != true || public["hasSudoPassword"] != true {
		t.Fatal("public saved-credential flags missing")
	}
	if _, err := s.PublicServerByName("does-not-exist"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("missing public server returned unexpected result", err)
	}

	assertMissingEnvironment := func(name string) {
		t.Helper()
		if _, err := s.EnvironmentID(name); !errors.Is(err, ErrEnvironmentMissing) {
			t.Fatalf("failed mutation retained environment %q: %v", name, err)
		}
	}
	_, err = s.CreateServer(map[string]any{"name": "test-server", "host": "192.0.2.10", "username": "ops", "environment": "Duplicate rollback"})
	if !errors.Is(err, ErrConflict) {
		t.Fatal("expected duplicate server", err)
	}
	assertMissingEnvironment("Duplicate rollback")
	_, err = s.CreateServer(map[string]any{"name": "bad-server", "host": "192.0.2.10", "username": "ops", "authType": "unsupported", "environment": "Invalid rollback"})
	if err == nil {
		t.Fatal("invalid server accepted")
	}
	assertMissingEnvironment("Invalid rollback")
	_, err = s.UpdateServer(9999, map[string]any{"environment": "Missing rollback"})
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("missing server accepted", err)
	}
	assertMissingEnvironment("Missing rollback")
	_, err = s.UpdateServer(id, map[string]any{"name": "other-server", "environment": "Update rollback"})
	if !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate renamed server accepted", err)
	}
	assertMissingEnvironment("Update rollback")
	for _, value := range []any{"", "  ", "bad\nname", "bad\x00name", strings.Repeat("x", 65), strings.Repeat("😀", 33), 7, []string{"bad"}} {
		if _, err = s.UpdateServer(id, map[string]any{"environment": value}); !errors.Is(err, ErrInvalidEnvironmentName) {
			t.Fatal("invalid environment accepted", value, err)
		}
	}
	after, err := s.Server(id)
	if err != nil || after["environmentId"] != environmentID || after["name"] != "test-server" {
		t.Fatal("failed mutation changed server", after, err)
	}
}

func TestEnvironmentOnlyUpdatesPreserveConnectionRevision(t *testing.T) {
	s := inventoryStore(t)
	row := inventoryServer(t, s, "movable", map[string]any{"environment": "Source", "secret": "keep"})
	id := row["id"].(int64)
	if _, err := s.DB.Exec("UPDATE servers SET updated_at=123,host_fingerprint='SHA256:trusted' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	for _, input := range []map[string]any{
		{"environment": "Destination"}, {"environment": "Destination"},
		{"environment": nil}, {"environment": "未分组"}, {"environmentId": int64(1)},
	} {
		row, err := s.UpdateServer(id, input)
		if err != nil || row["updatedAt"] != int64(123) || row["hostFingerprint"] != "SHA256:trusted" || row["hasSecret"] != true {
			t.Fatal("metadata-only move changed connection configuration", row, err)
		}
	}
	if _, err := s.EnvironmentID("Source"); err != nil {
		t.Fatal("empty old environment was deleted")
	}
	row, err := s.UpdateServer(id, map[string]any{"description": "updated", "environment": "Destination"})
	if err != nil || row["description"] != "updated" || row["environment_created"] != false {
		t.Fatal("combined update failed", row, err)
	}
	row, err = s.UpdateServer(id, map[string]any{"description": "keep environment"})
	if err != nil || row["environment"] != "Destination" {
		t.Fatal("omitted environment did not preserve membership", row, err)
	}
}

func TestConcurrentImplicitCreationUsesOneEnvironment(t *testing.T) {
	s := inventoryStore(t)
	const callers = 20
	var wg sync.WaitGroup
	results := make(chan map[string]any, callers)
	errors := make(chan error, callers)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			row, err := s.CreateServer(map[string]any{"name": fmt.Sprintf("concurrent-%d", i), "host": "192.0.2.10", "username": "ops", "environment": "Shared"})
			if err != nil {
				errors <- err
				return
			}
			results <- row
		}()
	}
	wg.Wait()
	close(results)
	close(errors)
	for err := range errors {
		t.Fatal(err)
	}
	created := 0
	id, err := s.EnvironmentID("Shared")
	if err != nil {
		t.Fatal(err)
	}
	for row := range results {
		if row["environmentId"] != id {
			t.Fatal("concurrent creation used different environment", row)
		}
		if row["environment_created"] == true {
			created++
		}
	}
	summary, err := s.EnvironmentSummary(id)
	if err != nil || created != 1 || summary["serverCount"] != int64(callers) {
		t.Fatal("concurrent environment was not created exactly once", created, summary, err)
	}
}

func TestEnvironmentMigrationPreservesVersionFourInventory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "version-four.sqlite")
	key := make([]byte, 32)
	ciphertext, err := Encrypt(key, "original credential")
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(firstMigration + `
		CREATE TABLE schema_version(version INTEGER NOT NULL);
		INSERT INTO schema_version VALUES(4);
		ALTER TABLE api_tokens ADD COLUMN tool_scope TEXT;
		ALTER TABLE servers ADD COLUMN default_sudo INTEGER NOT NULL DEFAULT 0 CHECK(default_sudo IN (0,1));
		CREATE TABLE environments(id INTEGER PRIMARY KEY AUTOINCREMENT,name TEXT NOT NULL COLLATE NOCASE UNIQUE);
		ALTER TABLE servers ADD COLUMN environment_id INTEGER REFERENCES environments(id) ON DELETE SET NULL;
		CREATE INDEX servers_by_environment ON servers(environment_id);
		INSERT INTO environments(id,name) VALUES(7,'Legacy production'),(12,'Empty');
		INSERT INTO settings VALUES('environment_order','[12,0,7]');
		INSERT INTO api_tokens(name,token_hash,prefix,server_scope,created_at) VALUES('restricted','fixture','mcps_','["legacy-host"]',1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec("INSERT INTO servers(name,host,username,auth_type,secret_enc,host_fingerprint,environment_id,created_at,updated_at) VALUES('legacy-host','192.0.2.1','ops','password',?,'SHA256:old',7,1,123)", ciphertext)
	if err != nil {
		t.Fatal(err)
	}
	if err = legacy.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	result, err := s.QueryEnvironments(EnvironmentQuery{IncludeUngrouped: true})
	rows := inventoryRows(t, result, err, 3)
	if rows[0]["id"] != int64(12) || rows[1]["id"] != int64(0) || rows[2]["id"] != int64(7) || rows[2]["description"] != "" || rows[2]["serverCount"] != int64(1) {
		t.Fatal("migration changed environment IDs, order, or membership", rows)
	}
	if _, err = s.UpdateEnvironment(7, "Renamed production", "Primary deployment"); err != nil {
		t.Fatal(err)
	}
	env, err := s.RenameEnvironment(7, "Production")
	if err != nil || env["description"] != "Primary deployment" {
		t.Fatal("renaming discarded the environment description", env, err)
	}
	server, err := s.PublicServerByName("legacy-host")
	if err != nil || server["environmentId"] != int64(7) || server["environment"] != "Production" || server["updatedAt"] != int64(123) || server["hostFingerprint"] != "SHA256:old" {
		t.Fatal("migration or rename changed server identity or connection", server, err)
	}
	var stored string
	if err = s.DB.QueryRow("SELECT secret_enc FROM servers WHERE name='legacy-host'").Scan(&stored); err != nil || stored != ciphertext {
		t.Fatal("migration changed encrypted credentials", err)
	}
	token, err := s.Token(1)
	if err != nil || !reflect.DeepEqual(token["serverScope"], []string{"legacy-host"}) {
		t.Fatal("migration changed static server scope", token, err)
	}
	if err = s.DeleteEnvironment(7); err != nil {
		t.Fatal(err)
	}
	server, err = s.PublicServerByName("legacy-host")
	if err != nil || server["environmentId"] != nil || server["updatedAt"] != int64(123) || server["hasSecret"] != true {
		t.Fatal("deleting an environment did not preserve its server as ungrouped", server, err)
	}
}
