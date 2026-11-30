package panel

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"mcp-for-shell/internal/store"
)

func environmentID(value json.RawMessage) (*int64, error) {
	var id *int64
	if json.Unmarshal(value, &id) != nil || (id != nil && *id < 1) {
		return nil, errors.New("environmentId 必须是正整数或 null")
	}
	return id, nil
}

func (p *panel) environments(w http.ResponseWriter, r *http.Request) {
	rows, err := p.Store.ListEnvironments(r.URL.Query().Get("includeUngrouped") == "true")
	result(w, rows, err)
}

func orderIDs(raw json.RawMessage) []int64 {
	var values []*int64
	if json.Unmarshal(raw, &values) != nil || values == nil {
		return nil
	}
	ids := make([]int64, len(values))
	for i, value := range values {
		if value == nil || *value < 0 {
			return nil
		}
		ids[i] = *value
	}
	return ids
}

func (p *panel) reorderEnvironments(w http.ResponseWriter, r *http.Request) {
	raw, valid := object(w, r)
	if !valid {
		return
	}
	previous, ids := orderIDs(raw["previous"]), orderIDs(raw["ids"])
	if previous == nil || ids == nil {
		fail(w, http.StatusBadRequest, "需要环境 ID 列表")
		return
	}
	err := p.Store.ReorderEnvironments(previous, ids)
	switch {
	case errors.Is(err, store.ErrOrderChanged):
		fail(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrInvalidOrder):
		fail(w, http.StatusBadRequest, err.Error())
	default:
		result(w, ok, err)
	}
}

func (p *panel) saveEnvironment(w http.ResponseWriter, r *http.Request) {
	raw, valid := object(w, r)
	if !valid {
		return
	}
	name, _ := asString(raw["name"])
	name = strings.TrimSpace(name)
	if name == "" || jsLength(name) > 64 || strings.ContainsAny(name, "\r\n\x00") {
		fail(w, 400, "请输入 1 到 64 个字符的单行环境名称")
		return
	}
	if name == "未分组" {
		fail(w, 400, "“未分组”用于显示尚未分配环境的服务器")
		return
	}
	if r.Method == http.MethodPost {
		env, err := p.Store.CreateEnvironment(name)
		result(w, env, err)
		return
	}
	id, valid := idParam(w, r)
	if !valid {
		return
	}
	env, err := p.Store.RenameEnvironment(id, name)
	result(w, env, err)
}

func (p *panel) deleteEnvironment(w http.ResponseWriter, r *http.Request) {
	id, valid := idParam(w, r)
	if valid {
		result(w, ok, p.Store.DeleteEnvironment(id))
	}
}

func (p *panel) moveServer(w http.ResponseWriter, r *http.Request) {
	id, valid := idParam(w, r)
	if !valid {
		return
	}
	raw, valid := object(w, r)
	if !valid {
		return
	}
	target, err := environmentID(raw["environmentId"])
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	result(w, ok, p.Store.MoveServer(id, target))
}
