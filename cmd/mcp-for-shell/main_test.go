package main

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// Exercise the public listener, TLS and route precedence with no external runtime.
func TestHTTPSPanelAndPrivateRoutes(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	root := t.TempDir()
	write := func(rel string, data []byte) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("web/dist/index.html", []byte("panel-index"))
	write("web/dist/assets/app.js", []byte("panel-asset"))
	tlsFixture := httptest.NewTLSServer(http.NotFoundHandler())
	pair := tlsFixture.TLS.Certificates[0]
	client := tlsFixture.Client()
	tlsFixture.Close()
	client.Timeout = 2 * time.Second
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	write("server/cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}))
	write("key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}))
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	base := fmt.Sprintf("https://127.0.0.1:%d", port)
	for k, v := range map[string]string{
		"HOST": "127.0.0.1", "PORT": strconv.Itoa(port), "TLS_ENABLED": "true", "TLS_CERT": "cert.pem",
		"TLS_KEY": "key.pem", "PUBLIC_URL": base, "MASTER_KEY": "", "DATA_DIR": filepath.Join(root, "db"),
		"ADMIN_PASSWORD": "fixture-password", "ADMIN_USERNAME": "fixture", "SESSION_TTL_HOURS": "12", "AUDIT_RETAIN_DAYS": "180", "FILE_MAX_WRITE_BYTES": "5242880",
	} {
		t.Setenv(k, v)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- run(ctx, root, "") }()
	defer func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("backend did not shut down")
		}
	}()
	deadline := time.Now().Add(15 * time.Second)
	for {
		res, err := client.Get(base + "/healthz")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("TLS service did not start:", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, tc := range []struct {
		route  string
		status int
		body   string
	}{
		{"/", 200, "panel-index"}, {"/sudo/example", 200, "panel-index"}, {"/assets/app.js", 200, "panel-asset"},
		{"/api/auth/me", 401, ""}, {"/mcp", 401, ""}, {"/internal/overview", 404, ""}, {"/mcp/missing", 404, ""},
	} {
		res, err := client.Get(base + tc.route)
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(res.Body)
		res.Body.Close()
		if readErr != nil || res.StatusCode != tc.status || (tc.body != "" && string(data) != tc.body) {
			t.Errorf("%s: got %d, %q, %v", tc.route, res.StatusCode, data, readErr)
		}
	}
}
