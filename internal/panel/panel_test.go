package panel

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcp-for-shell/internal/store"
)

type fixture struct {
	t               *testing.T
	db              *store.Store
	h               http.Handler
	cookie          *http.Cookie
	retired, closed []int64
}

func TestPolicySaveWithoutWorkerValidation(t *testing.T) {
	f := setup(t)
	f.h = New(Options{Store: f.db, TLS: true})
	f.login()
	body, err := json.Marshal(defaults)
	if err != nil {
		t.Fatal(err)
	}
	f.request("PUT", "/api/policy", string(body), 200)
	f.request("PUT", "/api/policy", `{"commandBlacklist":[{"pattern":"示例文本"}],"blockedPaths":[]}`, 200)
	f.request("PUT", "/api/policy", `{"commandBlacklist":[{"pattern":"(?=x)x"}],"blockedPaths":[]}`, 503)
	var saved policyConfig
	if _, err := f.db.GetSetting("policy", &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.CommandBlacklist) != 1 || saved.CommandBlacklist[0].Pattern != "示例文本" {
		t.Fatal("unsuccessful validation changed the saved policy")
	}
}

func setup(t *testing.T) *fixture {
	t.Helper()
	db, err := store.Open(":memory:", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err = EnsureAdmin(db, "operator", "fixture-pass"); err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, db: db}
	f.h = New(Options{
		Store: db, PublicURL: "https://panel.example",
		RetireServer:       func(id int64) error { f.retired = append(f.retired, id); return nil },
		CloseTokenSessions: func(id int64) error { f.closed = append(f.closed, id); return nil },
		Runtime:            http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"path": r.URL.Path}) }),
		RuntimeOverview: func(*http.Request) (map[string]any, error) {
			return map[string]any{"mcpSessions": 2, "runningTasks": 1, "pendingSudo": 0, "sshConnections": []any{}}, nil
		},
		ValidatePatterns: func(patterns []string) error {
			for _, pattern := range patterns {
				if pattern == "[" {
					return errors.New("正则表达式无效")
				}
			}
			return nil
		},
	})
	return f
}

func (f *fixture) request(method, path, body string, status int) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if f.cookie != nil {
		req.AddCookie(f.cookie)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	if w.Code != status {
		f.t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, status, w.Body.String())
	}
	return w
}

func (f *fixture) login() {
	f.t.Helper()
	w := f.request("POST", "/api/auth/login", `{"username":"operator","password":"fixture-pass"}`, 200)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != cookieName || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		f.t.Fatalf("invalid login cookie: %#v", cookies)
	}
	f.cookie = cookies[0]
}

func TestAuthenticationAndForwardedRoutes(t *testing.T) {
	f := setup(t)
	f.request("GET", "/api/auth/me", "", 401)
	f.request("GET", "/api/tasks", "", 401)
	f.request("POST", "/api/sudo/existing", `{"password":"value"}`, 401)
	f.login()
	f.request("GET", "/api/tasks", "", 200)
	f.request("GET", "/api/sudo/pending", "", 200)
	f.request("POST", "/api/servers/1/test", "", 200)
	f.request("POST", "/api/auth/password", `{"current":"incorrect","next":"next-pass"}`, 400)
	f.request("POST", "/api/auth/password", `{"current":"fixture-pass","next":"next-pass"}`, 200)
	f.request("GET", "/api/auth/me", "", 401)
	f.request("POST", "/api/auth/login", `{"username":"operator","password":"fixture-pass"}`, 401)
	f.request("POST", "/api/auth/login", `{"username":"operator","password":"next-pass"}`, 200)
}

func TestLoginRateLimit(t *testing.T) {
	f := setup(t)
	for range 10 {
		f.request("POST", "/api/auth/login", `{"username":"operator","password":"wrong"}`, 401)
	}
	f.request("POST", "/api/auth/login", `{"username":"operator","password":"fixture-pass"}`, 429)
}

func TestServerEditKeepsOmittedCredentials(t *testing.T) {
	f := setup(t)
	f.login()
	body := `"name":"sample","host":"fixture","username":"dev","authType":"key"`
	w := f.request("POST", "/api/servers", "{"+body+`,"secret":"private-fixture","sudoPassword":"sudo-fixture"}`, 200)
	if strings.Contains(w.Body.String(), "private-fixture") || strings.Contains(w.Body.String(), "sudo-fixture") {
		t.Fatal("credential in public response")
	}
	f.request("POST", "/api/servers", "{"+body+"}", 409)
	f.request("POST", "/api/servers/1/trust", `{"fingerprint":"SHA256:abc"}`, 200)
	w = f.request("PUT", "/api/servers/1", "{"+body+`,"sudoPassword":null}`, 200)
	var s map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s["hasSecret"] != true || s["hasSudoPassword"] != false || s["hostFingerprint"] != "SHA256:abc" {
		t.Fatalf("incorrect edit result: %v", s)
	}
	changed := strings.Replace(body, `"host":"fixture"`, `"host":"changed"`, 1)
	w = f.request("PUT", "/api/servers/1", "{"+changed+"}", 200)
	if !strings.Contains(w.Body.String(), `"hostFingerprint":null`) {
		t.Fatal(w.Body.String())
	}
	if len(f.retired) != 3 {
		t.Fatalf("runtime invalidation count %d", len(f.retired))
	}
}

