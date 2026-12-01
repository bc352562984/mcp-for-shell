package panel

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mcp-for-shell/internal/store"
)

func (p *panel) deleteAudit(w http.ResponseWriter, r *http.Request) {
	var ids []int64
	single := r.PathValue("id") != ""
	if single {
		id, ok := idParam(w, r)
		if !ok {
			return
		}
		ids = []int64{id}
	} else {
		body, ok := object(w, r)
		if !ok {
			return
		}
		if err := json.Unmarshal(body["ids"], &ids); err != nil {
			fail(w, http.StatusBadRequest, "ids 必须为正整数数组")
			return
		}
	}
	deleted, err := p.Store.DeleteAudits(ids)
	switch {
	case errors.Is(err, store.ErrInvalidAuditIDs):
		fail(w, http.StatusBadRequest, fmt.Sprintf("ids 必须包含 1 至 %d 个正整数", store.MaxAuditDeleteIDs))
		return
	case errors.Is(err, store.ErrAuditRunning):
		fail(w, http.StatusConflict, "包含正在执行或等待 sudo 的记录，未删除任何记录，请在执行结束后重试")
		return
	case err == nil && single && deleted == 0:
		err = sql.ErrNoRows
	}
	result(w, map[string]int64{"deleted": deleted}, err)
}

func (p *panel) audit(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	for _, key := range []string{"serverId", "tokenId", "page", "pageSize", "from", "to"} {
		raw, present := query[key]
		if !present {
			continue
		}
		if len(raw) != 1 {
			fail(w, 400, key+" 无效")
			return
		}
		value := strings.TrimSpace(raw[0])
		if value == "" {
			value = "0"
		}
		if key == "from" || key == "to" {
			n, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				fail(w, 400, key+" 无效")
				return
			}
			if n == 0 {
				query.Del(key)
			} else {
				query.Set(key, strconv.FormatFloat(n, 'f', -1, 64))
			}
			continue
		}
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			fail(w, 400, key+" 无效")
			return
		}
		if n == 0 && (key == "serverId" || key == "tokenId") {
			query.Del(key)
		} else {
			query.Set(key, strconv.FormatInt(n, 10))
		}
	}
	export := strings.HasSuffix(r.URL.Path, "/export.csv")
	if export {
		query.Set("page", "1")
		query.Set("pageSize", "1000")
	}
	res, err := p.Store.Audit(query)
	if err != nil || !export {
		result(w, res, err)
		return
	}
	rows := res["rows"].([]map[string]any)
	columns := []string{"id", "ts", "source", "token_name", "server_name", "kind", "action", "command", "path", "status", "exit_code", "duration_ms", "summary", "error"}
	var csv strings.Builder
	csv.WriteRune('\uFEFF')
	csv.WriteString(strings.Join(columns, ","))
	for _, row := range rows {
		csv.WriteByte('\n')
		for i, col := range columns {
			if i > 0 {
				csv.WriteByte(',')
			}
			value := row[col]
			if value == nil {
				continue
			}
			if col == "ts" {
				if ms, ok := value.(int64); ok {
					value = time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
				}
			}
			csv.WriteString(csvField(fmt.Sprint(value)))
		}
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="audit.csv"`)
	_, _ = fmt.Fprint(w, csv.String())
}

func csvField(value string) string {
	if value != "" && strings.IndexByte("=+-@\t\r", value[0]) >= 0 {
		value = "'" + value
	}
	if strings.ContainsAny(value, "\",\n\r") {
		return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
	}
	return value
}

func (p *panel) stats(w http.ResponseWriter, r *http.Request) {
	days := 14
	if values, present := r.URL.Query()["days"]; present {
		var err error
		days, err = strconv.Atoi(values[0])
		if err != nil || len(values) != 1 || days < 1 || days > 365 {
			fail(w, 400, "days 应为 1 至 365 的整数")
			return
		}
	}
	stats, err := p.Store.Stats(days)
	result(w, stats, err)
}
