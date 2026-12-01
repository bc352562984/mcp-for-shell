package backend

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// A disposable SSH server whose host key can rotate. Count authentication
// attempts to prove that untrusted and mismatched hosts receive no password.
func fingerprintSSHFixture(t *testing.T) (int, string, func() string, *atomic.Int32) {
	t.Helper()
	var cfg atomic.Pointer[ssh.ServerConfig]
	var attempts atomic.Int32
	rotate := func() string {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := ssh.NewSignerFromKey(private)
		if err != nil {
			t.Fatal(err)
		}
		c := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			attempts.Add(1)
			if string(password) != "fixture-password" {
				return nil, errors.New("fixture password rejected")
			}
			return nil, nil
		}}
		c.AddHostKey(signer)
		cfg.Store(c)
		return ssh.FingerprintSHA256(signer.PublicKey())
	}
	fp := rotate()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer raw.Close()
				raw.SetDeadline(time.Now().Add(5 * time.Second))
				conn, channels, requests, err := ssh.NewServerConn(raw, cfg.Load())
				if err != nil {
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(requests)
				go func() {
					for ch := range channels {
						ch.Reject(ssh.Prohibited, "fixture accepts no channels")
					}
				}()
				conn.Wait()
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, fp, rotate, &attempts
}

func TestMCPServerFingerprintLifecycle(t *testing.T) {
	f := newServerEnvironmentFixture(t)
	port, fp, rotate, attempts := fingerprintSSHFixture(t)
	admin := f.client(t, nil, []string{"manage_servers", "trust_server_fingerprint"})
	manageOnly := f.client(t, nil, []string{"manage_servers"})
	defaultClient := f.client(t, nil, nil)
	for _, tc := range []struct {
		tool string
		want bool
	}{
		{"test_server", true}, {"trust_server_fingerprint", false},
	} {
		tools, err := manageOnly.ListTools(f.ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, tool := range tools.Tools {
			found = found || tool.Name == tc.tool
		}
		if found != tc.want {
			t.Fatalf("management token discovery of %s = %v", tc.tool, found)
		}
	}
	args := record{"name": "fingerprint-fixture", "host": "127.0.0.1", "port": port, "username": "fixture", "auth_type": "password", "secret": "fixture-password"}
	added := f.mustCall(t, admin, "add_server", args)
	if added["hostFingerprint"] != nil {
		t.Fatal("registration silently trusted a host key")
	}
	target := record{"name": "fingerprint-fixture"}
	tested := f.mustCall(t, manageOnly, "test_server", target)
	if tested["fingerprint"] != fp || tested["status"] != "untrusted" || tested["ok"] != false || attempts.Load() != 0 {
		t.Fatalf("untrusted probe = %v; auth attempts = %d", tested, attempts.Load())
	}
	confirm := record{"name": "fingerprint-fixture", "fingerprint": fp}
	if _, err := f.call(manageOnly, "trust_server_fingerprint", confirm); err == nil {
		t.Fatal("management-only token could set trust")
	}
	if _, err := f.call(defaultClient, "test_server", target); err == nil {
		t.Fatal("default token could use management probe")
	}
	scoped := f.client(t, []string{"other-server"}, []string{"manage_servers", "trust_server_fingerprint"})
	if _, err := f.call(scoped, "test_server", target); err == nil {
		t.Fatal("out-of-scope probe succeeded")
	}
	if _, err := f.call(scoped, "trust_server_fingerprint", confirm); err == nil {
		t.Fatal("out-of-scope trust succeeded")
	}
	wrong := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	if _, err := f.call(admin, "trust_server_fingerprint", record{"name": "fingerprint-fixture", "fingerprint": wrong}); err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatalf("wrong fingerprint accepted: %v", err)
	}
	s, err := f.db.Server(int64(added["id"].(float64)))
	if err != nil || s["hostFingerprint"] != nil || attempts.Load() != 0 {
		t.Fatalf("failed confirmation changed pin or sent password: %v", err)
	}
	trusted := f.mustCall(t, admin, "trust_server_fingerprint", confirm)
	if trusted["trusted"] != fp || trusted["status"] != "trusted" || attempts.Load() != 0 {
		t.Fatalf("first pin result = %v, auth attempts = %d", trusted, attempts.Load())
	}
	tested = f.mustCall(t, admin, "test_server", target)
	if tested["ok"] != true || tested["matches"] != true || tested["status"] != "verified" || attempts.Load() != 1 {
		t.Fatalf("verified test = %v; auth attempts = %d", tested, attempts.Load())
	}
	newFP := rotate()
	tested = f.mustCall(t, admin, "test_server", target)
	if tested["fingerprint"] != newFP || tested["trusted"] != fp || tested["status"] != "mismatch" || tested["ok"] != false || attempts.Load() != 1 {
		t.Fatalf("changed host key probe = %v; auth attempts = %d", tested, attempts.Load())
	}
	if _, err := f.call(admin, "trust_server_fingerprint", record{"name": "fingerprint-fixture", "fingerprint": newFP}); err == nil {
		t.Fatal("MCP replaced an existing pin")
	}
	s, err = f.db.Server(int64(added["id"].(float64)))
	if err != nil || s["hostFingerprint"] != fp {
		t.Fatalf("existing pin changed: %v", err)
	}
}

func TestPinInitialFingerprintRejectsChangedInventory(t *testing.T) {
	f := newServerEnvironmentFixture(t)
	s, err := f.db.CreateServer(record{"name": "pin-cas", "host": "192.0.2.1", "username": "fixture", "authType": "password"})
	if err != nil {
		t.Fatal(err)
	}
	id := s["id"].(int64)
	if _, err := f.db.DB.Exec("UPDATE servers SET host=? WHERE id=?", "192.0.2.2", id); err != nil {
		t.Fatal(err)
	}
	fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	ok, err := f.db.PinInitialFingerprint(id, str(s, "name"), str(s, "host"), s["port"].(int64), s["updatedAt"].(int64), fp)
	if err != nil || ok {
		t.Fatalf("stale host pin succeeded: %v", err)
	}
	updated, err := f.db.Server(id)
	if err != nil || updated["hostFingerprint"] != nil {
		t.Fatalf("stale host pin persisted: %v", err)
	}
}
