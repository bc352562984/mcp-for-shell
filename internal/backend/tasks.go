package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mcp-for-shell/internal/store"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

type task struct {
	mu                                  sync.Mutex
	id, name, cmd, batch, state, detail string
	server, token, start, end           int64
	tokenName                           string
	cwd, exit                           any
	cancel                              context.CancelFunc
	log                                 []uint16
	base, capacity                      int
	changed                             chan struct{}
	sudo                                record
}

func (t *task) notify() { close(t.changed); t.changed = make(chan struct{}) }
func (t *task) write(p []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.log = append(t.log, utf16.Encode([]rune(string(p)))...)
	if n := len(t.log) - t.capacity; n > 0 {
		t.log = t.log[n:]
		t.base += n
	}
	t.notify()
}
func nullable[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}
func (t *task) snapshot() record {
	return record{"id": t.id, "serverId": t.server, "serverName": t.name, "command": t.cmd, "cwd": t.cwd, "state": t.state, "exitCode": t.exit, "startedAt": t.start, "finishedAt": nullable(t.end), "batchId": nullable(t.batch), "error": nullable(t.detail), "sudoRequest": t.sudo, "tokenName": t.tokenName, "tokenId": t.token, "outputChars": t.base + len(t.log)}
}
func (t *task) output(since, limit int) (record, <-chan struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	from := max(since, t.base)
	i := min(from-t.base, len(t.log))
	j := i + min(limit, len(t.log)-i)
	return record{"task": t.snapshot(), "text": string(utf16.Decode(t.log[i:j])), "from": from, "next": from + j - i, "dropped": max(0, t.base-since)}, t.changed
}
func (b *Backend) tasksLocked(token record, running bool) []record {
	rows := []record{}
	cutoff := time.Now().Add(-ms(option("TASK_RETAIN_MS", 7200000))).UnixMilli()
	for id, t := range b.tasks {
		t.mu.Lock()
		if t.end != 0 && t.end < cutoff {
			delete(b.tasks, id)
		} else if (token == nil || inScope(token, t.name)) && (!running || t.end == 0) {
			rows = append(rows, t.snapshot())
		}
		t.mu.Unlock()
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i]["startedAt"].(int64) > rows[j]["startedAt"].(int64) })
	return rows
}
func (b *Backend) startTask(request context.Context, t, s, a record, batch string) (string, error) {
	if err := b.guard(s, str(a, "command")); err != nil {
		id, e := b.audit(t, s, "task", "exec", record{"command": a["command"], "batchId": nullable(batch)})
		if e == nil {
			b.db.FinishAudit(id, record{"status": "blocked", "error": err.Error()})
		}
		return "", err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || len(b.tasksLocked(nil, true)) >= option("TASK_MAX_RUNNING", 50) {
		return "", errors.New("后台任务已达上限或服务关闭")
	}
	key, err := store.RandomToken(12)
	if err != nil {
		return "", err
	}
	id := "t_" + key
	ctx, cancel := context.WithCancel(shareNotice(b.ctx, request))
	job := &task{id: id, name: str(s, "name"), cmd: str(a, "command"), cwd: s["defaultCwd"], server: s["id"].(int64), token: t["id"].(int64), tokenName: str(t, "name"), batch: batch, state: "running", start: time.Now().UnixMilli(), cancel: cancel, capacity: option("TASK_BUFFER_BYTES", 1048576), changed: make(chan struct{})}
	if a["cwd"] != nil {
		job.cwd = a["cwd"]
	}
	b.tasks[id] = job
	b.active.Add(1)
	go func() {
		defer b.active.Done()
		defer cancel()
		r := b.execute(ctx, t, s, a, job, batch)
		job.mu.Lock()
		defer job.mu.Unlock()
		job.state = r.status
		job.exit = r.exit
		job.end = time.Now().UnixMilli()
		if r.err != nil {
			job.detail = r.err.Error()
		}
		job.notify()
	}()
	return id, nil
}
func (b *Backend) getTask(id string, t record) *task {
	b.mu.Lock()
	defer b.mu.Unlock()
	job := b.tasks[id]
	if job != nil && t != nil && !inScope(t, job.name) {
		return nil
	}
	return job
}
func (t *task) kill() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.end != 0 {
		return false
	}
	t.cancel()
	return true
}
func (b *Backend) taskTool(ctx context.Context, t record, tool string, a record) (string, error) {
	if tool == "list_tasks" {
		b.mu.Lock()
		rows := b.tasksLocked(t, flag(a, "only_running"))
		b.mu.Unlock()
		out := []record{}
		for _, r := range rows {
			out = append(out, record{"task_id": r["id"], "server": r["serverName"], "command": r["command"], "state": r["state"], "exit_code": r["exitCode"], "started_at": time.UnixMilli(r["startedAt"].(int64)).UTC().Format(time.RFC3339Nano), "batch_id": r["batchId"]})
		}
		return jsonText(out), nil
	}
	job := b.getTask(str(a, "task_id"), t)
	if job == nil {
		return "", errors.New("任务不存在或已过期")
	}
	if tool == "kill_task" {
		if !job.kill() {
			return "", errors.New("任务已结束")
		}
		return "已发送终止信号：" + job.id, nil
	}
	wait, cancel := context.WithTimeout(ctx, ms(integer(a, "wait_ms", 0)))
	defer cancel()
	for {
		o, change := job.output(integer(a, "since", 0), integer(a, "max_chars", 20000))
		v := o["task"].(record)
		if str(o, "text") != "" || v["finishedAt"] != nil || wait.Err() != nil {
			end := time.Now().UnixMilli()
			if n, ok := v["finishedAt"].(int64); ok {
				end = n
			}
			exit := "null"
			if v["exitCode"] != nil {
				exit = fmt.Sprint(v["exitCode"])
			}
			return fmt.Sprintf("task_id: %s\nserver: %s\nstate: %s\nexit_code: %s\nelapsed_ms: %d\nnext_offset: %d\nhas_more: %t\ndropped: %d\n--- output ---\n%s", job.id, job.name, v["state"], exit, end-job.start, o["next"], o["next"].(int) < v["outputChars"].(int), o["dropped"], o["text"]), nil
		}
		select {
		case <-wait.Done():
		case <-change:
		}
	}
}
func (b *Backend) batch(ctx context.Context, t, a record) (string, error) {
	names, tag := stringsOf(a, "servers"), str(a, "tag")
	if len(names) == 0 && tag == "" {
		return "", errors.New("必须指定 servers 或 tag")
	}
	rows, err := b.db.ListServers()
	if err != nil {
		return "", err
	}
	selected := []record{}
	visible := map[string]bool{}
	for _, s := range rows {
		name := str(s, "name")
		if !inScope(t, name) || !flag(s, "enabled") {
			continue
		}
		visible[name] = true
		if (len(names) == 0 || slices.Contains(names, name)) && (tag == "" || slices.Contains(stringsOf(s, "tags"), tag)) {
			server, e := b.db.ServerByName(name)
			if e != nil {
				return "", e
			}
			selected = append(selected, server)
		}
	}
	for _, name := range names {
		if !visible[name] {
			return "", errors.New("服务器不存在或无权访问：" + name)
		}
	}
	if len(selected) == 0 {
		return "", errors.New("没有匹配的服务器")
	}
	key, err := store.RandomToken(12)
	if err != nil {
		return "", err
	}
	id := "b_" + key
	if flag(a, "background") {
		out := []record{}
		for _, s := range selected {
			v := record{"server": s["name"]}
			job, e := b.startTask(ctx, t, s, a, id)
			if e != nil {
				v["error"] = e.Error()
			} else {
				v["task_id"] = job
			}
			out = append(out, v)
		}
		return jsonText(record{"batch_id": id, "tasks": out}), nil
	}
	results := make([]execution, len(selected))
	var mu sync.Mutex
	var wg sync.WaitGroup
	next := 0
	halt := false
	limit := option("EXEC_BATCH_MAX_CONCURRENCY", 20)
	for range min(len(selected), max(1, min(integer(a, "concurrency", min(option("EXEC_BATCH_DEFAULT_CONCURRENCY", 5), limit)), limit))) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if next >= len(selected) || halt || ctx.Err() != nil {
					mu.Unlock()
					return
				}
				i := next
				next++
				mu.Unlock()
				r := b.execute(ctx, t, selected[i], a, nil, id)
				mu.Lock()
				results[i] = r
				if r.err != nil && flag(a, "stop_on_error") {
					halt = true
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	count := 0
	parts := []string{}
	for i, r := range results {
		if r.status == "" {
			r.status = "skipped"
		}
		if r.status == "ok" {
			count++
		}
		parts = append(parts, r.report(str(selected[i], "name")))
	}
	if count != len(results) {
		err = errors.New("部分作业失败")
	}
	return fmt.Sprintf("batch_id: %s\n成功 %d/%d\n\n%s", id, count, len(results), strings.Join(parts, "\n\n")), err
}

type prompt struct {
	view  record
	reply chan string
}

func (b *Backend) password(ctx context.Context, s, a record, job *task, reason string) (string, error) {
	id, err := store.RandomToken(18)
	if err != nil {
		return "", err
	}
	now := time.Now()
	ttl := ms(option("SUDO_PROMPT_TIMEOUT_MS", 300000))
	v := record{"id": id, "serverId": s["id"], "serverName": s["name"], "username": s["username"], "command": a["command"], "reason": reason, "createdAt": now.UnixMilli(), "expiresAt": now.Add(ttl).UnixMilli(), "taskId": nil}
	if job != nil {
		v["taskId"] = job.id
		job.mu.Lock()
		job.sudo = record{"id": id, "url": b.publicURL + "/sudo/" + id}
		job.state = "waiting_sudo"
		job.notify()
		job.mu.Unlock()
		defer func() { job.mu.Lock(); job.state = "running"; job.sudo = nil; job.notify(); job.mu.Unlock() }()
	}
	p := &prompt{v, make(chan string, 1)}
	b.mu.Lock()
	b.pending[id] = p
	b.mu.Unlock()
	complete := b.notifyPassword(ctx, id, str(s, "name"))
	defer complete()
	defer func() { b.mu.Lock(); delete(b.pending, id); b.mu.Unlock() }()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(ttl):
		return "", errors.New("sudo 请求已过期")
	case pw := <-p.reply:
		if pw == "" {
			return "", errors.New("sudo 请求已拒绝")
		}
		return pw, nil
	}
}
func (b *Backend) Overview(*http.Request) (record, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	sessions := 0
	for _, e := range b.endpoints {
		for range e.server.Sessions() {
			sessions++
		}
	}
	cc := []record{}
	servers := map[int64]record{}
	for c := range b.connections {
		row := servers[c.id]
		if row == nil {
			row = record{"serverId": c.id, "serverName": c.name, "activeChannels": 0}
			servers[c.id] = row
			cc = append(cc, row)
		}
		if c.idle == nil {
			row["activeChannels"] = row["activeChannels"].(int) + 1
		}
	}
	return record{"mcpSessions": sessions, "runningTasks": len(b.tasksLocked(nil, true)), "pendingSudo": len(b.pending), "sshConnections": cc}, nil
}
func (b *Backend) panel(w http.ResponseWriter, r *http.Request) {
	send := func(code int, obj any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(obj)
	}
	missing := func() { send(404, record{"error": "不存在或已结束"}) }
	id := r.PathValue("id")
	switch {
	case strings.HasPrefix(r.URL.Path, "/api/servers/"):
		n, e := strconv.ParseInt(id, 10, 64)
		if e != nil {
			missing()
			return
		}
		s, e := b.db.Server(n)
		if e != nil {
			missing()
			return
		}
		s, e = b.db.ServerByName(str(s, "name"))
		if e != nil {
			send(500, record{"error": "读取服务器失败"})
			return
		}
		c, fp, e := b.connect(r.Context(), s, true)
		v := record{"ok": e == nil, "fingerprint": nullable(fp), "trusted": s["hostFingerprint"], "matches": fp != "" && fp == str(s, "hostFingerprint")}
		if e != nil {
			v["error"] = e.Error()
		} else {
			c.close()
		}
		send(200, v)
	case r.URL.Path == "/api/tasks":
		b.mu.Lock()
		rows := b.tasksLocked(nil, false)
		b.mu.Unlock()
		send(200, rows)
	case strings.HasPrefix(r.URL.Path, "/api/tasks/"):
		job := b.getTask(id, nil)
		if job == nil {
			missing()
			return
		}
		if r.Method == http.MethodPost {
			if !job.kill() {
				missing()
				return
			}
			send(200, record{"ok": true})
			return
		}
		since := 0
		if q := r.URL.Query().Get("since"); q != "" {
			var e error
			since, e = strconv.Atoi(q)
			if e != nil || since < 0 {
				send(400, record{"error": "since 无效"})
				return
			}
		}
		o, _ := job.output(since, 200000)
		send(200, o)
	case r.URL.Path == "/api/sudo":
		b.mu.Lock()
		rows := []record{}
		for _, p := range b.pending {
			rows = append(rows, p.view)
		}
		b.mu.Unlock()
		send(200, rows)
	case strings.HasPrefix(r.URL.Path, "/api/sudo/"):
		pw := ""
		if r.Method == "POST" && !strings.HasSuffix(r.URL.Path, "/cancel") {
			var a struct{ Password string }
			if json.NewDecoder(r.Body).Decode(&a) != nil || a.Password == "" || strings.ContainsAny(a.Password, "\r\n") {
				send(400, record{"error": "请输入有效密码"})
				return
			}
			pw = a.Password
		}
		b.mu.Lock()
		p := b.pending[id]
		if p != nil && r.Method == "POST" {
			delete(b.pending, id)
			p.reply <- pw
		}
		b.mu.Unlock()
		if p == nil {
			missing()
			return
		}
		if r.Method == "GET" {
			send(200, p.view)
		} else {
			send(200, record{"ok": true})
		}
	default:
		missing()
	}
}
