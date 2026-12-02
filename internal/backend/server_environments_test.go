package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"mcp-for-shell/internal/store"
)

type serverEnvironmentFixture struct {
	ctx context.Context
	db  *store.Store
	b   *Backend
}

func newServerEnvironmentFixture(t *testing.T) *serverEnvironmentFixture {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "fixture.db"), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	b := New(ctx, db, "http://localhost", 1<<20)
	t.Cleanup(b.Close)
	return &serverEnvironmentFixture{ctx, db, b}
}

// Use the real registered tools, schemas and token checks without opening SSH.
func (f *serverEnvironmentFixture) client(t *testing.T, servers, tools []string) *mcp.ClientSession {
	t.Helper()
	issued, err := f.db.CreateToken(t.Name(), servers, tools)
	if err != nil {
		t.Fatal(err)
	}
	token := issued["record"].(map[string]any)
	endpoint := f.b.endpoint(token, "fixture")
	ct, st := mcp.NewInMemoryTransports()
	ss, err := endpoint.server.Connect(f.ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "environment-tests", Version: "1"}, nil)
	cs, err := client.Connect(f.ctx, ct, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func (f *serverEnvironmentFixture) call(cs *mcp.ClientSession, tool string, args record) (record, error) {
	result, err := cs.CallTool(f.ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return nil, err
	}
	var text strings.Builder
	for _, content := range result.Content {
		if c, ok := content.(*mcp.TextContent); ok {
			text.WriteString(c.Text)
		}
	}
	if result.IsError {
		return nil, errors.New(text.String())
	}
	var row record
	err = json.Unmarshal([]byte(text.String()), &row)
	return row, err
}

func (f *serverEnvironmentFixture) mustCall(t *testing.T, cs *mcp.ClientSession, tool string, args record) record {
	t.Helper()
	row, err := f.call(cs, tool, args)
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return row
}

func serverEnvironmentInput(name string) record {
	return record{"name": name, "host": "192.0.2.1", "username": "fixture", "auth_type": "password"}
}

func assertPublicEnvironmentServer(t *testing.T, row record, environment any) {
	t.Helper()
	if row["environment"] != environment {
		t.Fatalf("environment = %v, want %v", row["environment"], environment)
	}
	for _, name := range []string{"secret", "passphrase", "sudoPassword", "sudo_password", "secret_enc", "passphrase_enc", "sudo_password_enc"} {
		if _, exists := row[name]; exists {
			t.Errorf("response exposed credential field %s", name)
		}
	}
	for _, name := range []string{"hasSecret", "hasPassphrase", "hasSudoPassword"} {
		if row[name] != true {
			t.Errorf("%s = %v, want true", name, row[name])
		}
	}
}

func TestMCPServerEnvironmentLifecycle(t *testing.T) {
	f := newServerEnvironmentFixture(t)
	staging, err := f.db.CreateEnvironment("Staging")
	if err != nil {
		t.Fatal(err)
	}
	cs := f.client(t, nil, []string{"manage_servers"})
	tools, err := cs.ListTools(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"add_server", "update_server"} {
		found := false
		for _, tool := range tools.Tools {
			if tool.Name == name {
				data, _ := json.Marshal(tool.InputSchema)
				var schema struct {
					Properties map[string]json.RawMessage
					Required   []string
				}
				if err := json.Unmarshal(data, &schema); err != nil {
					t.Fatal(err)
				}
				found = schema.Properties["environment"] != nil
				for _, required := range schema.Required {
					if required == "environment" {
						t.Errorf("%s requires optional environment", name)
					}
				}
			}
		}
		if !found {
			t.Errorf("%s does not advertise environment", name)
		}
	}
	input := serverEnvironmentInput("managed")
	input["environment"] = " \tstaging\n"
	input["tags"] = []string{"api", "canary"}
	input["secret"], input["passphrase"], input["sudo_password"] = "fixture-secret", "fixture-passphrase", "fixture-sudo"
	added := f.mustCall(t, cs, "add_server", input)
	assertPublicEnvironmentServer(t, added, "Staging")
	if added["environmentId"] != float64(staging["id"].(int64)) || !reflect.DeepEqual(added["tags"], []any{"api", "canary"}) {
		t.Fatal("creation lost environment membership or tags")
	}
	id := int64(added["id"].(float64))
	// A fixed revision makes this sensitive to an unintended UpdateServer call,
	// without relying on sleeps or millisecond timing.
	if _, err := f.db.DB.Exec("UPDATE servers SET updated_at=123 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	jobCtx, cancelJob := context.WithCancel(f.ctx)
	t.Cleanup(cancelJob)
	f.b.tasks["active-fixture"] = &task{server: id, cancel: cancelJob}
	moved := f.mustCall(t, cs, "update_server", record{"name": "managed", "environment": "测试环境"})
	assertPublicEnvironmentServer(t, moved, "测试环境")
	if moved["updatedAt"] != float64(123) || jobCtx.Err() != nil {
		t.Fatal("environment-only move invalidated the connection revision or active task")
	}
	kept := f.mustCall(t, cs, "update_server", record{"name": "managed", "description": "retained membership"})
	assertPublicEnvironmentServer(t, kept, "测试环境")
	if kept["description"] != "retained membership" {
		t.Fatal("ordinary metadata update was lost")
	}
	combined := f.mustCall(t, cs, "update_server", record{"name": "managed", "environment": "Staging", "tags": []string{"updated"}})
	assertPublicEnvironmentServer(t, combined, "Staging")
	if !reflect.DeepEqual(combined["tags"], []any{"updated"}) {
		t.Fatal("combined metadata and environment update lost tags")
	}
	for _, clear := range []any{nil, "未分组"} {
		f.mustCall(t, cs, "update_server", record{"name": "managed", "environment": "Staging"})
		cleared := f.mustCall(t, cs, "update_server", record{"name": "managed", "environment": clear})
		assertPublicEnvironmentServer(t, cleared, nil)
		if cleared["environmentId"] != nil {
			t.Fatal("clearing environment retained its id")
		}
	}
	for i, value := range []any{"omitted", nil, "未分组"} {
		args := serverEnvironmentInput(fmt.Sprintf("ungrouped-%d", i))
		if i != 0 {
			args["environment"] = value
		}
		row := f.mustCall(t, cs, "add_server", args)
		if row["environment"] != nil || row["environmentId"] != nil {
			t.Errorf("ungrouped create %d assigned an environment", i)
		}
	}
}

func TestMCPInvalidEnvironmentDoesNotPartiallyWrite(t *testing.T) {
	f := newServerEnvironmentFixture(t)
	cs := f.client(t, nil, []string{"manage_servers"})
	input := serverEnvironmentInput("existing")
	input["environment"], input["description"] = "生产环境", "original"
	f.mustCall(t, cs, "add_server", input)
	beforeServers, err := f.db.ListServers()
	if err != nil {
		t.Fatal(err)
	}
	beforeEnvironments, err := f.db.ListEnvironments(true)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		value any
	}{{"empty", ""}, {"whitespace", " \t\n"}, {"multiline", "Test\nEnvironment"}, {"too-long", strings.Repeat("环", 65)}, {"wrong-type", 42}} {
		t.Run(tc.name, func(t *testing.T) {
			add := serverEnvironmentInput("invalid-" + tc.name)
			add["environment"] = tc.value
			update := record{"name": "existing", "environment": tc.value, "new_name": "renamed", "description": "must not persist"}
			for tool, args := range map[string]record{"add_server": add, "update_server": update} {
				if _, err := f.call(cs, tool, args); err == nil {
					t.Errorf("%s accepted invalid environment", tool)
				}
			}
			servers, err := f.db.ListServers()
			if err != nil || !reflect.DeepEqual(servers, beforeServers) {
				t.Fatalf("failed operation changed servers: %v", err)
			}
			environments, err := f.db.ListEnvironments(true)
			if err != nil || !reflect.DeepEqual(environments, beforeEnvironments) {
				t.Fatalf("failed operation created or changed environments: %v", err)
			}
		})
	}
}

func TestMCPServerEnvironmentChangesRespectTokenScopes(t *testing.T) {
	f := newServerEnvironmentFixture(t)
	admin := f.client(t, nil, []string{"manage_servers"})
	for _, name := range []string{"allowed", "hidden"} {
		args := serverEnvironmentInput(name)
		args["environment"] = "生产环境"
		f.mustCall(t, admin, "add_server", args)
	}
	scoped := f.client(t, []string{"allowed"}, []string{"manage_servers"})
	moved := f.mustCall(t, scoped, "update_server", record{"name": "allowed", "environment": "测试环境"})
	if moved["environment"] != "测试环境" {
		t.Fatal("scoped token could not move its authorized server")
	}
	before, err := f.db.ListServers()
	if err != nil {
		t.Fatal(err)
	}
	outside := serverEnvironmentInput("outside")
	outside["environment"] = "测试环境"
	for _, tc := range []struct {
		tool string
		args record
	}{
		{"add_server", outside},
		{"update_server", record{"name": "hidden", "environment": "测试环境"}},
		{"update_server", record{"name": "allowed", "new_name": "outside", "environment": "生产环境"}},
	} {
		if _, err := f.call(scoped, tc.tool, tc.args); err == nil || !strings.Contains(err.Error(), "无权") {
			t.Errorf("%s did not enforce server scope: %v", tc.tool, err)
		}
	}
	withoutManage := f.client(t, nil, nil)
	for _, tool := range []string{"add_server", "update_server"} {
		if _, err := f.call(withoutManage, tool, outside); err == nil {
			t.Errorf("default token can call explicit management tool %s", tool)
		}
	}
	after, err := f.db.ListServers()
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("denied operation changed server inventory: %v", err)
	}
}