func TestServerDefaultSudo(t *testing.T) {
	f := setup(t)
	f.login()
	base := `"name":"privtest","host":"fixture","username":"ops","authType":"password"`
	for _, tc := range []struct {
		method, route, extra string
		want                 bool
	}{
		{"POST", "/api/servers", "", false},
		{"PUT", "/api/servers/1", `,"defaultSudo":true`, true},
		{"PUT", "/api/servers/1", "", true}, // Clients predating this option omit it.
		{"PUT", "/api/servers/1", `,"readonly":true`, false},
		{"PUT", "/api/servers/1", `,"readonly":false`, false},
	} {
		w := f.request(tc.method, tc.route, "{"+base+tc.extra+"}", 200)
		var row map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &row); err != nil || row["defaultSudo"] != tc.want {
			t.Fatalf("unexpected public setting for %s: %v", tc.extra, row["defaultSudo"])
		}
	}
	f.request("PUT", "/api/servers/1", "{"+base+`,"readonly":true,"defaultSudo":true}`, 400)
	f.request("PUT", "/api/servers/1", "{"+base+`,"defaultSudo":"true"}`, 400)
}

func TestTokenScopesAndSingleDelivery(t *testing.T) {
	f := setup(t)
	f.login()
	w := f.request("POST", "/api/tokens", `{"name":"limited","serverScope":[],"toolScope":[]}`, 200)
	var created struct {
		Token  string `json:"token"`
		Record struct {
			ID int `json:"id"`
		} `json:"record"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || !strings.HasPrefix(created.Token, "mcps_") {
		t.Fatal("token creation failed")
	}
	if !strings.Contains(w.Body.String(), `"serverScope":null`) || !strings.Contains(w.Body.String(), `"toolScope":[]`) {
		t.Fatal("scope distinction lost")
	}
	path := fmt.Sprintf("/api/tokens/%d", created.Record.ID)
	f.request("PUT", path, `{"toolScope":["unknown"]}`, 400)
	f.request("PUT", path, `{"toolScope":["manage_servers"]}`, 200)
	f.request("POST", path+"/revoke", "", 200)
	w = f.request("GET", "/api/tokens", "", 200)
	if strings.Contains(w.Body.String(), created.Token) || !strings.Contains(w.Body.String(), `"revoked":true`) {
		t.Fatal("invalid token listing")
	}
	f.request("DELETE", path, "", 200)
	if len(f.closed) != 3 {
		t.Fatal("missing session invalidation")
	}
}

func TestPolicyStatsAndCSV(t *testing.T) {
	f := setup(t)
	f.login()
	f.request("PUT", "/api/policy", `{"commandBlacklist":[{"pattern":"(?=x)x"}],"blockedPaths":[" /private "]}`, 200)
	f.request("PUT", "/api/policy", `{"commandBlacklist":[{"pattern":"["}],"blockedPaths":[]}`, 400)
	w := f.request("GET", "/api/policy", "", 200)
	if !strings.Contains(w.Body.String(), `"pattern":"(?=x)x"`) || !strings.Contains(w.Body.String(), `"blockedPaths":["/private"]`) {
		t.Fatal("valid policy lost")
	}
	id, err := f.db.StartAudit(map[string]any{"source": "panel", "kind": "file", "action": "read_file", "path": "/fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.FinishAudit(id, map[string]any{"status": "ok", "summary": "=1+1,\"a\""}); err != nil {
		t.Fatal(err)
	}
	w = f.request("GET", "/api/audit/export.csv?page=80", "", 200)
	if !strings.HasPrefix(w.Body.String(), "\ufeffid,ts,source") || !strings.Contains(w.Body.String(), `"'=1+1,""a"""`) {
		t.Fatalf("unexpected CSV: %q", w.Body.String())
	}
	f.request("GET", "/api/audit?page=bad", "", 400)
	f.request("GET", "/api/stats?days=14", "", 200)
	f.request("GET", "/api/stats?days=0", "", 400)
	w = f.request("GET", "/api/overview", "", 200)
	if !strings.Contains(w.Body.String(), `"mcpSessions":2`) || !strings.Contains(w.Body.String(), `"tokens":0`) {
		t.Fatalf("wrong overview: %s", w.Body.String())
	}
}
