package backend

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/pkg/sftp"
	"io"
	"mcp-for-shell/internal/store"
	"os"
	"path"
	"slices"
	"strings"
	"time"
)

type denied string

func (d denied) Error() string { return string(d) }

type paths struct {
	cwd     string
	blocked []string
}

func (p paths) allow(name string, tree bool) error {
	for _, raw := range p.blocked {
		if raw == "" {
			continue
		}
		prefix := path.Clean(raw)
		if prefix == "/" || name == prefix || strings.HasPrefix(name, prefix+"/") || tree && (name == "/" || strings.HasPrefix(prefix, name+"/")) {
			return denied("路径被策略禁止访问：" + name)
		}
	}
	return nil
}
func (p paths) absolute(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", denied("路径无效")
	}
	if path.IsAbs(raw) {
		return path.Clean(raw), nil
	}
	return path.Join("/", p.cwd, raw), nil
}

// Resolve existing ancestors even for files which are about to be created.
func (p paths) check(c *sftp.Client, name string, tree bool) error {
	if err := p.allow(name, tree); err != nil {
		return err
	}
	current := name
	for {
		_, err := c.Lstat(current)
		if err == nil {
			real, err := c.RealPath(current)
			if err != nil {
				return err
			}
			suffix := strings.TrimPrefix(name, current)
			resolved := path.Join(real, suffix)
			return p.allow(resolved, tree)
		}
		if !os.IsNotExist(err) || current == "/" {
			return err
		}
		current = path.Dir(current)
	}
}
func (b *Backend) fileClient(ctx context.Context, t, s record, display string, elevated bool) (*sftp.Client, func(), error) {
	c, _, e := b.connect(ctx, s, false)
	if e != nil {
		return nil, nil, e
	}
	stop := context.AfterFunc(ctx, c.close)
	cleanup := func() { stop(); c.close() }
	if !elevated {
		client, err := sftp.NewClient(c.Client)
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		return client, func() { client.Close(); stop(); c.release() }, nil
	}
	session, e := c.NewSession()
	if e != nil {
		cleanup()
		return nil, nil, e
	}
	in, e := session.StdinPipe()
	if e != nil {
		cleanup()
		return nil, nil, e
	}
	out, e := session.StdoutPipe()
	if e != nil {
		cleanup()
		return nil, nil, e
	}
	stderr, e := session.StderrPipe()
	if e != nil {
		cleanup()
		return nil, nil, e
	}
	nonce, e := store.RandomToken(20)
	if e != nil {
		cleanup()
		return nil, nil, e
	}
	marker := "MCP_AUTH_" + nonce
	ready := "MCP_READY_" + nonce
	// Use a fixed subsystem path and pass file contents only through SFTP packets.
	program := "LC_ALL=C /usr/bin/sudo -S -p " + quote(marker+"\n") + " -v || exit 1\nfor s in /usr/lib/openssh/sftp-server /usr/libexec/openssh/sftp-server /usr/lib/ssh/sftp-server; do if test -x \"$s\"; then printf '%s\\n' " + quote(ready) + " >&2; /usr/bin/sudo -n -- \"$s\"; exit $?; fi; done; exit 127"
	if e = session.Start("exec /bin/sh -c " + quote(program)); e != nil {
		cleanup()
		return nil, nil, e
	}
	reader := bufio.NewReader(stderr)
	if e = b.authenticate(ctx, t, s, record{"command": display}, nil, reader, in, marker, ready); e != nil {
		cleanup()
		return nil, nil, e
	}
	go io.Copy(io.Discard, reader)
	client, e := sftp.NewClientPipe(out, in)
	if e != nil {
		cleanup()
		return nil, nil, e
	}
	return client, func() { client.Close(); session.Close(); stop(); c.release() }, nil
}
func kind(m os.FileMode) string {
	switch {
	case m.IsRegular():
		return "file"
	case m.IsDir():
		return "dir"
	case m&os.ModeSymlink != 0:
		return "symlink"
	default:
		return "other"
	}
}
func readData(c *sftp.Client, name string, limit int) ([]byte, int64, error) {
	st, e := c.Stat(name)
	if e != nil {
		return nil, 0, e
	}
	if !st.Mode().IsRegular() {
		return nil, 0, errors.New("仅支持读取普通文件")
	}
	f, e := c.Open(name)
	if e != nil {
		return nil, 0, e
	}
	defer f.Close()
	v, e := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	return v, st.Size(), e
}
func atomicFile(c *sftp.Client, target string, r io.Reader, mode os.FileMode, existing bool) error {
	key, e := store.RandomToken(15)
	if e != nil {
		return e
	}
	tmp := path.Join(path.Dir(target), ".mcp-"+key)
	f, e := c.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if e != nil {
		return e
	}
	defer c.Remove(tmp)
	if e = f.Chmod(mode.Perm()); e == nil {
		_, e = io.Copy(f, r)
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if existing {
		if _, ok := c.HasExtension("posix-rename@openssh.com"); !ok {
			return errors.New("服务器不支持原子覆盖")
		}
		return c.PosixRename(tmp, target)
	}
	return c.Rename(tmp, target)
}
func (b *Backend) fileTool(ctx context.Context, t, s record, tool string, a record) (result string, err error) {
	cfg, e := b.policy()
	if e != nil {
		return "", e
	}
	p := paths{str(s, "defaultCwd"), append(slices.Clone(cfg.BlockedPaths), stringsOf(s, "blockedPaths")...)}
	key := "path"
	if tool == "move_path" {
		key = "from"
	}
	name, e := p.absolute(str(a, key))
	if e != nil {
		return "", e
	}
	read := tool == "ssh_read_file" || tool == "list_dir" || tool == "stat_path"
	elevated := flag(a, "use_sudo")
	id, e := b.audit(t, s, "file", tool, record{"path": name})
	if e != nil {
		return "", e
	}
	start := time.Now()
	defer func() {
		v := record{"status": "ok", "durationMs": time.Since(start).Milliseconds(), "usedSudo": elevated}
		if err != nil {
			v["status"] = "error"
			var d denied
			if errors.As(err, &d) {
				v["status"] = "blocked"
			}
			v["error"] = err.Error()
		}
		if e := b.db.FinishAudit(id, v); e != nil {
			err = e
		}
	}()
	if flag(s, "readonly") && (!read || elevated) {
		return "", denied("只读服务器禁止写入和提权")
	}
	tree := tool == "move_path" || tool == "remove_path" && flag(a, "recursive")
	if e = p.allow(name, tree); e != nil {
		return "", e
	}
	ctx, cancel := context.WithTimeout(ctx, ms(option("EXEC_MAX_TIMEOUT_MS", 600000)+option("SUDO_PROMPT_TIMEOUT_MS", 300000)))
	defer cancel()
	if !read {
		value, _ := b.fileWrites.LoadOrStore(s["id"], make(chan struct{}, 1))
		lock := value.(chan struct{})
		select {
		case lock <- struct{}{}:
			defer func() { <-lock }()
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	c, closeClient, e := b.fileClient(ctx, t, s, tool+" "+name, elevated)
	if e != nil {
		return "", e
	}
	defer closeClient()
	if e = p.check(c, name, tree); e != nil {
		return "", e
	}
	limit := option("FILE_MAX_WRITE_BYTES", 5242880)
	switch tool {
	case "list_dir":
		list, e := c.ReadDir(name)
		if e != nil {
			return "", e
		}
		lines := []string{}
		for _, v := range list {
			lines = append(lines, fmt.Sprintf("%-7s %04o %10d %s %s", kind(v.Mode()), v.Mode().Perm(), v.Size(), v.ModTime().UTC().Format(time.RFC3339), v.Name()))
		}
		if len(lines) == 0 {
			return "(空目录)", nil
		}
		return strings.Join(lines, "\n"), nil
	case "stat_path":
		v, e := c.Lstat(name)
		if e != nil {
			return "", e
		}
		row := record{"path": name, "type": kind(v.Mode()), "size": v.Size(), "mode": fmt.Sprintf("%04o", v.Mode().Perm()), "mtime": v.ModTime().UnixMilli()}
		if st, ok := v.Sys().(*sftp.FileStat); ok {
			row["uid"] = st.UID
			row["gid"] = st.GID
			row["atime"] = int64(st.Atime) * 1000
		}
		return jsonText(row), nil
	case "ssh_read_file":
		return readLines(c, name, integer(a, "offset", 1), integer(a, "limit", 0), option("FILE_MAX_READ_BYTES", 2097152))
	case "ssh_write_file", "ssh_edit_file":
		val := str(a, "content")
		if len(val) > limit {
			return "", errors.New("内容超过写入上限")
		}
		st, e := c.Lstat(name)
		exists := e == nil
		if !exists && !os.IsNotExist(e) {
			return "", e
		}
		mode := os.FileMode(0600)
		if exists {
			if !st.Mode().IsRegular() {
				return "", errors.New("仅支持写入普通文件")
			}
			mode = st.Mode()
		}
		if tool == "ssh_edit_file" {
			d, _, e := readData(c, name, limit)
			if e != nil {
				return "", e
			}
			if len(d) > limit || bytes.IndexByte(d, 0) >= 0 {
				return "", errors.New("文件过大或为二进制")
			}
			old := str(a, "old_text")
			n := strings.Count(string(d), old)
			if n == 0 || n > 1 && !flag(a, "replace_all") {
				return "", fmt.Errorf("old_text 匹配 %d 处", n)
			}
			replacement := str(a, "new_text")
			if len(replacement) > len(old) && n > (limit-len(d))/(len(replacement)-len(old)) {
				return "", errors.New("内容超过写入上限")
			}
			val = strings.ReplaceAll(string(d), old, replacement)
		}
		op := str(a, "mode")
		if op == "create" && exists {
			return "", errors.New("文件已存在")
		}
		if flag(a, "backup") && exists {
			bak := name + ".bak"
			if e = p.check(c, bak, false); e != nil {
				return "", e
			}
			backupSt, be := c.Lstat(bak)
			if be != nil && !os.IsNotExist(be) {
				return "", be
			}
			if be == nil && !backupSt.Mode().IsRegular() {
				return "", errors.New("备份目标类型无效")
			}
			src, e := c.Open(name)
			if e != nil {
				return "", e
			}
			e = atomicFile(c, bak, src, mode, be == nil)
			src.Close()
			if e != nil {
				return "", e
			}
		}
		if op == "append" && exists {
			f, e := c.OpenFile(name, os.O_APPEND|os.O_WRONLY)
			if e != nil {
				return "", e
			}
			_, e = io.WriteString(f, val)
			closeErr := f.Close()
			if e == nil {
				e = closeErr
			}
			return "已追加 " + name, e
		}
		e = atomicFile(c, name, strings.NewReader(val), mode, exists)
		return fmt.Sprintf("已写入 %s（%d 字节）", name, len(val)), e
	case "make_dir":
		recursive, ok := a["recursive"].(bool)
		if !ok || recursive {
			e = c.MkdirAll(name)
		} else {
			e = c.Mkdir(name)
		}
		return "已创建目录 " + name, e
	case "remove_path":
		if name == "/" {
			return "", denied("禁止删除根目录")
		}
		st, e := c.Lstat(name)
		if e != nil {
			return "", e
		}
		if st.IsDir() {
			if flag(a, "recursive") {
				e = c.RemoveAll(name)
			} else {
				e = c.RemoveDirectory(name)
			}
		} else {
			e = c.Remove(name)
		}
		return "已删除 " + name, e
	case "move_path":
		to, e := p.absolute(str(a, "to"))
		if e == nil {
			e = p.check(c, to, true)
		}
		if e != nil {
			return "", e
		}
		return "已移动 " + name + " → " + to, c.Rename(name, to)
	default:
		return "", errors.New("未知文件操作")
	}
}
func readLines(c *sftp.Client, name string, offset, count, limit int) (string, error) {
	st, err := c.Stat(name)
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("仅支持读取普通文件")
	}
	if st.Size() <= int64(limit) {
		data, _, err := readData(c, name, limit)
		if err != nil {
			return "", err
		}
		if len(data) <= limit {
			if bytes.IndexByte(data[:min(8000, len(data))], 0) >= 0 {
				return fmt.Sprintf("%s 是二进制文件（%d 字节），不返回内容", name, len(data)), nil
			}
			lines := strings.Split(string(data), "\n")
			end := len(lines)
			start := min(offset-1, end)
			if count > 0 {
				end = start + min(count, end-start)
			}
			note := ""
			if end < len(lines) {
				note = "\nnote: 未读完，可用 offset 继续读取"
			}
			return fmt.Sprintf("path: %s\nsize: %d\nlines: %d-%d / %d%s\n--- content ---\n%s", name, len(data), offset, end, len(lines), note, strings.Join(lines[start:end], "\n")), nil
		}
	}
	f, err := c.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	rd := bufio.NewReader(f)
	line := 1
	var out bytes.Buffer
	truncated := false
	end := offset - 1
	atStart := true
	for {
		part, prefix, e := rd.ReadLine()
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", e
		}
		if bytes.IndexByte(part, 0) >= 0 {
			return fmt.Sprintf("%s 是二进制文件（%d 字节），不返回内容", name, st.Size()), nil
		}
		if line >= offset {
			if count > 0 && line-offset >= count {
				truncated = true
				break
			}
			if atStart && line > offset {
				out.WriteByte('\n')
			}
			available := max(0, limit-out.Len())
			out.Write(part[:min(available, len(part))])
			end = line
			if len(part) > available {
				truncated = true
				break
			}
		}
		atStart = !prefix
		if !prefix {
			line++
		}
	}
	note := ""
	if truncated {
		note = "\nnote: 未读完，可用 offset 继续读取"
	}
	return fmt.Sprintf("path: %s\nsize: %d\nlines: %d-%d%s\n--- content ---\n%s", name, st.Size(), offset, end, note, out.String()), nil
}
