package store

import (
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const MaxAuditDeleteIDs = 1000

var ErrInvalidAuditIDs = errors.New("audit deletion requires 1 to 1000 positive IDs")
var ErrAuditRunning = errors.New("running audit records cannot be deleted")

func (s *Store) StartAudit(event map[string]any) (int64, error) {
	res, err := s.DB.Exec("INSERT INTO audit_logs(ts,source,token_id,token_name,server_id,server_name,kind,action,command,path,status,batch_id,task_id) VALUES(?,?,?,?,?,?,?,?,?,?,'running',?,?)",
		now(), event["source"], event["tokenId"], event["tokenName"], event["serverId"], event["serverName"], event["kind"], event["action"], event["command"], event["path"], event["batchId"], event["taskId"])
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) FinishAudit(id int64, result map[string]any) error {
	return affected(s.DB.Exec("UPDATE audit_logs SET finished_at=?,status=?,exit_code=?,duration_ms=?,stdout_bytes=?,stderr_bytes=?,summary=?,error=?,used_sudo=COALESCE(?,0) WHERE id=?",
		now(), result["status"], result["exitCode"], result["durationMs"], result["stdoutBytes"], result["stderrBytes"], result["summary"], result["error"], result["usedSudo"], id))
}

func (s *Store) MarkInterrupted() error {
	_, err := s.DB.Exec("UPDATE audit_logs SET status='interrupted',finished_at=? WHERE status='running'", now())
	return err
}

func (s *Store) Prune(days int) error {
	_, err := s.DB.Exec("DELETE FROM audit_logs WHERE ts<?", now()-int64(days)*86400000)
	return err
}

// DeleteAudits removes only the specified records. The active-record check and
// deletion share a transaction so a rejected batch cannot be partly deleted.
// Missing IDs are ignored; duplicate IDs count as one record.
func (s *Store) DeleteAudits(ids []int64) (int64, error) {
	if len(ids) == 0 || len(ids) > MaxAuditDeleteIDs {
		return 0, ErrInvalidAuditIDs
	}
	seen := make(map[int64]bool, len(ids))
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return 0, ErrInvalidAuditIDs
		}
		if !seen[id] {
			seen[id] = true
			args = append(args, id)
		}
	}
	where := "id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(args)), ",") + ")"
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var running bool
	if err = tx.QueryRow("SELECT EXISTS (SELECT 1 FROM audit_logs WHERE "+where+" AND status IN ('running','waiting_sudo'))", args...).Scan(&running); err != nil {
		return 0, err
	}
	if running {
		return 0, ErrAuditRunning
	}
	res, err := tx.Exec("DELETE FROM audit_logs WHERE "+where, args...)
	if err != nil {
		return 0, err
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return deleted, nil
}

func (s *Store) Audit(params url.Values) (map[string]any, error) {
	var clauses []string
	var args []any
	for _, f := range []struct{ param, expr string }{{"serverId", "server_id=?"}, {"tokenId", "token_id=?"}, {"status", "status=?"}, {"kind", "kind=?"}, {"from", "ts>=?"}, {"to", "ts<=?"}} {
		if value := params.Get(f.param); value != "" {
			clauses = append(clauses, f.expr)
			args = append(args, value)
		}
	}
	if needle := params.Get("q"); needle != "" {
		clauses = append(clauses, "(command LIKE ? ESCAPE '\\' OR path LIKE ? ESCAPE '\\' OR summary LIKE ? ESCAPE '\\')")
		like := "%" + strings.NewReplacer("%", "\\%", "_", "\\_").Replace(needle) + "%"
		args = append(args, like, like, like)
	}
	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}
	page := 1
	if n, err := strconv.Atoi(params.Get("page")); err == nil {
		page = max(1, n)
	}
	size := 50
	if n, err := strconv.Atoi(params.Get("pageSize")); err == nil {
		size = min(1000, max(1, n))
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var total int64
	if err = tx.QueryRow("SELECT COUNT(*) FROM audit_logs"+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	// Clamp only the query offset, allowing an arbitrary page number in responses.
	offset := int64(0)
	if int64(page-1) > total/int64(size) {
		offset = total
	} else {
		offset = int64(page-1) * int64(size)
	}
	rows, err := queryRows(tx, "SELECT * FROM audit_logs"+where+" ORDER BY id DESC LIMIT ? OFFSET ?", append(args, size, offset)...)
	if err != nil {
		return nil, err
	}
	return map[string]any{"total": total, "page": page, "pageSize": size, "rows": rows}, tx.Commit()
}

const failedCount = "SUM(CASE WHEN status IN ('error','timeout','killed','interrupted') THEN 1 ELSE 0 END) AS failed"
const okCount = "SUM(CASE WHEN status='ok' THEN 1 ELSE 0 END) AS ok"
const blockedCount = "SUM(CASE WHEN status='blocked' THEN 1 ELSE 0 END) AS blocked"
const terminalRows = " FROM audit_logs WHERE ts>=? AND status!='running'"

func (s *Store) Stats(days int) (map[string]any, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	since := now() - int64(days)*86400000
	totals, err := queryOne(tx, "SELECT COUNT(*) AS total,"+okCount+","+failedCount+","+blockedCount+",SUM(CASE WHEN used_sudo=1 THEN 1 ELSE 0 END) AS sudo,AVG(duration_ms) AS avg_duration_ms"+terminalRows, since)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"days": days, "totals": totals}
	for _, q := range []struct{ key, sql string }{
		{"daily", "SELECT strftime('%Y-%m-%d',ts/1000,'unixepoch','localtime') AS day,COUNT(*) AS total," + okCount + "," + failedCount + "," + blockedCount + terminalRows + " GROUP BY day ORDER BY day"},
		{"byServer", "SELECT server_name AS name,COUNT(*) AS total,SUM(CASE WHEN status!='ok' THEN 1 ELSE 0 END) AS failed,AVG(duration_ms) AS avg_duration_ms" + terminalRows + " AND server_name IS NOT NULL GROUP BY server_name ORDER BY total DESC LIMIT 20"},
		{"byToken", "SELECT COALESCE(token_name,'(panel)') AS name,COUNT(*) AS total" + terminalRows + " GROUP BY name ORDER BY total DESC LIMIT 20"},
		{"byKind", "SELECT kind AS name,COUNT(*) AS total" + terminalRows + " GROUP BY kind"},
	} {
		rows, err := queryRows(tx, q.sql, since)
		if err != nil {
			return nil, err
		}
		result[q.key] = rows
	}
	rows, err := tx.Query("SELECT command FROM audit_logs WHERE ts>=? AND command IS NOT NULL AND kind IN ('exec','task','batch') ORDER BY id", since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	names := []string{}
	for rows.Next() {
		var command string
		if err = rows.Scan(&command); err != nil {
			return nil, err
		}
		key := commandHead(command)
		if key == "" {
			continue
		}
		if counts[key] == 0 {
			names = append(names, key)
		}
		counts[key]++
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(names, func(i, j int) bool { return counts[names[i]] > counts[names[j]] })
	top := []map[string]any{}
	for _, name := range names[:min(15, len(names))] {
		top = append(top, map[string]any{"name": name, "total": counts[name]})
	}
	result["topCommands"] = top
	return result, tx.Commit()
}

var assignmentPrefix = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*=")

func commandHead(command string) string {
	for _, word := range strings.Fields(command) {
		if word == "sudo" || strings.HasPrefix(word, "-") || assignmentPrefix.MatchString(word) {
			continue
		}
		name := []rune(word[strings.LastIndexByte(word, '/')+1:])
		return string(name[:min(40, len(name))])
	}
	return ""
}
