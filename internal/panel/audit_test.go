package panel

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcp-for-shell/internal/store"
)

func (f *fixture) auditRecord(status, command string) int64 {
	f.t.Helper()
	id, err := f.db.StartAudit(map[string]any{
		"source": "mcp", "kind": "exec", "action": "exec_command", "command": command,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	switch status {
	case "running":
	case "waiting_sudo":
		_, err = f.db.DB.Exec("UPDATE audit_logs SET status=? WHERE id=?", status, id)
	default:
		err = f.db.FinishAudit(id, map[string]any{"status": status, "summary": command, "durationMs": 5})
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

func assertDeleted(t *testing.T, w *httptest.ResponseRecorder, want int64) {
	t.Helper()
	var response struct {
		Deleted int64 `json:"deleted"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Deleted != want {
		t.Fatalf("deleted response = %s, want %d: %v", w.Body.String(), want, err)
	}
}

func (f *fixture) auditCount(want int64) {
	f.t.Helper()
	var count int64
	if err := f.db.DB.QueryRow("SELECT COUNT(*) FROM audit_logs").Scan(&count); err != nil || count != want {
		f.t.Fatalf("audit count = %d, want %d: %v", count, want, err)
	}
}

func TestDeleteAuditRecords(t *testing.T) {
	f := setup(t)
	deletedID := f.auditRecord("ok", "deleted-audit-marker")
	keptID := f.auditRecord("error", "kept-audit-marker")
	path := fmt.Sprintf("/api/audit/%d", deletedID)
	body := fmt.Sprintf(`{"ids":[%d]}`, deletedID)
	f.request("DELETE", path, "", http.StatusUnauthorized)
	f.request("POST", "/api/audit/delete", body, http.StatusUnauthorized)

	// MCP tokens do not grant an administrator session for deleting history.
	issued, err := f.db.CreateToken("audit-fixture", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"DELETE", "POST"} {
		target := path
		if method == "POST" {
			target = "/api/audit/delete"
		}
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+issued["token"].(string))
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("MCP token authorized %s: %d", method, w.Code)
		}
	}
	f.auditCount(2)
	f.login()
	assertDeleted(t, f.request("DELETE", path, "", http.StatusOK), 1)
	f.request("DELETE", path, "", http.StatusNotFound)
	f.auditCount(1)

	var list struct {
		Total int64 `json:"total"`
		Rows  []struct {
			ID int64 `json:"id"`
		} `json:"rows"`
	}
	w := f.request("GET", "/api/audit", "", http.StatusOK)
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || list.Total != 1 || len(list.Rows) != 1 || list.Rows[0].ID != keptID {
		t.Fatalf("deleted record remained in list: %s: %v", w.Body.String(), err)
	}
	w = f.request("GET", "/api/audit/export.csv", "", http.StatusOK)
	if strings.Contains(w.Body.String(), "deleted-audit-marker") || !strings.Contains(w.Body.String(), "kept-audit-marker") {
		t.Fatalf("wrong records exported: %s", w.Body.String())
	}
	var stats struct {
		Totals struct {
			Total  int64 `json:"total"`
			Failed int64 `json:"failed"`
			OK     int64 `json:"ok"`
		} `json:"totals"`
	}
	w = f.request("GET", "/api/stats?days=1", "", http.StatusOK)
	if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil || stats.Totals.Total != 1 || stats.Totals.Failed != 1 || stats.Totals.OK != 0 || strings.Contains(w.Body.String(), "deleted-audit-marker") {
		t.Fatalf("deleted record remained in statistics: %s: %v", w.Body.String(), err)
	}

	// Duplicates and IDs already removed by another administrator are harmless.
	body = fmt.Sprintf(`{"ids":[%d,%d,%d,999999]}`, keptID, keptID, deletedID)
	assertDeleted(t, f.request("POST", "/api/audit/delete", body, http.StatusOK), 1)
	assertDeleted(t, f.request("POST", "/api/audit/delete", body, http.StatusOK), 0)
	f.auditCount(0)
}

func TestDeleteAuditPreservesActiveRecords(t *testing.T) {
	f := setup(t)
	f.login()
	finished := f.auditRecord("ok", "finished")
	running := f.auditRecord("running", "running")
	waiting := f.auditRecord("waiting_sudo", "waiting")
	for _, id := range []int64{running, waiting} {
		f.request("DELETE", fmt.Sprintf("/api/audit/%d", id), "", http.StatusConflict)
		body := fmt.Sprintf(`{"ids":[%d,%d]}`, finished, id)
		f.request("POST", "/api/audit/delete", body, http.StatusConflict)
		f.auditCount(3)
	}
	// A rejected deletion must not break the executor's final audit write.
	for _, id := range []int64{running, waiting} {
		if err := f.db.FinishAudit(id, map[string]any{"status": "ok", "summary": "completed"}); err != nil {
			t.Fatal(err)
		}
	}
	body := fmt.Sprintf(`{"ids":[%d,%d,%d]}`, finished, running, waiting)
	assertDeleted(t, f.request("POST", "/api/audit/delete", body, http.StatusOK), 3)
	f.auditCount(0)
}

func TestDeleteAuditRejectsInvalidIDs(t *testing.T) {
	f := setup(t)
	f.login()
	f.auditRecord("ok", "keep-on-invalid-input")
	for _, id := range []string{"0", "-1", "1.5", "not-an-id", "9223372036854775808"} {
		f.request("DELETE", "/api/audit/"+id, "", http.StatusBadRequest)
	}
	for _, body := range []string{
		`{}`, `null`, `[]`, `{"ids":null}`, `{"ids":[]}`, `{"ids":1}`, `{"ids":"1"}`,
		`{"ids":["1"]}`, `{"ids":[1,null]}`, `{"ids":[1,0]}`, `{"ids":[1,-1]}`,
		`{"ids":[1,1.5]}`, `{"ids":[1,true]}`, `{"ids":[1,9223372036854775808]}`,
		`{"ids":[1]} {"ids":[2]}`, `{"ids":["1); DELETE FROM audit_logs;--"]}`,
		`{"ids":[` + strings.Repeat("1,", store.MaxAuditDeleteIDs) + `1]}`,
	} {
		f.request("POST", "/api/audit/delete", body, http.StatusBadRequest)
	}
	f.request("POST", "/api/audit/delete", "", http.StatusUnsupportedMediaType)
	f.auditCount(1)

	// Exercise the full supported batch size, including bound SQL parameters.
	ids := make([]int64, store.MaxAuditDeleteIDs)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	body, err := json.Marshal(map[string]any{"ids": ids})
	if err != nil {
		t.Fatal(err)
	}
	assertDeleted(t, f.request("POST", "/api/audit/delete", string(body), http.StatusOK), 1)
	f.auditCount(0)
}
