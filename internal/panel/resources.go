package panel

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"mcp-for-shell/internal/store"
)

var serverName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
var fingerprint = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]+$`)

func stringArray(raw json.RawMessage, trim bool, maxItem int) ([]string, error) {
	var items []string
	if len(raw) == 0 || raw[0] != '[' || json.Unmarshal(raw, &items) != nil {
		return nil, errors.New("需要字符串数组")
	}
	for i, s := range items {
		if trim {
			s = strings.TrimSpace(s)
		}
		if s == "" || (maxItem > 0 && jsLength(s) > maxItem) {
			return nil, errors.New("数组项目为空或过长")
		}
		items[i] = s
	}
	return items, nil
}

func serverInput(raw map[string]json.RawMessage) (map[string]any, error) {
	out := map[string]any{"port": 22, "description": "", "defaultCwd": nil, "tags": []string{}, "blockedPaths": []string{}, "enabled": true, "readonly": false}
	for key, max := range map[string]int{"name": 64, "host": 255, "username": 64} {
		s, ok := asString(raw[key])
		s = strings.TrimSpace(s)
		if !ok || s == "" || jsLength(s) > max || (key == "name" && !serverName.MatchString(s)) {
			return nil, fmt.Errorf("%s 无效", key)
		}
		out[key] = s
	}
	authType, ok := asString(raw["authType"])
	if !ok || (authType != "password" && authType != "key") {
		return nil, errors.New("authType 无效")
	}
	out["authType"] = authType
	if v, present := raw["environmentId"]; present {
		if _, named := raw["environment"]; named {
			return nil, errors.New("environment 与 environmentId 不能同时指定")
		}
		id, err := environmentID(v)
		if err != nil {
			return nil, err
		}
		out["environmentId"] = nil
		if id != nil {
			out["environmentId"] = *id
		}
	}
	if v, present := raw["environment"]; present {
		if string(v) == "null" {
			out["environment"] = nil
		} else {
			name, valid := asString(v)
			if !valid {
				return nil, errors.New("environment 必须是环境名称或 null")
			}
			name = strings.TrimSpace(name)
			if name == "未分组" {
				out["environment"] = nil
			} else {
				name, err := store.NormalizeEnvironmentName(name)
				if err != nil {
					return nil, err
				}
				out["environment"] = name
			}
		}
	}
	if v, present := raw["port"]; present {
		var port int
		if json.Unmarshal(v, &port) != nil || port < 1 || port > 65535 {
			return nil, errors.New("port 无效")
		}
		out["port"] = port
	}
	if v, present := raw["description"]; present {
		s, ok := asString(v)
		if !ok || jsLength(s) > 500 {
			return nil, errors.New("description 无效")
		}
		out["description"] = s
	}
	for _, key := range []string{"readonly", "enabled", "defaultSudo"} {
		if v, present := raw[key]; present {
			b := string(v)
			if b != "true" && b != "false" {
				return nil, fmt.Errorf("%s 无效", key)
			}
			out[key] = b == "true"
		}
	}
	if out["readonly"] == true && out["defaultSudo"] == true {
		return nil, errors.New("只读服务器不能启用默认 sudo")
	}
	for _, key := range []string{"secret", "passphrase", "sudoPassword", "defaultCwd"} {
		v, present := raw[key]
		if !present {
			continue
		} // An absent credential keeps the stored ciphertext.
		if string(v) == "null" {
			out[key] = nil
			continue
		}
		s, ok := asString(v)
		if !ok {
			return nil, fmt.Errorf("%s 无效", key)
		}
		if key == "defaultCwd" {
			s = strings.TrimSpace(s)
		}
		if s == "" {
			out[key] = nil
		} else {
			out[key] = s
		}
	}
	for _, key := range []string{"tags", "blockedPaths"} {
		v, present := raw[key]
		if !present {
			continue
		}
		max := 0
		if key == "tags" {
			max = 32
		}
		list, err := stringArray(v, true, max)
		if err != nil || (key == "tags" && len(list) > 20) {
			return nil, fmt.Errorf("%s 无效", key)
		}
		out[key] = list
	}
	return out, nil
}

func (p *panel) servers(w http.ResponseWriter, r *http.Request) {
	query, err := p.serverQuery(r, true)
	if err != nil {
		inventoryFailure(w, err)
		return
	}
	entries, err := p.Store.QueryServers(query)
	inventoryResult(w, entries, err)
}

func (p *panel) saveServer(w http.ResponseWriter, r *http.Request) {
	raw, ok := object(w, r)
	if !ok {
		return
	}
	input, err := serverInput(raw)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if r.Method == http.MethodPost {
		server, err := p.Store.CreateServer(input)
		result(w, server, err)
		return
	}
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	server, err := p.Store.UpdateServer(id, input)
	if err == nil && !runtimeChanged(w, p.RetireServer, id) {
		return
	}
	result(w, server, err)
}

func runtimeChanged(w http.ResponseWriter, callback func(int64) error, id int64) bool {
	if callback != nil && callback(id) == nil {
		return true
	}
	fail(w, 503, "配置已保存，运行服务未确认更新")
	return false
}

func (p *panel) deleteServer(w http.ResponseWriter, r *http.Request) {
	id, valid := idParam(w, r)
	if !valid {
		return
	}
	err := p.Store.DeleteServer(id)
	if err == nil && !runtimeChanged(w, p.RetireServer, id) {
		return
	}
	result(w, ok, err)
}

func (p *panel) trust(w http.ResponseWriter, r *http.Request) {
	id, valid := idParam(w, r)
	if !valid {
		return
	}
	raw, valid := object(w, r)
	if !valid {
		return
	}
	var fp *string
	if v := raw["fingerprint"]; string(v) != "null" {
		s, ok := asString(v)
		if !ok || !fingerprint.MatchString(s) {
			fail(w, 400, "fingerprint 无效")
			return
		}
		fp = &s
	}
	if err := p.Store.SetFingerprint(id, fp); err != nil {
		result(w, nil, err)
		return
	}
	if !runtimeChanged(w, p.RetireServer, id) {
		return
	}
	server, err := p.Store.Server(id)
	result(w, server, err)
}

func (p *panel) tokens(w http.ResponseWriter, r *http.Request) {
	summary, err := queryBool(r, "summary")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if summary {
		entries, err := p.Store.TokenSummaries()
		result(w, entries, err)
		return
	}
	entries, err := p.Store.ListTokens()
	result(w, entries, err)
}

func tokenScopes(raw map[string]json.RawMessage) (map[string]any, error) {
	result := map[string]any{}
	for _, key := range []string{"serverScope", "toolScope"} {
		v, present := raw[key]
		if !present {
			continue
		}
		if string(v) == "null" {
			result[key] = nil
			continue
		}
		items, err := stringArray(v, key == "serverScope", 0)
		if err != nil {
			return nil, fmt.Errorf("%s 无效", key)
		}
		if key == "toolScope" {
			for _, k := range items {
				if !toolKeys[k] {
					return nil, fmt.Errorf("未知的工具 %s", k)
				}
			}
		}
		result[key] = items
	}
	return result, nil
}

func (p *panel) saveToken(w http.ResponseWriter, r *http.Request) {
	raw, valid := object(w, r)
	if !valid {
		return
	}
	scopes, err := tokenScopes(raw)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if r.Method == http.MethodPost {
		name, valid := asString(raw["name"])
		name = strings.TrimSpace(name)
		if !valid || name == "" || jsLength(name) > 64 {
			fail(w, 400, "name 无效")
			return
		}
		serverScope, _ := scopes["serverScope"].([]string)
		toolScope, _ := scopes["toolScope"].([]string)
		token, err := p.Store.CreateToken(name, serverScope, toolScope)
		result(w, token, err)
		return
	}
	id, valid := idParam(w, r)
	if !valid {
		return
	}
	if err = p.Store.UpdateToken(id, scopes); err != nil {
		result(w, nil, err)
		return
	}
	if !runtimeChanged(w, p.CloseTokenSessions, id) {
		return
	}
	token, err := p.Store.Token(id)
	result(w, token, err)
}

func (p *panel) dropToken(w http.ResponseWriter, r *http.Request) {
	id, valid := idParam(w, r)
	if !valid {
		return
	}
	var err error
	if r.Method == http.MethodDelete {
		err = p.Store.DeleteToken(id)
	} else {
		err = p.Store.RevokeToken(id)
	}
	if err == nil && !runtimeChanged(w, p.CloseTokenSessions, id) {
		return
	}
	result(w, ok, err)
}
