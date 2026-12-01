// Package backend serves MCP sessions and SSH operations in the Go process.
package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"mcp-for-shell/internal/store"
	"mcp-for-shell/internal/contracts"
)

type record = map[string]any
type group struct {
	Key      string
	Tools    []string
	Explicit bool
}

var groups = contracts.Decode[[]group](contracts.Tools)

type definition struct {
	tool   *mcp.Tool
	schema *jsonschema.Resolved
}

var definitions = func() []definition {
	var all []definition
	for _, t := range contracts.Decode[[]*mcp.Tool](contracts.MCPTools) {
		data := t.InputSchema.(map[string]any)
		delete(data, "$schema")
		raw, err := json.Marshal(data)
		if err != nil {
			panic(err)
		}
		var schema jsonschema.Schema
		if err = json.Unmarshal(raw, &schema); err != nil {
			panic(err)
		}
		res, err := schema.Resolve(nil)
		if err != nil {
			panic(err)
		}
		all = append(all, definition{t, res})
	}
	return all
}()

func str(r record, k string) string { v, _ := r[k].(string); return v }
func flag(r record, k string) bool  { v, _ := r[k].(bool); return v }
func integer(r record, k string, fallback int) int {
	if v, ok := r[k].(float64); ok {
		return int(v)
	}
	return fallback
}
func stringsOf(r record, k string) []string {
	if s, ok := r[k].([]string); ok {
		return s
	}
	v, _ := r[k].([]any)
	var out []string
	for _, e := range v {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
func inScope(t record, name string) bool {
	return t["serverScope"] == nil || slices.Contains(stringsOf(t, "serverScope"), name)
}
func grants(t record, name string) bool {
	if name == "list_servers" {
		return true
	}
	for _, g := range groups {
		if slices.Contains(g.Tools, name) {
			return (t["toolScope"] == nil && !g.Explicit) || slices.Contains(stringsOf(t, "toolScope"), g.Key)
		}
	}
	return false
}
// Explicit tools are hidden from discovery unless the token grants their scope.
func explicitTool(name string) bool {
	for _, g := range groups {
		if g.Explicit && slices.Contains(g.Tools, name) {
			return true
		}
	}
	return false
}

func option(name string, d int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil && n > 0 && n <= 2147483647 {
		return n
	}
	return d
}
func ms(n int) time.Duration { return time.Duration(n) * time.Millisecond }
func jsonText(v any) string  { data, _ := json.MarshalIndent(v, "", "  "); return string(data) }

type endpoint struct {
	server    *mcp.Server
	handler   http.Handler
	signature string
}
type Backend struct {
	db          *store.Store
	publicURL   string
	body        int64
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	endpoints   map[int64]*endpoint
	tasks       map[string]*task
	pending     map[string]*prompt
	connections map[*transport]bool
	slots       map[int64]chan struct{}
	fileWrites  sync.Map // server id -> semaphore protecting read-modify-write operations
	active      sync.WaitGroup
	closed      bool
}

func New(parent context.Context, db *store.Store, url string, body int64) *Backend {
	ctx, cancel := context.WithCancel(parent)
	return &Backend{db: db, publicURL: url, body: body, ctx: ctx, cancel: cancel, endpoints: map[int64]*endpoint{}, tasks: map[string]*task{}, pending: map[string]*prompt{}, connections: map[*transport]bool{}, slots: map[int64]chan struct{}{}}
}
func (b *Backend) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	b.cancel()
	ends := slices.Collect(maps.Values(b.endpoints))
	b.mu.Unlock()
	for _, e := range ends {
		closeSessions(e)
	}
	b.active.Wait()
	b.mu.Lock()
	defer b.mu.Unlock()
	for c := range b.connections {
		if c.idle != nil {
			c.idle.Stop()
		}
		c.Close()
		delete(b.connections, c)
	}
}
func closeSessions(e *endpoint) {
	if e != nil {
		for s := range e.server.Sessions() {
			s.Close()
		}
	}
}
func (b *Backend) CloseTokenSessions(id int64) error {
	b.mu.Lock()
	e := b.endpoints[id]
	delete(b.endpoints, id)
	for _, t := range b.tasks {
		if t.token == id {
			t.cancel()
		}
	}
	b.mu.Unlock()
	closeSessions(e)
	return nil
}
func (b *Backend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/mcp" {
		b.panel(w, r)
		return
	}
	id, err := strconv.ParseInt(r.Header.Get("X-Mcp-Token-Id"), 10, 64)
	if err != nil {
		http.Error(w, "unauthorized", 401)
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		http.Error(w, "shutting down", 503)
		return
	}
	t, err := b.db.Token(id)
	if err != nil || flag(t, "revoked") {
		b.mu.Unlock()
		http.Error(w, "unauthorized", 401)
		return
	}
	sig := jsonText([]any{t["toolScope"], t["serverScope"]})
	e := b.endpoints[id]
	if e != nil && sig != e.signature {
		delete(b.endpoints, id)
		go closeSessions(e)
		e = nil
	}
	if sid := r.Header.Get("Mcp-Session-Id"); sid != "" {
		for owner, other := range b.endpoints {
			if owner == id {
				continue
			}
			for session := range other.server.Sessions() {
				if session.ID() == sid {
					b.mu.Unlock()
					http.Error(w, "会话与令牌不匹配", 403)
					return
				}
			}
		}
	}
	if e == nil {
		e = b.endpoint(t, sig)
		b.endpoints[id] = e
	}
	b.active.Add(1)
	b.mu.Unlock()
	defer b.active.Done()
	e.handler.ServeHTTP(w, r)
}
func (b *Backend) endpoint(t record, sig string) *endpoint {
	s := mcp.NewServer(&mcp.Implementation{Name: "mcp-for-shell", Version: "0.1.0"}, &mcp.ServerOptions{Instructions: "使用 list_servers 查看令牌可访问的受管主机。", SupportedProtocolVersions: []string{"2025-11-25", "2025-06-18", "2025-03-26"}})
	for _, d := range definitions {
		name := d.tool.Name
		if explicitTool(name) && !grants(t, name) {
			continue
		}
		s.AddTool(d.tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var a record
			err := json.Unmarshal(req.Params.Arguments, &a)
			if len(req.Params.Arguments) == 0 {
				err = nil
			}
			if a == nil {
				a = record{}
			}
			if err == nil {
				err = d.schema.Validate(a)
			}
			ctx = context.WithValue(ctx, noticeKey{}, notice{req.Session, req.Params.GetProgressToken()})
			ctx, cancel := context.WithCancel(ctx)
			stop := context.AfterFunc(b.ctx, cancel)
			defer stop()
			defer cancel()
			var msg string
			if err == nil {
				current, e := b.db.Token(t["id"].(int64))
				switch {
				case e != nil || flag(current, "revoked"):
					err = errors.New("令牌已失效")
				case !grants(current, name):
					err = fmt.Errorf("当前令牌无权使用工具 %s", name)
				default:
					msg, err = b.call(ctx, current, name, a)
				}
			}
			if err != nil {
				if msg == "" {
					msg = "错误：" + err.Error()
				}
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: msg}}, IsError: err != nil}, nil
		})
	}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{SessionTimeout: time.Hour, MaxRequestBodyBytes: b.body})
	return &endpoint{s, handler, sig}
}
func (b *Backend) call(ctx context.Context, t record, tool string, a record) (string, error) {
	switch tool {
	case "list_servers":
		rows, err := b.db.ListServers()
		list := []record{}
		environment := str(a, "environment")
		for _, s := range rows {
			if !flag(s, "enabled") || !inScope(t, str(s, "name")) || (str(a, "tag") != "" && !slices.Contains(stringsOf(s, "tags"), str(a, "tag"))) {
				continue
			}
			groupName := str(s, "environment")
			if groupName == "" {
				groupName = "未分组"
			}
			if environment != "" && groupName != environment {
				continue
			}
			list = append(list, record{"name": s["name"], "address": fmt.Sprintf("%s@%s:%d", s["username"], s["host"], s["port"]), "environment": s["environment"], "tags": s["tags"], "description": s["description"], "default_cwd": s["defaultCwd"], "readonly": s["readonly"], "default_sudo": s["defaultSudo"], "host_key_trusted": str(s, "hostFingerprint") != "", "sudo_password_saved": s["hasSudoPassword"]})
		}
		return jsonText(list), err
	case "add_server", "update_server", "delete_server":
		return b.manage(t, tool, a)
	case "test_server", "trust_server_fingerprint":
		return b.fingerprintTool(ctx, t, tool, a)
	case "get_task_output", "kill_task", "list_tasks":
		return b.taskTool(ctx, t, tool, a)
	case "exec_batch":
		return b.batch(ctx, t, a)
	}
	name := str(a, "server")
	if !inScope(t, name) {
		return "", errors.New("令牌无权访问该服务器")
	}
	s, err := b.db.ServerByName(name)
	if err != nil {
		return "", err
	}
	if !flag(s, "enabled") {
		return "", errors.New("服务器已停用")
	}
	switch tool {
	case "exec_command":
		r := b.execute(ctx, t, s, a, nil, "")
		return r.report(name), r.err
	case "start_task":
		id, err := b.startTask(ctx, t, s, a, "")
		return jsonText(record{"task_id": id, "server": name, "state": "running"}), err
	default:
		return b.fileTool(ctx, t, s, tool, a)
	}
}
func (b *Backend) manage(t record, tool string, a record) (string, error) {
	name := str(a, "name")
	if !inScope(t, name) || (str(a, "new_name") != "" && !inScope(t, str(a, "new_name"))) {
		return "", errors.New("令牌无权访问该服务器")
	}
	input := record{}
	mapping := map[string]string{"auth_type": "authType", "default_cwd": "defaultCwd", "blocked_paths": "blockedPaths", "sudo_password": "sudoPassword", "new_name": "name"}
	for _, k := range []string{"tags", "description", "readonly", "enabled", "default_cwd", "blocked_paths", "new_name"} {
		if v, ok := a[k]; ok {
			key := k
			if mapping[k] != "" {
				key = mapping[k]
			}
			input[key] = v
		}
	}
	var s record
	var err error
	var environmentID *int64
	_, environmentSet := a["environment"]
	if environmentSet && tool != "delete_server" {
		environmentID, err = b.resolveEnvironment(a["environment"])
		if err != nil {
			return "", err
		}
		input["environmentId"] = nil
		if environmentID != nil {
			input["environmentId"] = *environmentID
		}
	}
	if tool == "add_server" {
		for _, k := range []string{"name", "host", "port", "username", "auth_type", "secret", "passphrase", "sudo_password"} {
			if v, ok := a[k]; ok {
				key := k
				if mapping[k] != "" {
					key = mapping[k]
				}
				input[key] = v
			}
		}
		s, err = b.db.CreateServer(input)
	} else {
		s, err = b.db.ServerByName(name)
		if err == nil {
			id := s["id"].(int64)
			environmentOnly := tool == "update_server" && environmentSet && len(input) == 1
			if tool == "delete_server" {
				err = b.db.DeleteServer(id)
			} else if environmentOnly {
				err = b.db.MoveServer(id, environmentID)
				if err == nil {
					s, err = b.db.Server(id)
				}
			} else {
				s, err = b.db.UpdateServer(id, input)
			}
			if err == nil && !environmentOnly {
				b.RetireServer(id)
			}
		}
	}
	if err != nil {
		return "", err
	}
	id, err := b.audit(t, s, "manage", tool, record{})
	if err == nil {
		err = b.db.FinishAudit(id, record{"status": "ok"})
	}
	if tool == "delete_server" {
		return "已删除 " + name, err
	}
	return jsonText(s), err
}

func (b *Backend) resolveEnvironment(value any) (*int64, error) {
	if value == nil {
		return nil, nil
	}
	name, ok := value.(string)
	name = strings.TrimSpace(name)
	if !ok || name == "" {
		return nil, errors.New("environment 必须是已有环境名称、未分组或 null")
	}
	if name == "未分组" {
		return nil, nil
	}
	id, err := b.db.EnvironmentID(name)
	if errors.Is(err, store.ErrEnvironmentMissing) {
		return nil, fmt.Errorf("环境 %q 不存在，请先在管理面板创建", name)
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func (b *Backend) audit(t, s record, kind, action string, extra record) (int64, error) {
	ev := record{"source": "mcp", "tokenId": t["id"], "tokenName": t["name"], "serverId": s["id"], "serverName": s["name"], "kind": kind, "action": action}
	maps.Copy(ev, extra)
	return b.db.StartAudit(ev)
}
func brief(s string) string {
	r := []rune(strings.TrimSpace(s))
	return string(r[:min(len(r), option("AUDIT_SUMMARY_CHARS", 300))])
}
