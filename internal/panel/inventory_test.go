package panel

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

type inventoryResponse struct {
	Rows     []map[string]any `json:"rows"`
	Total    int64            `json:"total"`
	Page     int              `json:"page"`
	PageSize int              `json:"pageSize"`
}

func (f *fixture) inventory(path string) inventoryResponse {
	f.t.Helper()
	w := f.request("GET", path, "", 200)
	var page inventoryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		f.t.Fatal(err)
	}
	if page.Rows == nil || page.Page < 1 || page.PageSize < 1 || page.PageSize > 100 {
		f.t.Fatalf("invalid inventory response: %s", w.Body.String())
	}
	return page
}

func TestInventoryAuthenticationValidationAndPagination(t *testing.T) {
	f := setup(t)
	for _, path := range []string{"/api/environments", "/api/environments/0", "/api/servers?environmentId=1", "/api/servers/1", "/api/servers/names?environmentId=1", "/api/tokens?summary=true", "/api/tokens/1", "/api/tokens/1/servers"} {
		f.request("GET", path, "", 401)
	}
	f.login()
	for _, path := range []string{
		"/api/servers", "/api/servers?allEnvironments=false", "/api/servers?allEnvironments=yes",
		"/api/servers?environmentId=1&allEnvironments=true", "/api/servers?environmentId=-1", "/api/servers?environmentId=1.5",
		"/api/servers?environmentId=1&environmentId=2", "/api/servers?environmentId=1&page=0", "/api/servers?environmentId=1&pageSize=101",
		"/api/servers?environmentId=1&status=unknown", "/api/servers?environmentId=1&access=unknown",
		"/api/environments?includeUngrouped=1", "/api/environments?page=x", "/api/environments?pageSize=0",
		"/api/servers/names?allEnvironments=true", "/api/tokens?summary=1",
	} {
		f.request("GET", path, "", 400)
	}
	for _, path := range []string{"/api/servers?environmentId=999", "/api/servers/names?environmentId=999", "/api/environments/999", "/api/servers/999"} {
		f.request("GET", path, "", 404)
	}
	for i := range 23 {
		tag := "worker"
		if i%2 == 0 {
			tag = "edge"
		}
		_, err := f.db.CreateServer(map[string]any{
			"name": fmt.Sprintf("prod-%02d", i), "host": "fixture.invalid", "username": "ops", "environmentId": int64(1),
			"enabled": i%2 == 0, "readonly": i == 0, "tags": []string{tag}, "secret": "private-fixture", "sudoPassword": "sudo-fixture",
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	f.request("POST", "/api/servers/1/trust", `{"fingerprint":"SHA256:abc"}`, 200)
	if _, err := f.db.CreateServer(map[string]any{"name": "ungrouped", "host": "fixture.invalid", "username": "root"}); err != nil {
		t.Fatal(err)
	}
	first := f.inventory("/api/servers?environmentId=1")
	if first.Total != 23 || first.Page != 1 || first.PageSize != 20 || len(first.Rows) != 20 || first.Rows[0]["name"] != "prod-00" {
		t.Fatalf("unexpected default page: %#v", first)
	}
	second := f.inventory("/api/servers?environmentId=1&page=2")
	if second.Total != 23 || len(second.Rows) != 3 || second.Rows[0]["name"] != "prod-20" {
		t.Fatalf("unexpected second page: %#v", second)
	}
	filtered := f.inventory("/api/servers?environmentId=1&tag=edge&status=enabled&access=readonly")
	if filtered.Total != 1 || len(filtered.Rows) != 1 || filtered.Rows[0]["name"] != "prod-00" {
		t.Fatalf("filters not applied before count/page: %#v", filtered)
	}
	if page := f.inventory("/api/servers?environmentId=1&query=prod-0&pageSize=3&page=2"); page.Total != 10 || len(page.Rows) != 3 || page.Rows[0]["name"] != "prod-03" {
		t.Fatalf("search did not precede paging: %#v", page)
	}
	if page := f.inventory("/api/servers?environmentId=0"); page.Total != 1 || page.Rows[0]["name"] != "ungrouped" {
		t.Fatalf("ungrouped query failed: %#v", page)
	}
	if page := f.inventory("/api/servers?allEnvironments=true"); page.Total != 24 || len(page.Rows) != 20 {
		t.Fatalf("explicit cross-environment browsing not bounded: %#v", page)
	}
	if page := f.inventory("/api/servers?environmentId=1&page=99"); page.Total != 23 || len(page.Rows) != 0 {
		t.Fatalf("page past the end should remain empty: %#v", page)
	}
	summary := f.request("GET", "/api/environments/1", "", 200)
	var env map[string]any
	if err := json.Unmarshal(summary.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env["serverCount"] != float64(23) || env["enabledCount"] != float64(12) || env["pendingFingerprintCount"] != float64(22) {
		t.Fatalf("wrong environment counts: %v", env)
	}
	if page := f.inventory("/api/environments?includeUngrouped=true&pageSize=1&page=2"); page.Total != 3 || len(page.Rows) != 1 {
		t.Fatalf("environment summary pagination failed: %#v", page)
	}
	for _, path := range []string{"/api/servers/1", "/api/servers?environmentId=1"} {
		body := f.request("GET", path, "", 200).Body.String()
		for _, secret := range []string{"private-fixture", "sudo-fixture", `"secret":`, `"secret_enc":`, `"passphrase":`, `"sudoPassword":`} {
			if strings.Contains(body, secret) {
				t.Fatalf("public response leaked credential %q", secret)
			}
		}
	}
	var snapshot struct {
		Names []string `json:"names"`
		Total int      `json:"total"`
	}
	w := f.request("GET", "/api/servers/names?environmentId=1&query=prod-0", "", 200)
	if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil || snapshot.Total != 10 || len(snapshot.Names) != 10 {
		t.Fatalf("explicit static selection failed: %s", w.Body.String())
	}
}

func TestEnvironmentDescriptionsRelativeOrderAndNamedServerCreation(t *testing.T) {
	f := setup(t)
	f.login()
	f.request("POST", "/api/environments", `{"name":" Test ","description":"用于集成测试"}`, 200)
	f.request("PUT", "/api/environments/3", `{"name":"Staging"}`, 200)
	w := f.request("GET", "/api/environments/3", "", 200)
	if !strings.Contains(w.Body.String(), `"description":"用于集成测试"`) {
		t.Fatal("rename discarded description", w.Body.String())
	}
	if page := f.inventory("/api/environments?query=集成测试"); page.Total != 1 || page.Rows[0]["name"] != "Staging" {
		t.Fatal("environment description not searchable", page)
	}
	f.request("POST", "/api/environments", `{"name":"invalid","description":`+fmt.Sprintf("%q", strings.Repeat("x", 501))+`}`, 400)
	f.request("PUT", "/api/environments/3", `{"name":"Staging","description":null}`, 400)
	f.request("PUT", "/api/environments/order", `{"id":3,"beforeId":1}`, 200)
	page := f.inventory("/api/environments?includeUngrouped=true")
	if page.Rows[0]["id"] != float64(3) {
		t.Fatal("relative before ordering failed", page.Rows)
	}
	f.request("PUT", "/api/environments/order", `{"id":3,"afterId":0}`, 200)
	page = f.inventory("/api/environments?includeUngrouped=true")
	if page.Rows[len(page.Rows)-1]["id"] != float64(3) {
		t.Fatal("relative after ordering failed", page.Rows)
	}
	for _, body := range []string{`{"id":1}`, `{"id":1,"beforeId":2,"afterId":0}`, `{"id":1,"beforeId":1}`, `{"id":null,"beforeId":1}`, `{"id":1,"beforeId":2,"ids":[1,2,0]}`} {
		f.request("PUT", "/api/environments/order", body, 400)
	}
	f.request("PUT", "/api/environments/order", `{"id":999,"beforeId":1}`, 404)
	body := `"name":"test-host","host":"fixture.invalid","username":"ops","authType":"password"`
	w = f.request("POST", "/api/servers", "{"+body+`,"environment":"新增测试环境"}`, 200)
	if !strings.Contains(w.Body.String(), `"environment":"新增测试环境"`) || !strings.Contains(w.Body.String(), `"environment_created":true`) {
		t.Fatal("named environment not created with server", w.Body.String())
	}
	f.request("PUT", "/api/servers/1", "{"+body+`,"environment":"迁移目标"}`, 200)
	if page := f.inventory("/api/environments?query=迁移目标"); page.Total != 1 || page.Rows[0]["serverCount"] != float64(1) {
		t.Fatal("server not moved into newly created environment", page)
	}
	f.request("PUT", "/api/servers/1", "{"+body+`,"environment":" 未分组 "}`, 200)
	if page := f.inventory("/api/servers?environmentId=0"); page.Total != 1 || page.Rows[0]["environmentId"] != nil {
		t.Fatal("named ungrouped target did not clear membership", page)
	}
	f.request("PUT", "/api/servers/1", "{"+body+`,"environment":"测试环境","environmentId":1}`, 400)
	f.request("POST", "/api/servers", "{"+body+`,"environment":"不得残留"}`, 409)
	if page := f.inventory("/api/environments?query=不得残留"); page.Total != 0 {
		t.Fatal("failed server creation left an empty environment", page)
	}
	f.request("GET", "/api/environments/0", "", 200)
	f.request("PUT", "/api/environments/0", `{"name":"不能编辑"}`, 400)
}

func TestTokenInventoryPreservesEmptyScopeAndHistoricalNames(t *testing.T) {
	f := setup(t)
	f.login()
	for _, name := range []string{"alpha", "beta", "gamma"} {
		if _, err := f.db.CreateServer(map[string]any{"name": name, "host": "fixture.invalid", "username": "ops", "environmentId": int64(1)}); err != nil {
			t.Fatal(err)
		}
	}
	w := f.request("POST", "/api/tokens", `{"name":"none","serverScope":[],"toolScope":[]}`, 200)
	var created struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	verified, err := f.db.VerifyToken(created.Token)
	if err != nil || verified["serverScope"] == nil || len(verified["serverScope"].([]string)) != 0 {
		t.Fatal("explicit empty scope became all servers", verified, err)
	}
	if page := f.inventory("/api/tokens/1/servers"); page.Total != 0 || len(page.Rows) != 0 {
		t.Fatal("empty scope preview exposed servers", page)
	}
	f.request("POST", "/api/tokens", `{"name":"all","serverScope":null}`, 200)
	f.request("POST", "/api/tokens", `{"name":"static","serverScope":["alpha","beta","removed","alpha"]}`, 200)
	page := f.inventory("/api/tokens/3/servers?pageSize=1&page=2")
	if page.Total != 3 || len(page.Rows) != 1 || page.Rows[0]["name"] != "beta" {
		t.Fatal("scope paging or distinct count failed", page)
	}
	page = f.inventory("/api/tokens/3/servers?missing=true")
	if page.Total != 1 || page.Rows[0]["name"] != "removed" || page.Rows[0]["registered"] != false {
		t.Fatal("missing authorization name disappeared", page)
	}
	if page := f.inventory("/api/tokens/3/servers?environmentId=1"); page.Total != 2 {
		t.Fatal("scoped environment filter incorrect", page)
	}
	if page := f.inventory("/api/tokens/3/servers?query=removed"); page.Total != 1 {
		t.Fatal("scope search failed", page)
	}
	if page := f.inventory("/api/tokens/3/servers?query=ops%40fixture.invalid%3A22"); page.Total != 2 {
		t.Fatal("full SSH address search failed", page)
	}
	if page := f.inventory("/api/tokens/2/servers?pageSize=1"); page.Total != 3 || len(page.Rows) != 1 {
		t.Fatal("all-scope preview unbounded or incomplete", page)
	}
	w = f.request("GET", "/api/tokens?summary=true", "", 200)
	if strings.Contains(w.Body.String(), `"serverScope":`) || strings.Contains(w.Body.String(), "removed") || strings.Contains(w.Body.String(), created.Token) {
		t.Fatal("token summary contained full scope or token", w.Body.String())
	}
	var summaries []struct {
		Name             string `json:"name"`
		AllServers       bool   `json:"allServers"`
		ServerScopeCount *int   `json:"serverScopeCount"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &summaries); err != nil {
		t.Fatal(err)
	}
	for _, summary := range summaries {
		want := map[string]int{"none": 0, "static": 3}
		if summary.Name == "all" {
			if !summary.AllServers || summary.ServerScopeCount != nil {
				t.Fatal("all-scope summary incorrect", summary)
			}
		} else if summary.AllServers || summary.ServerScopeCount == nil || *summary.ServerScopeCount != want[summary.Name] {
			t.Fatal("limited-scope summary incorrect", summary)
		}
	}
	w = f.request("GET", "/api/tokens/3", "", 200)
	if !strings.Contains(w.Body.String(), `"removed"`) {
		t.Fatal("editable scope lost historical names")
	}
	f.request("PUT", "/api/tokens/3", `{"serverScope":[]}`, 200)
	if page := f.inventory("/api/tokens/3/servers"); page.Total != 0 {
		t.Fatal("clearing selection broadened access", page)
	}
	f.request("PUT", "/api/tokens/3", `{"toolScope":[]}`, 200)
	w = f.request("GET", "/api/tokens/3", "", 200)
	if !strings.Contains(w.Body.String(), `"serverScope":[]`) {
		t.Fatal("omitting server scope changed empty scope", w.Body.String())
	}
	f.request("GET", "/api/tokens/999/servers", "", 404)
	f.request("GET", "/api/tokens/1/servers?environmentId=999", "", 404)
}
