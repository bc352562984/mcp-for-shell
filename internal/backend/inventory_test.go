package backend

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func inventoryItems(t *testing.T, page record) []record {
	t.Helper()
	rows, ok := page["items"].([]any)
	if !ok {
		t.Fatalf("missing items array: %v", page)
	}
	items := make([]record, len(rows))
	for i, value := range rows {
		items[i] = value.(map[string]any)
	}
	return items
}

func seedInventory(t *testing.T, f *serverEnvironmentFixture, name string, extra record) record {
	t.Helper()
	input := record{"name": name, "host": "192.0.2.1", "username": "fixture", "authType": "password"}
	for k, v := range extra {
		input[k] = v
	}
	row, err := f.db.CreateServer(input)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func TestMCPInventoryUsesAuthorizedEnabledCountsAndPublicDetails(t *testing.T) {
	f := newServerEnvironmentFixture(t)
	tags := []string{}
	for i := range 15 {
		tags = append(tags, fmt.Sprintf("tag-%d", i))
	}
	tags[0] = strings.Repeat("很长的标签", 30)
	longDescription := strings.Repeat("完整说明", 60)
	allowed := seedInventory(t, f, "allowed", record{"environment": "生产环境", "tags": tags, "description": longDescription, "secret": "private-password", "passphrase": "private-passphrase", "sudoPassword": "private-sudo"})
	seedInventory(t, f, "hidden", record{"environment": "生产环境"})
	seedInventory(t, f, "disabled", record{"environment": "生产环境", "enabled": false})
	seedInventory(t, f, "development", record{"environment": "开发环境"})
	seedInventory(t, f, "ungrouped", nil)
	if _, err := f.db.CreateEnvironment("空环境"); err != nil {
		t.Fatal(err)
	}
	// Discovery must not decrypt credentials. Deliberately invalid ciphertext
	// catches accidental use of the executor's private ServerByName method.
	if _, err := f.db.DB.Exec("UPDATE servers SET secret_enc='invalid-ciphertext' WHERE id=?", allowed["id"]); err != nil {
		t.Fatal(err)
	}
	cs := f.client(t, []string{"allowed", "disabled", "development"}, []string{})
	environments := f.mustCall(t, cs, "list_environments", record{})
	counts := map[string]float64{}
	for _, item := range inventoryItems(t, environments) {
		counts[str(item, "name")] = item["server_count"].(float64)
		if len(item) != 4 {
			t.Fatalf("environment summary contains unexpected fields: %v", item)
		}
	}
	if !reflect.DeepEqual(counts, map[string]float64{"生产环境": 1, "开发环境": 1}) {
		t.Fatalf("environment counts leak hidden or disabled servers: %v", counts)
	}
	page := f.mustCall(t, cs, "list_servers", record{"environment": "生产环境"})
	items := inventoryItems(t, page)
	if len(items) != 1 || items[0]["name"] != "allowed" || page["total"] != float64(1) || items[0]["details_truncated"] != true {
		t.Fatalf("incorrect brief server list: %v", page)
	}
	if len(items[0]["tags"].([]any)) != 12 || len([]rune(str(items[0], "description"))) > 161 {
		t.Fatal("brief entry was not bounded")
	}
	if len([]rune(items[0]["tags"].([]any)[0].(string))) > 65 {
		t.Fatal("long legacy tag made the brief listing unbounded")
	}
	if _, exists := items[0]["address"]; exists {
		t.Fatal("brief listing contains connection details")
	}
	detail := f.mustCall(t, cs, "get_server", record{"name": "allowed"})
	if detail["address"] != "fixture@192.0.2.1:22" || detail["description"] != longDescription || len(detail["tags"].([]any)) != 15 || detail["environment_id"] != float64(allowed["environmentId"].(int64)) {
		t.Fatalf("detail did not include complete public configuration: %v", detail)
	}
	for _, key := range []string{"secret", "passphrase", "sudoPassword", "sudo_password", "secret_enc"} {
		if _, exists := detail[key]; exists {
			t.Errorf("discovery exposed credential field %s", key)
		}
	}
	for _, name := range []string{"hidden", "disabled", "absent"} {
		if _, err := f.call(cs, "get_server", record{"name": name}); err == nil {
			t.Errorf("get_server accepted %s", name)
		}
	}
	tools, err := cs.ListTools(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var toolNames []string
	for _, tool := range tools.Tools {
		toolNames = append(toolNames, tool.Name)
	}
	for _, name := range []string{"list_environments", "list_servers", "get_server"} {
		if !slices.Contains(toolNames, name) {
			t.Errorf("discovery tool %s missing with empty tool scope", name)
		}
	}
	for _, name := range []string{"create_environment", "update_environment", "delete_environment", "add_server"} {
		if slices.Contains(toolNames, name) {
			t.Errorf("unexpected management tool %s", name)
		}
	}
}

func TestMCPInventoryPaginationSearchAndEmptyScope(t *testing.T) {
	f := newServerEnvironmentFixture(t)
	for i := range 5 {
		seedInventory(t, f, fmt.Sprintf("worker-%d", i), record{"description": "service", "tags": []string{"api"}})
	}
	seedInventory(t, f, "other", record{"description": "100% complete", "tags": []string{"other"}})
	cs := f.client(t, nil, []string{})
	first := f.mustCall(t, cs, "list_servers", record{"environment_id": 0, "tag": "api", "page_size": 2})
	second := f.mustCall(t, cs, "list_servers", record{"environment": "未分组", "tag": "api", "page_size": 2, "page": 2})
	if first["total"] != float64(5) || first["has_more"] != true || first["next_page"] != float64(2) || inventoryItems(t, first)[0]["name"] != "worker-0" || inventoryItems(t, second)[0]["name"] != "worker-2" {
		t.Fatalf("incorrect pages: %v / %v", first, second)
	}
	end := f.mustCall(t, cs, "list_servers", record{"environment_id": 0, "tag": "api", "page_size": 2, "page": 3})
	if len(inventoryItems(t, end)) != 1 || end["has_more"] != false || end["next_page"] != nil {
		t.Fatalf("incorrect terminal page: %v", end)
	}
	for query, expected := range map[string]float64{"worker-3": 1, "192.0.2.1": 6, "%": 1, "no-match": 0} {
		page := f.mustCall(t, cs, "list_servers", record{"environment_id": 0, "query": query})
		if page["total"] != expected {
			t.Errorf("query %q returned total %v, expected %v", query, page["total"], expected)
		}
	}
	if _, err := f.call(cs, "list_servers", record{}); err == nil || !strings.Contains(err.Error(), "list_environments") {
		t.Fatalf("missing environment did not guide discovery: %v", err)
	}
	for _, args := range []record{
		{"environment_id": 0, "page": 0}, {"environment_id": 0, "page_size": 101},
		{"environment_id": -1}, {"environment_id": 1.5}, {"environment": ""},
		{"environment_id": 0, "environment": "生产环境"}, {"environment": "不存在的查询环境"},
	} {
		if _, err := f.call(cs, "list_servers", args); err == nil {
			t.Errorf("accepted invalid inventory arguments %v", args)
		}
	}
	empty := f.client(t, []string{}, []string{})
	for tool, args := range map[string]record{"list_environments": {}, "list_servers": {"environment_id": 0}} {
		page := f.mustCall(t, empty, tool, args)
		if page["total"] != float64(0) || len(inventoryItems(t, page)) != 0 {
			t.Errorf("empty scope expanded privileges through %s: %v", tool, page)
		}
	}
	if _, err := f.call(empty, "get_server", record{"name": "worker-0"}); err == nil {
		t.Fatal("empty scope can query a server")
	}
}

func TestMCPAutomaticEnvironmentCreationIsAtomic(t *testing.T) {
	f := newServerEnvironmentFixture(t)
	cs := f.client(t, nil, []string{"manage_servers"})
	add := serverEnvironmentInput("new-worker")
	add["environment"] = " 预发布环境 "
	created := f.mustCall(t, cs, "add_server", add)
	if created["environment_created"] != true || created["environment"] != "预发布环境" {
		t.Fatalf("missing environment was not created: %v", created)
	}
	add["name"] = "another-worker"
	reused := f.mustCall(t, cs, "add_server", add)
	if reused["environment_created"] != false || reused["environmentId"] != created["environmentId"] {
		t.Fatalf("existing environment was not reused: %v", reused)
	}
	moved := f.mustCall(t, cs, "update_server", record{"name": "new-worker", "environment": "验收环境"})
	if moved["environment_created"] != true || moved["environment"] != "验收环境" {
		t.Fatalf("update did not create destination environment: %v", moved)
	}
	before, err := f.db.ListEnvironments(true)
	if err != nil {
		t.Fatal(err)
	}
	add["environment"] = "失败不能残留"
	for tool, args := range map[string]record{
		"add_server":    add,
		"update_server": {"name": "new-worker", "new_name": "another-worker", "environment": "失败不能残留"},
	} {
		if _, err := f.call(cs, tool, args); err == nil {
			t.Errorf("%s unexpectedly succeeded with duplicate name", tool)
		}
	}
	if _, err := f.call(cs, "update_server", record{"name": "absent", "environment": "不存在的目标"}); err == nil {
		t.Fatal("update accepted absent server")
	}
	scoped := f.client(t, []string{}, []string{"manage_servers"})
	if _, err := f.call(scoped, "update_server", record{"name": "new-worker", "environment": "禁止创建"}); err == nil {
		t.Fatal("out-of-scope update accepted")
	}
	after, err := f.db.ListEnvironments(true)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("failed or unauthorized save left an environment: %v", err)
	}
	current, err := f.db.PublicServerByName("new-worker")
	if err != nil || current["environment"] != "验收环境" {
		t.Fatalf("failed rename partially moved server: %v, %v", current, err)
	}
}

func TestBatchSelectionRequiresEnvironmentAndBoundsTargets(t *testing.T) {
	f := newServerEnvironmentFixture(t)
	p := seedInventory(t, f, "production", record{"environment": "生产环境", "tags": []string{"api"}})
	seedInventory(t, f, "testing", record{"environment": "测试环境", "tags": []string{"api"}})
	seedInventory(t, f, "unlabeled", record{"environment": "生产环境"})
	token := record{"serverScope": nil}
	args := record{"tag": "api", "environment_id": float64(p["environmentId"].(int64))}
	selected, err := f.b.batchServers(token, args)
	if err != nil || len(selected) != 1 || selected[0]["name"] != "production" {
		t.Fatalf("tag selection crossed environments: %v / %v", selected, err)
	}
	selected, err = f.b.batchServers(token, record{"servers": []string{"production", "production", "unlabeled"}, "tag": "api"})
	if err != nil || len(selected) != 1 || selected[0]["name"] != "production" {
		t.Fatalf("names and tags did not intersect/deduplicate: %v / %v", selected, err)
	}
	for _, args := range []record{
		{"tag": "api"},
		{"servers": []string{"production", "testing"}, "environment": "生产环境"},
		{"servers": []string{"production", "absent"}},
	} {
		if _, err := f.b.batchServers(token, args); err == nil {
			t.Errorf("accepted invalid batch targets: %v", args)
		}
	}
	if _, err := f.b.batchServers(record{"serverScope": []string{}}, record{"servers": []string{"production"}}); err == nil {
		t.Fatal("batch ignored empty scope")
	}
	for i := range 101 {
		seedInventory(t, f, fmt.Sprintf("many-%03d", i), record{"tags": []string{"many"}})
	}
	if _, err := f.b.batchServers(token, record{"tag": "many", "environment_id": float64(0)}); err == nil || !strings.Contains(err.Error(), "101") {
		t.Fatalf("large target set was not rejected before execution: %v", err)
	}
	cs := f.client(t, nil, []string{"exec_batch"})
	if _, err := f.call(cs, "exec_batch", record{"tag": "api", "command": "true"}); err == nil {
		t.Fatal("MCP contract accepts tag-only batch without environment")
	}
}
