package mcpauth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"

	"mcp-for-shell/internal/store"
)

func TestPublicMCPAuthentication(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "auth.sqlite"), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	issue := func(name string) (string, int64) {
		t.Helper()
		created, err := db.CreateToken(name, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return created["token"].(string), created["record"].(map[string]any)["id"].(int64)
	}
	valid, id := issue("valid")
	revoked, otherID := issue("revoked")
	if err = db.RevokeToken(otherID); err != nil {
		t.Fatal(err)
	}
	_, err = db.DB.Exec("CREATE TABLE touches(id INTEGER); CREATE TRIGGER count_touches AFTER UPDATE OF last_used_at ON api_tokens BEGIN INSERT INTO touches VALUES (NEW.id); END;")
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct{ name, authorization, message string }{
		{"no bearer", "", "缺少 Authorization 头。正确写法：Authorization: Bearer <API 令牌>"},
		{"bare token", valid, "Authorization 头缺少 \"Bearer \" 前缀。正确写法：Authorization: Bearer <API 令牌>"},
		{"unknown", "Bearer invalid", "API 令牌无效或已被吊销"},
		{"revoked", "Bearer " + revoked, "API 令牌无效或已被吊销"},
		{"valid", "bEaReR\t" + valid, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/mcp", nil)
			req.Header.Set("Authorization", test.authorization)
			req.Header.Set("Proxy-Authorization", test.authorization)
			req.Header.Set(tokenIDHeader, strconv.FormatInt(otherID, 10))
			req.Header.Set("X-Mcp-Worker-Key", "from-client")
			req.Header.Set("Mcp-Session-Id", "example-session")
			req.Trailer = http.Header{"Authorization": {"from-client"}, "X-Mcp-Token-Id": {"bad-trailer"}}
			called := false
			handler := Wrapper(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				if r.Header.Get(tokenIDHeader) != strconv.FormatInt(id, 10) || r.Header.Get("Mcp-Session-Id") != "example-session" {
					t.Error("wrong internal identity or MCP session")
				}
				for _, name := range []string{"Authorization", "Proxy-Authorization", "X-Mcp-Worker-Key"} {
					if r.Header.Get(name) != "" || r.Trailer.Get(name) != "" {
						t.Error("external credential reached the worker:", name)
					}
				}
				if r.Trailer.Get(tokenIDHeader) != "" {
					t.Error("private identity trailer reached the worker")
				}
				w.WriteHeader(http.StatusNoContent)
			}), db)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if test.message == "" {
				if !called || rec.Code != http.StatusNoContent {
					t.Fatal(rec.Code)
				}
				return
			}
			if called || rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != "Bearer realm=\"mcp-for-shell\"" {
				t.Fatal("unexpected authentication response", rec.Code, called)
			}
			var rpc struct {
				JSONRPC string
				ID      any
				Error   struct {
					Code    int
					Message string
				}
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil || rpc.JSONRPC != "2.0" || rpc.ID != nil || rpc.Error.Code != -32000 || rpc.Error.Message != test.message {
				t.Fatal(rec.Body.String(), err)
			}
		})
	}
	var count int
	if err := db.DB.QueryRow("SELECT COUNT(*) FROM touches").Scan(&count); err != nil || count != 1 {
		t.Fatal("unexpected usage updates", count, err)
	}
}
