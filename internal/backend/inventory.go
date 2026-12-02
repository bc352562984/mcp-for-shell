package backend

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"mcp-for-shell/internal/store"
)

const inventoryPageSize = 20
const maxInventoryPageSize = 100

// A nil scope means unrestricted. A present but empty scope must stay empty.
func inventoryScope(t record) []string {
	if t["serverScope"] == nil {
		return nil
	}
	return append([]string{}, stringsOf(t, "serverScope")...)
}

func environmentOf(s record) int64 {
	if id, ok := s["environmentId"].(int64); ok {
		return id
	}
	return 0
}

// Querying never creates an environment. Only server management may do that.
func (b *Backend) queryEnvironment(a record, required bool) (*int64, error) {
	var id *int64
	if raw, present := a["environment_id"]; present {
		n, ok := raw.(float64)
		if !ok || n < 0 || n != float64(int64(n)) {
			return nil, errors.New("environment_id 必须是非负整数，0 表示未分组")
		}
		value := int64(n)
		id = &value
	}
	if value, present := a["environment"]; present {
		name, ok := value.(string)
		if !ok || strings.TrimSpace(name) == "" {
			return nil, errors.New("environment 必须是环境名称，未分组请使用“未分组”")
		}
		resolved, err := b.resolveEnvironment(value)
		if err != nil {
			return nil, err
		}
		var value int64
		if resolved != nil {
			value = *resolved
		}
		if id != nil && *id != value {
			return nil, errors.New("environment 与 environment_id 指向不同环境")
		}
		id = &value
	}
	if required && id == nil {
		return nil, errors.New("请先调用 list_environments，再用 environment 或 environment_id 指定一个环境；未分组的 ID 为 0")
	}
	return id, nil
}

func pageResult(page record, items []record) record {
	n, size := page["page"].(int), page["pageSize"].(int)
	total := page["total"].(int64)
	more := int64(n)*int64(size) < total
	var next any
	if more {
		next = n + 1
	}
	return record{"items": items, "total": total, "page": n, "page_size": size, "has_more": more, "next_page": next}
}

func shortText(value string, limit int) (string, bool) {
	runes := []rune(value)
	if len(runes) <= limit {
		return value, false
	}
	return string(runes[:limit]) + "…", true
}

func (b *Backend) inventory(t record, tool string, a record) (string, error) {
	if tool == "list_environments" {
		page, err := b.db.QueryEnvironments(store.EnvironmentQuery{
			Scope: inventoryScope(t), EnabledOnly: true, IncludeUngrouped: true,
			Query: str(a, "query"), Page: integer(a, "page", 1), PageSize: integer(a, "page_size", inventoryPageSize),
		})
		if err != nil {
			return "", err
		}
		items := []record{}
		for _, row := range page["rows"].([]map[string]any) {
			description, _ := shortText(str(row, "description"), 200)
			items = append(items, record{"id": row["id"], "name": row["name"], "description": description, "server_count": row["serverCount"]})
		}
		return jsonText(pageResult(page, items)), nil
	}
	if tool == "get_server" {
		name := str(a, "name")
		if !inScope(t, name) {
			return "", errors.New("服务器不存在或无权访问")
		}
		s, err := b.db.PublicServerByName(name)
		if err != nil || !flag(s, "enabled") {
			return "", errors.New("服务器不存在、已停用或无权访问")
		}
		// Never return the executor's decrypted ServerByName record here.
		environment := str(s, "environment")
		if environment == "" {
			environment = "未分组"
		}
		return jsonText(record{
			"name": s["name"], "address": fmt.Sprintf("%s@%s:%d", s["username"], s["host"], s["port"]),
			"host": s["host"], "port": s["port"], "username": s["username"], "auth_type": s["authType"],
			"environment_id": environmentOf(s), "environment": environment, "tags": s["tags"], "description": s["description"],
			"default_cwd": s["defaultCwd"], "readonly": s["readonly"], "default_sudo": s["defaultSudo"],
			"blocked_paths": s["blockedPaths"], "host_key_trusted": str(s, "hostFingerprint") != "", "sudo_password_saved": s["hasSudoPassword"],
		}), nil
	}
	id, err := b.queryEnvironment(a, true)
	if err != nil {
		return "", err
	}
	page, err := b.db.QueryServers(store.ServerQuery{
		EnvironmentID: id, Scope: inventoryScope(t), EnabledOnly: true,
		Query: str(a, "query"), Tag: str(a, "tag"), Page: integer(a, "page", 1), PageSize: integer(a, "page_size", inventoryPageSize),
	})
	if err != nil {
		return "", err
	}
	items := []record{}
	for _, s := range page["rows"].([]map[string]any) {
		description, clipped := shortText(str(s, "description"), 160)
		tags := stringsOf(s, "tags")
		briefTags := make([]string, 0, min(len(tags), 12))
		for _, tag := range tags[:min(len(tags), 12)] {
			text, shortened := shortText(tag, 64)
			briefTags = append(briefTags, text)
			clipped = clipped || shortened
		}
		item := record{"name": s["name"], "description": description, "tags": briefTags, "readonly": s["readonly"]}
		if clipped || len(tags) > 12 {
			item["details_truncated"] = true
		}
		items = append(items, item)
	}
	response := pageResult(page, items)
	response["environment_id"] = *id
	return jsonText(response), nil
}

