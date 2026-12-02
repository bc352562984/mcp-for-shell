package panel

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"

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
	page, size, err := inventoryPage(r)
	if err != nil {
		inventoryFailure(w, err)
		return
	}
	query, err := inventorySearch(r)
	if err != nil {
		inventoryFailure(w, err)
		return
	}
	ungrouped, err := queryBool(r, "includeUngrouped")
	if err != nil {
		inventoryFailure(w, err)
		return
	}
	rows, err := p.Store.QueryEnvironments(store.EnvironmentQuery{Page: page, PageSize: size, Query: query, IncludeUngrouped: ungrouped})
	inventoryResult(w, rows, err)
}

func (p *panel) environment(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 0 {
		fail(w, 400, "环境 ID 必须为非负整数")
		return
	}
	row, err := p.Store.EnvironmentSummary(id)
	if errors.Is(err, store.ErrEnvironmentMissing) {
		fail(w, 404, "环境不存在")
		return
	}
	result(w, row, err)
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
	if _, relative := raw["id"]; relative {
		var id, anchor int64
		before, after := raw["beforeId"], raw["afterId"]
		hasBefore, hasAfter := len(before) > 0, len(after) > 0
		if hasBefore == hasAfter || len(raw["previous"]) != 0 || len(raw["ids"]) != 0 || string(raw["id"]) == "null" || json.Unmarshal(raw["id"], &id) != nil || id < 0 {
			fail(w, 400, "请指定 id 和一个 beforeId 或 afterId")
			return
		}
		value := before
		if len(after) > 0 {
			value = after
		}
		if string(value) == "null" || json.Unmarshal(value, &anchor) != nil || anchor < 0 || anchor == id {
			fail(w, 400, "目标环境无效")
			return
		}
		rows, err := p.Store.ListEnvironments(true)
		if err != nil {
			result(w, nil, err)
			return
		}
		previous = make([]int64, 0, len(rows))
		ids = make([]int64, 0, len(rows))
		for _, row := range rows {
			v := row["id"].(int64)
			previous = append(previous, v)
			if v != id {
				ids = append(ids, v)
			}
		}
		index := slices.Index(ids, anchor)
		if !slices.Contains(previous, id) || index == -1 {
			fail(w, 404, "环境已不存在，请刷新")
			return
		}
		if len(after) > 0 {
			index++
		}
		ids = slices.Insert(ids, index, id)
	}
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
	name, err := store.NormalizeEnvironmentName(name)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	description := ""
	_, descriptionSet := raw["description"]
	if descriptionSet {
		var valid bool
		description, valid = asString(raw["description"])
		if !valid || jsLength(description) > 500 {
			fail(w, 400, "环境说明不能超过 500 个字符")
			return
		}
	}
	if r.Method == http.MethodPost {
		env, err := p.Store.CreateEnvironmentWithDescription(name, description)
		result(w, env, err)
		return
	}
	id, valid := idParam(w, r)
	if !valid {
		return
	}
	if !descriptionSet {
		env, err := p.Store.RenameEnvironment(id, name)
		result(w, env, err)
		return
	}
	env, err := p.Store.UpdateEnvironment(id, name, description)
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
