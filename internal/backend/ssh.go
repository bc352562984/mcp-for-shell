package backend

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"github.com/dlclark/regexp2"
	"golang.org/x/crypto/ssh"
	"io"
	"mcp-for-shell/internal/store"
	"mcp-for-shell/server/src/contracts"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type policy struct {
	CommandBlacklist []struct{ Pattern, Description string }
	BlockedPaths     []string
}

func (b *Backend) policy() (policy, error) {
	var p policy
	found, err := b.db.GetSetting("policy", &p)
	if !found {
		p = contracts.Decode[policy](contracts.Policy)
	}
	return p, err
}
func pattern(s string) (*regexp2.Regexp, error) {
	r, e := regexp2.Compile(s, regexp2.ECMAScript|regexp2.IgnoreCase)
	if e == nil {
		r.MatchTimeout = 100 * time.Millisecond
	}
	return r, e
}
func (b *Backend) ValidatePatterns(list []string) error {
	for _, s := range list {
		if _, e := pattern(s); e != nil {
			return e
		}
	}
	return nil
}

var sudoWord = regexp.MustCompile(`(^|[^[:alnum:]_-])sudo([[:space:];]|$)`)

func (b *Backend) guard(s record, cmd string, batch bool) error {
	if strings.IndexByte(cmd, 0) >= 0 {
		return errors.New("命令包含无效字符")
	}
	if (batch || flag(s, "readonly")) && sudoWord.MatchString(cmd) {
		return errors.New("批量作业或只读主机禁止 sudo 提权")
	}
	p, err := b.policy()
	if err != nil {
		return err
	}
	for _, rule := range p.CommandBlacklist {
		r, err := pattern(rule.Pattern)
		if err != nil {
			return err
		}
		v, err := r.MatchString(cmd)
		if err != nil {
			return err
		}
		if v {
			return fmt.Errorf("命令被策略拦截：%s", rule.Description)
		}
	}
	return nil
}

// A lease owns a single SSH transport until its command or SFTP subsystem closes.
type transport struct {
	*ssh.Client
	id, revision      int64
	name, fingerprint string
	idle              *time.Timer
}
type connection struct {
	*transport
	finish func(bool)
	once   sync.Once
}

func (c *connection) close()   { c.once.Do(func() { c.finish(false) }) }
func (c *connection) release() { c.once.Do(func() { c.finish(true) }) }

func (b *Backend) lease(conn *transport, slot chan struct{}) *connection {
	return &connection{transport: conn, finish: func(reuse bool) {
		defer func() { <-slot }()
		b.mu.Lock()
		if reuse && !b.closed && b.connections[conn] {
			var timer *time.Timer
			timer = time.AfterFunc(ms(option("SSH_IDLE_CLOSE_MS", 300000)), func() {
				b.mu.Lock()
				expired := conn.idle == timer
				if expired {
					delete(b.connections, conn)
				}
				b.mu.Unlock()
				if expired {
					conn.Close()
				}
			})
			conn.idle = timer
			b.mu.Unlock()
			return
		}
		delete(b.connections, conn)
		b.mu.Unlock()
		conn.Close()
	}}
}
func (b *Backend) RetireServer(id int64) error {
	b.mu.Lock()
	var open []*transport
	for c := range b.connections {
		if c.id == id {
			delete(b.connections, c)
			if c.idle != nil {
				c.idle.Stop()
			}
			open = append(open, c)
		}
	}
	for _, t := range b.tasks {
		if t.server == id {
			t.cancel()
		}
	}
	b.mu.Unlock()
	for _, c := range open {
		c.Close()
	}
	return nil
}