// Resolve and validate the complete bounded target set before starting any SSH.
func (b *Backend) batchServers(t, a record) ([]record, error) {
	names, tag := stringsOf(a, "servers"), str(a, "tag")
	if len(names) == 0 && tag == "" {
		return nil, errors.New("必须指定 servers 或 tag")
	}
	id, err := b.queryEnvironment(a, len(names) == 0)
	if err != nil {
		return nil, err
	}
	public := []record{}
	if len(names) > 0 {
		if len(names) > maxInventoryPageSize {
			return nil, fmt.Errorf("每次最多选择 %d 台服务器，请按名称分批执行", maxInventoryPageSize)
		}
		seen := map[string]bool{}
		for _, name := range names {
			if seen[name] {
				continue
			}
			seen[name] = true
			if !inScope(t, name) {
				return nil, errors.New("服务器不存在或无权访问：" + name)
			}
			s, err := b.db.PublicServerByName(name)
			if err != nil || !flag(s, "enabled") {
				return nil, errors.New("服务器不存在、已停用或无权访问：" + name)
			}
			if id != nil && environmentOf(s) != *id {
				return nil, errors.New("服务器不属于指定环境：" + name)
			}
			if tag == "" || slices.Contains(stringsOf(s, "tags"), tag) {
				public = append(public, s)
			}
		}
	} else {
		page, err := b.db.QueryServers(store.ServerQuery{EnvironmentID: id, Scope: inventoryScope(t), EnabledOnly: true, Tag: tag, Page: 1, PageSize: maxInventoryPageSize})
		if err != nil {
			return nil, err
		}
		if page["total"].(int64) > maxInventoryPageSize {
			return nil, fmt.Errorf("匹配 %d 台服务器，超过单次 %d 台上限；请细化标签或通过 list_servers 选择名称分批执行", page["total"], maxInventoryPageSize)
		}
		public = page["rows"].([]map[string]any)
	}
	if len(public) == 0 {
		return nil, errors.New("没有匹配的服务器")
	}
	selected := make([]record, 0, len(public))
	for _, row := range public {
		s, err := b.db.ServerByName(str(row, "name"))
		if err != nil {
			return nil, err
		}
		// Recheck membership if the inventory changed during target resolution.
		if !flag(s, "enabled") || (id != nil && environmentOf(s) != *id) || (tag != "" && !slices.Contains(stringsOf(s, "tags"), tag)) {
			return nil, errors.New("服务器归属、标签或启用状态已变化，请重新查询后执行")
		}
		selected = append(selected, s)
	}
	return selected, nil
}
