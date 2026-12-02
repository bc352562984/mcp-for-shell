package panel

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"mcp-for-shell/internal/store"
)

func inventoryPage(r *http.Request) (int, int, error) {
	page, size := 1, 20
	for key, target := range map[string]*int{"page": &page, "pageSize": &size} {
		if raw, present := r.URL.Query()[key]; present {
			if len(raw) != 1 {
				return 0, 0, errors.New("分页参数无效")
			}
			n, err := strconv.Atoi(raw[0])
			if err != nil || n < 1 || n > 1000000 || (key == "pageSize" && n > 100) {
				return 0, 0, errors.New("page 必须为正整数，pageSize 必须为 1 至 100")
			}
			*target = n
		}
	}
	return page, size, nil
}

func queryBool(r *http.Request, key string) (bool, error) {
	values, present := r.URL.Query()[key]
	if !present {
		return false, nil
	}
	if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
		return false, errors.New(key + " 必须是 true 或 false")
	}
	return values[0] == "true", nil
}

func inventorySearch(r *http.Request) (string, error) {
	query := strings.TrimSpace(r.URL.Query().Get("query"))
	if jsLength(query) > 500 {
		return "", errors.New("搜索内容不能超过 500 个字符")
	}
	return query, nil
}

func (p *panel) serverQuery(r *http.Request, requireEnvironment bool) (store.ServerQuery, error) {
	q := store.ServerQuery{}
	var err error
	q.Page, q.PageSize, err = inventoryPage(r)
	if err != nil {
		return q, err
	}
	q.Query, err = inventorySearch(r)
	if err != nil {
		return q, err
	}
	all, err := queryBool(r, "allEnvironments")
	if err != nil {
		return q, err
	}
	if raw, present := r.URL.Query()["environmentId"]; present {
		if all || len(raw) != 1 {
			return q, errors.New("请指定一个环境，或明确选择所有环境")
		}
		id, e := strconv.ParseInt(raw[0], 10, 64)
		if e != nil || id < 0 {
			return q, errors.New("environmentId 必须为非负整数，0 表示未分组")
		}
		q.EnvironmentID = &id
	} else if requireEnvironment && !all {
		return q, errors.New("请先选择环境；跨环境搜索须显式设置 allEnvironments=true")
	}
	q.Tag = strings.TrimSpace(r.URL.Query().Get("tag"))
	if jsLength(q.Tag) > 64 {
		return q, errors.New("标签过长")
	}
	q.Status, q.Access = r.URL.Query().Get("status"), r.URL.Query().Get("access")
	switch q.Status {
	case "", "enabled", "disabled", "pending", "trusted":
	default:
		return q, errors.New("状态筛选无效")
	}
	switch q.Access {
	case "", "readonly", "sudo", "root":
	default:
		return q, errors.New("访问方式筛选无效")
	}
	return q, nil
}

func inventoryFailure(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrEnvironmentMissing) {
		fail(w, http.StatusNotFound, "所选环境不存在")
		return
	}
	fail(w, http.StatusBadRequest, err.Error())
}

func inventoryResult(w http.ResponseWriter, data any, err error) {
	if errors.Is(err, store.ErrEnvironmentMissing) || errors.Is(err, store.ErrInvalidInventoryQuery) {
		inventoryFailure(w, err)
		return
	}
	result(w, data, err)
}

func (p *panel) server(w http.ResponseWriter, r *http.Request) {
	id, valid := idParam(w, r)
	if !valid {
		return
	}
	row, err := p.Store.Server(id)
	result(w, row, err)
}

// The caller explicitly requests a static name snapshot for an environment-wide
// selection. Normal browsing always uses QueryServers and a bounded page.
func (p *panel) serverNames(w http.ResponseWriter, r *http.Request) {
	q, err := p.serverQuery(r, true)
	if err != nil {
		inventoryFailure(w, err)
		return
	}
	if q.EnvironmentID == nil {
		fail(w, 400, "全选时必须指定一个环境")
		return
	}
	names, err := p.Store.ServerNames(q)
	inventoryResult(w, map[string]any{"names": names, "total": len(names)}, err)
}

func (p *panel) token(w http.ResponseWriter, r *http.Request) {
	id, valid := idParam(w, r)
	if !valid {
		return
	}
	row, err := p.Store.Token(id)
	result(w, row, err)
}

func (p *panel) tokenServers(w http.ResponseWriter, r *http.Request) {
	id, valid := idParam(w, r)
	if !valid {
		return
	}
	q, err := p.serverQuery(r, false)
	if err != nil {
		inventoryFailure(w, err)
		return
	}
	missing, err := queryBool(r, "missing")
	if err != nil {
		inventoryFailure(w, err)
		return
	}
	page, err := p.Store.TokenServerPage(id, q.EnvironmentID, q.Query, q.Page, q.PageSize, missing)
	inventoryResult(w, page, err)
}