func (b *Backend) connect(ctx context.Context, s record, freshLogin bool) (*connection, string, error) {
	id := s["id"].(int64)
	b.mu.Lock()
	slot := b.slots[id]
	if slot == nil {
		slot = make(chan struct{}, option("EXEC_PER_SERVER_CONCURRENCY", 6))
		b.slots[id] = slot
	}
	b.mu.Unlock()
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	keep := false
	defer func() {
		if !keep {
			<-slot
		}
	}()
	if !freshLogin {
		b.mu.Lock()
		for c := range b.connections {
			if c.id == id && c.revision == s["updatedAt"] && c.fingerprint == s["hostFingerprint"] && c.idle != nil {
				c.idle.Stop()
				c.idle = nil
				keep = true
				b.mu.Unlock()
				return b.lease(c, slot), c.fingerprint, nil
			}
		}
		b.mu.Unlock()
	}
	addr := net.JoinHostPort(str(s, "host"), strconv.FormatInt(s["port"].(int64), 10))
	fp := ""
	cfg := &ssh.ClientConfig{User: str(s, "username"), HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
		fp = ssh.FingerprintSHA256(key)
		if fp != str(s, "hostFingerprint") {
			return errors.New("主机指纹未经确认或与已信任指纹不一致")
		}
		return nil
	}}
	if str(s, "authType") == "key" {
		raw := []byte(str(s, "secret"))
		var signer ssh.Signer
		var e error
		if pw := str(s, "passphrase"); pw != "" {
			signer, e = ssh.ParsePrivateKeyWithPassphrase(raw, []byte(pw))
		} else {
			signer, e = ssh.ParsePrivateKey(raw)
		}
		if e != nil {
			return nil, fp, e
		}
		cfg.Auth = []ssh.AuthMethod{ssh.PublicKeys(signer)}
	} else {
		pw := str(s, "secret")
		cfg.Auth = []ssh.AuthMethod{ssh.Password(pw), ssh.KeyboardInteractive(func(_, _ string, q []string, echo []bool) ([]string, error) {
			answers := make([]string, len(q))
			for i := range q {
				if echo[i] {
					return nil, errors.New("拒绝明文密码提示")
				}
				answers[i] = pw
			}
			return answers, nil
		})}
	}
	timeout := ms(option("SSH_READY_TIMEOUT_MS", 15000))
	dial := net.Dialer{Timeout: timeout, KeepAlive: ms(option("SSH_KEEPALIVE_MS", 15000))}
	raw, e := dial.DialContext(ctx, "tcp", addr)
	if e != nil {
		return nil, fp, e
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	raw.SetDeadline(time.Now().Add(timeout))
	conn, ch, rq, e := ssh.NewClientConn(raw, addr, cfg)
	if e != nil {
		raw.Close()
		return nil, fp, e
	}
	raw.SetDeadline(time.Time{})
	c := &transport{Client: ssh.NewClient(conn, ch, rq), id: id, revision: s["updatedAt"].(int64), name: str(s, "name"), fingerprint: fp}
	b.mu.Lock()
	fresh, e := b.db.Server(id)
	if b.closed || e != nil || fresh["updatedAt"] != s["updatedAt"] {
		b.mu.Unlock()
		c.Client.Close()
		return nil, fp, errors.New("连接配置已变化")
	}
	b.connections[c] = true
	b.mu.Unlock()
	go func() {
		c.Client.Wait()
		b.mu.Lock()
		if c.idle != nil {
			c.idle.Stop()
		}
		delete(b.connections, c)
		b.mu.Unlock()
	}()
	keep = true
	return b.lease(c, slot), fp, nil
}
func quote(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\"'\"'") + "'" }

var envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func script(s, a record, command string) (string, error) {
	var out strings.Builder
	if env, _ := a["env"].(map[string]any); env != nil {
		for k, v := range env {
			val, ok := v.(string)
			if !envKey.MatchString(k) || !ok || strings.IndexByte(val, 0) >= 0 {
				return "", errors.New("非法环境变量")
			}
			fmt.Fprintf(&out, "export %s=%s\n", k, quote(val))
		}
	}
	cwd, ok := a["cwd"].(string)
	if !ok {
		cwd = str(s, "defaultCwd")
	}
	if cwd != "" {
		fmt.Fprintf(&out, "cd -- %s || exit 1\n", quote(cwd))
	}
	out.WriteString(command)
	return out.String(), nil
}

type capture struct {
	head, tail  []byte
	size, limit int
	onWrite     func([]byte)
	pending     []byte
}

// SSH packet boundaries can split a UTF-8 character. Each stream has its own decoder.
func (c *capture) publish(p []byte) {
	if c.onWrite == nil {
		return
	}
	if len(c.pending) > 0 {
		p = append(c.pending, p...)
		c.pending = nil
	}
	end := len(p)
	if end > 0 {
		last := end - 1
		for last > 0 && end-last < utf8.UTFMax && !utf8.RuneStart(p[last]) {
			last--
		}
		if !utf8.FullRune(p[last:]) {
			c.pending = append([]byte(nil), p[last:]...)
			end = last
		}
	}
	if end > 0 {
		c.onWrite(p[:end])
	}
}
func (c *capture) flush() {
	if len(c.pending) > 0 {
		c.onWrite(c.pending)
		c.pending = nil
	}
}

