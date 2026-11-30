package panel

import (
	"encoding/json"
	"net/http"
	"regexp"

	"mcp-for-shell/server/src/contracts"
)

type tool struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Group    string   `json:"group"`
	Tools    []string `json:"tools"`
	Explicit bool     `json:"explicit,omitempty"`
	ReadOnly bool     `json:"readOnly,omitempty"`
}

var catalog = contracts.Decode[[]tool](contracts.Tools)

var toolKeys = func() map[string]bool {
	result := map[string]bool{}
	for _, t := range catalog {
		result[t.Key] = true
	}
	return result
}()

type rule struct {
	Pattern     string `json:"pattern"`
	Description string `json:"description"`
}

type policyConfig struct {
	CommandBlacklist []rule   `json:"commandBlacklist"`
	BlockedPaths     []string `json:"blockedPaths"`
}

var defaults = contracts.Decode[policyConfig](contracts.Policy)

// Known rules and literals do not require another syntax check on panel saves.
var builtinPatterns = func() map[string]bool {
	result := make(map[string]bool, len(defaults.CommandBlacklist))
	for _, r := range defaults.CommandBlacklist {
		result[r.Pattern] = true
	}
	return result
}()

func (p *panel) policy(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		var current policyConfig
		found, err := p.Store.GetSetting("policy", &current)
		if err != nil {
			result(w, nil, err)
			return
		}
		if !found {
			current = defaults
		}
		writeJSON(w, 200, map[string]any{"policy": current, "defaults": defaults})
		return
	}
	raw, ok := object(w, r)
	if !ok {
		return
	}
	paths, err := stringArray(raw["blockedPaths"], true, 0)
	if err != nil {
		fail(w, 400, "blockedPaths 无效")
		return
	}
	var rulesInput []map[string]json.RawMessage
	data := raw["commandBlacklist"]
	if len(data) == 0 || data[0] != '[' || json.Unmarshal(data, &rulesInput) != nil {
		fail(w, 400, "commandBlacklist 无效")
		return
	}
	policy := policyConfig{BlockedPaths: paths, CommandBlacklist: make([]rule, 0, len(rulesInput))}
	patterns := make([]string, 0, len(rulesInput))
	for _, input := range rulesInput {
		pattern, ok := asString(input["pattern"])
		if !ok || pattern == "" {
			fail(w, 400, "pattern 无效")
			return
		}
		description := ""
		if value, present := input["description"]; present {
			description, ok = asString(value)
			if !ok {
				fail(w, 400, "description 无效")
				return
			}
		}
		policy.CommandBlacklist = append(policy.CommandBlacklist, rule{pattern, description})
		if !builtinPatterns[pattern] && regexp.QuoteMeta(pattern) != pattern {
			patterns = append(patterns, pattern)
		}
	}
	// Validate custom rules using the same matcher that enforces them.
	if len(patterns) > 0 {
		if p.ValidatePatterns == nil {
			fail(w, 503, "策略校验服务不可用")
			return
		}
		if err := p.ValidatePatterns(patterns); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	result(w, policy, p.Store.SetSetting("policy", policy))
}
