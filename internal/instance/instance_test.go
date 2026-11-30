package instance

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestExclusiveAndReusable(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "fixture #1")
	if err := os.Mkdir(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	first, err := Acquire(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if second, err := Acquire(dataDir); !errors.Is(err, ErrInUse) {
		if second != nil {
			second.Close()
		}
		t.Fatalf("duplicate acquisition: %v", err)
	}
	unrelated, err := Acquire(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	unrelated.Close()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := Acquire(dataDir)
	if err != nil {
		t.Fatalf("reacquire: %v", err)
	}
	next.Close()
}

func TestStandaloneNodeAndGoExcludeEachOther(t *testing.T) {
	root := os.Getenv("MCP_LEGACY_ROOT")
	if root == "" {
		t.Skip("set MCP_LEGACY_ROOT for legacy lock interoperability")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node 24+ required for Node lock interoperability")
	}
	version, err := exec.Command(node, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	major, _ := strconv.Atoi(strings.Split(strings.TrimPrefix(string(version), "v"), ".")[0])
	if major < 24 {
		t.Skip("original backend requires Node 24+")
	}
	root, err = filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	nodeCommand := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, node, args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "DATA_DIR="+dir, "MASTER_KEY=", "HOST=127.0.0.1", "PORT=0", "TLS_ENABLED=false", "ADMIN_PASSWORD=fixture")
		return cmd
	}
	goLock, err := Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer goLock.Close()
	blocked, err := nodeCommand("server/src/index.ts").CombinedOutput()
	if err == nil || !strings.Contains(string(blocked), ErrInUse.Error()) {
		t.Fatalf("second Node entrypoint: %v: %s", err, blocked)
	}
	for _, name := range []string{"master.key", "mcp-shell.db"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("contending Node performed startup work: %s: %v", name, err)
		}
	}
	if err := goLock.Close(); err != nil {
		t.Fatal(err)
	}

	// Hold the same lock as the public Node entrypoint without starting a listener.
	child := nodeCommand("--input-type=module", "-e", "await import('./server/src/instance.ts'); process.stdout.write('locked\\n'); process.stdin.resume()")
	var diagnostics bytes.Buffer
	child.Stderr = &diagnostics
	input, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if child.ProcessState == nil {
			child.Process.Kill()
			child.Wait()
		}
	}()
	line, err := bufio.NewReader(output).ReadString('\n')
	if err != nil || line != "locked\n" {
		child.Process.Kill()
		child.Wait()
		t.Fatalf("Node lock handshake: %v %q %s", err, line, diagnostics.String())
	}
	if other, err := Acquire(dir); !errors.Is(err, ErrInUse) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("Go accepted active Node owner: %v", err)
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait()
	afterKill, err := Acquire(dir)
	if err != nil {
		t.Fatalf("Node crash left lock: %v", err)
	}
	afterKill.Close()
}