func (c *capture) Write(p []byte) (int, error) {
	n := len(p)
	c.size += n
	c.publish(p)
	h := min(n, c.limit/3-len(c.head))
	c.head = append(c.head, p[:h]...)
	p = p[h:]
	c.tail = append(c.tail, p...)
	if cut := len(c.tail) - (c.limit - c.limit/3); cut > 0 {
		copy(c.tail, c.tail[cut:])
		c.tail = c.tail[:len(c.tail)-cut]
	}
	return n, nil
}
func (c *capture) String() string {
	missing := c.size - len(c.head) - len(c.tail)
	if missing > 0 {
		return fmt.Sprintf("%s\n…[省略 %d 字节]…\n%s", c.head, missing, c.tail)
	}
	return string(c.head) + string(c.tail)
}

type execution struct {
	status, stdout, stderr string
	exit                   any
	duration               int64
	err                    error
}

func (r execution) report(name string) string {
	exit := "null"
	if r.exit != nil {
		exit = fmt.Sprint(r.exit)
	}
	msg := fmt.Sprintf("server: %s\nstatus: %s\nexit_code: %s\nduration_ms: %d", name, r.status, exit, r.duration)
	if r.stdout != "" {
		msg += "\n--- stdout ---\n" + r.stdout
	}
	if r.stderr != "" {
		msg += "\n--- stderr ---\n" + r.stderr
	}
	if r.err != nil {
		msg += "\n" + r.err.Error()
	}
	return msg
}
func (b *Backend) execute(ctx context.Context, t, s, a record, job *task, batch string) (r execution) {
	start := time.Now()
	r.status = "error"
	kind := "exec"
	extra := record{"command": a["command"]}
	if batch != "" {
		kind = "batch"
		extra["batchId"] = batch
	}
	if job != nil {
		kind = "task"
		extra["taskId"] = job.id
	}
	id, e := b.audit(t, s, kind, "exec", extra)
	if e != nil {
		r.err = e
		return
	}
	limit := option("EXEC_MAX_OUTPUT_BYTES", 65536)
	if batch != "" {
		limit = min(limit, 8192)
	}
	out, serr := capture{limit: limit}, capture{limit: limit}
	if job != nil {
		out.onWrite = job.write
		serr.onWrite = job.write
	}
	elevated := false
	defer func() {
		r.duration = time.Since(start).Milliseconds()
		r.stdout = out.String()
		r.stderr = serr.String()
		v := record{"status": r.status, "durationMs": r.duration, "exitCode": r.exit, "stdoutBytes": out.size, "stderrBytes": serr.size, "summary": brief(r.stdout + " " + r.stderr), "usedSudo": elevated && r.status != "blocked"}
		if r.err != nil {
			v["error"] = r.err.Error()
		}
		if e := b.db.FinishAudit(id, v); e != nil {
			r.err = e
			r.status = "error"
		}
	}()
	if e = b.guard(s, str(a, "command"), batch != ""); e != nil {
		r.status = "blocked"
		r.err = e
		return
	}
	command, elevated, e := commandForServer(s, str(a, "command"), batch != "")
	if e != nil {
		r.err = e
		return
	}
	program, e := script(s, a, command)
	if e != nil {
		r.err = e
		return
	}
	c, _, e := b.connect(ctx, s, false)
	if e != nil {
		r.err = e
		return
	}
	defer c.release()
	// A peer may authenticate successfully but never acknowledge a session channel.
	handshake := time.AfterFunc(ms(option("SSH_READY_TIMEOUT_MS", 15000)), c.close)
	defer handshake.Stop()
	dur := option("EXEC_DEFAULT_TIMEOUT_MS", 60000)
	maximum := option("EXEC_MAX_TIMEOUT_MS", 600000)
	if job != nil {
		maximum = option("TASK_MAX_RUNTIME_MS", 21600000)
		dur = maximum
	}
	sess, e := c.NewSession()
	if e != nil {
		r.err = e
		return
	}
	defer sess.Close()
	stdin, e := sess.StdinPipe()
	if e != nil {
		r.err = e
		return
	}
	errPipe, e := sess.StderrPipe()
	if e != nil {
		r.err = e
		return
	}
	sess.Stdout = &out
	// Keep the password exchange outside the caller's shell. Only sudo -v can read it.
	nonce, _ := store.RandomToken(20)
	authMark := "MCP_AUTH_" + nonce
	ready := "MCP_READY_" + nonce
	launch := "exec /bin/sh -c " + quote(program) + " </dev/null"
	if batch != "" {
		launch = "uid=$(/usr/bin/id -u) && test \"$uid\" -gt 0 || { echo '批量作业需要非 root 账户' >&2; exit 126; }; exec /usr/bin/setpriv --no-new-privs --inh-caps=-all --ambient-caps=-all -- /bin/sh -c " + quote(program) + " </dev/null"
	}
	if elevated {
		// An explicit initial timestamp reset must precede credential validation.
		preflight := ""
		cmd := command
		if rest, ok := strings.CutPrefix(strings.TrimSpace(cmd), "sudo -k;"); ok {
			preflight = "/usr/bin/sudo -k\n"
			program = strings.TrimSuffix(program, cmd) + rest
		}
		launch = preflight + "LC_ALL=C /usr/bin/sudo -S -p " + quote(authMark+"\n") + " -v || exit 1\nprintf '%s\\n' " + quote(ready) + " >&2\nexec /bin/sh -c " + quote("sudo() { command /usr/bin/sudo -n \"$@\"; }\n"+program+"\nexit $?") + " </dev/null"
	}
	// sshd gives the command its own process group. Report only the wrapper's PID.
	launch = "printf '%s\\n' \"$$\" >&2\n" + launch
	if elevated && flag(s, "defaultSudo") && batch == "" {
		launch = sudoTerminal(launch)
	}
	if e = sess.Start("exec /bin/sh -c " + quote(launch)); e != nil {
		r.err = e
		return
	}
	reader := bufio.NewReader(errPipe)
	stop := context.AfterFunc(ctx, func() { sess.Signal(ssh.SIGTERM); sess.Close() })
	defer stop()
	line, e := reader.ReadString('\n')
	pid, _ := strconv.Atoi(strings.TrimSpace(line))
	handshake.Stop()
	if e != nil || pid <= 1 {
		r.err = errors.New("远端进程启动失败")
		return
	}
	if elevated {
		e = b.authenticate(ctx, t, s, a, job, reader, stdin, authMark, ready)
		if e != nil {
			r.err = e
			return
		}
	}
	stdin.Close()
	drained := make(chan struct{})
	go func() { io.Copy(&serr, reader); close(drained) }()
	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()
	timer := time.NewTimer(ms(min(max(integer(a, "timeout_ms", dur), 1000), maximum)))
	defer timer.Stop()
	select {
	case e = <-done:
		if ctx.Err() != nil {
			r.status = "killed"
			r.err = ctx.Err()
			killGroup(c, pid)
		} else if e == nil {
			r.status = "ok"
			r.exit = 0
		} else {
			var ex *ssh.ExitError
			if errors.As(e, &ex) {
				r.exit = ex.ExitStatus()
			}
			r.err = e
		}
	case <-ctx.Done():
		r.status = "killed"
		r.err = ctx.Err()
		killGroup(c, pid)
		sess.Close()
		<-done
	case <-timer.C:
		r.status = "timeout"
		r.err = errors.New("执行超时")
		killGroup(c, pid)
		sess.Close()
		<-done
	}
	<-drained
	out.flush()
	serr.flush()
	return
}
func killGroup(c *connection, pid int) {
	ss, e := c.NewSession()
	if e != nil {
		return
	}
	defer ss.Close()
	timer := time.AfterFunc(4*time.Second, func() { ss.Close() })
	defer timer.Stop()
	ss.Run(fmt.Sprintf("/bin/kill -TERM -- -%d 2>/dev/null; sleep 1; /bin/kill -KILL -- -%d 2>/dev/null; true", pid, pid))
}
func (b *Backend) authenticate(ctx context.Context, t, s, a record, job *task, r *bufio.Reader, w io.Writer, marker, ready string) error {
	saved := str(s, "sudoPassword")
	attempt := 0
	for {
		line, e := r.ReadString('\n')
		if e != nil {
			return errors.New("sudo 验证失败")
		}
		line = strings.TrimSpace(line)
		if line == ready {
			return nil
		}
		if !strings.HasSuffix(line, marker) {
			continue
		}
		pw := saved
		saved = ""
		if pw == "" {
			reason := "执行操作需要 sudo 密码"
			if attempt > 0 {
				reason = "密码被拒绝，请重试"
			}
			pw, e = b.password(ctx, s, a, job, reason)
			if e != nil {
				return e
			}
		}
		attempt++
		if _, e = io.WriteString(w, pw+"\n"); e != nil {
			return e
		}
	}
}
