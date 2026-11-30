package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"mcp-for-shell/internal/backend"
	"mcp-for-shell/internal/config"
	"mcp-for-shell/internal/instance"
	"mcp-for-shell/internal/mcpauth"
	"mcp-for-shell/internal/panel"
	"mcp-for-shell/internal/store"
)

func main() {
	root := flag.String("root", ".", "service directory for configuration, data and optional web/dist")
	envFile := flag.String("env-file", ".env", "optional environment file relative to the project root (empty disables loading)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *root, *envFile); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, root, envFile string) error {
	c, err := config.Load(root, envFile)
	if err != nil {
		return err
	}
	// Acquire the public port before any database maintenance. A second copy
	// launched on the same endpoint must not mark live audit records interrupted.
	listener, err := net.Listen("tcp", c.Addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	if c.TLS {
		pair, err := tls.LoadX509KeyPair(c.Cert, c.Key)
		if err != nil {
			return err
		}
		listener = tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12})
	}
	if err := os.MkdirAll(c.DataDir, 0700); err != nil {
		return err
	}
	owner, err := instance.Acquire(c.DataDir)
	if err != nil {
		return err
	}
	defer owner.Close()
	key, err := store.LoadMasterKey(c.DataDir, os.Getenv("MASTER_KEY"))
	if err != nil {
		return err
	}
	db, err := store.Open(filepath.Join(c.DataDir, "mcp-shell.db"), key)
	if err != nil {
		return err
	}
	defer db.Close()
	runtime := backend.New(ctx, db, c.PublicURL, c.MaxBody)
	defer runtime.Close()
	if err := db.MarkInterrupted(); err != nil {
		return err
	}
	if err := db.Prune(c.RetainDays); err != nil {
		return err
	}
	mux := http.NewServeMux()
	api := panel.New(panel.Options{
		Store: db, PublicURL: c.PublicURL, TLS: c.TLS, TrustProxy: c.TrustProxy,
		SessionTTL: c.SessionTTL, SessionCookieName: c.SessionCookieName, MaxBodyBytes: c.MaxBody, Runtime: runtime, RuntimeOverview: runtime.Overview,
		CloseTokenSessions: runtime.CloseTokenSessions, RetireServer: runtime.RetireServer, ValidatePatterns: runtime.ValidatePatterns,
	})
	mux.Handle("/api/", api)
	mux.Handle("/mcp", mcpauth.Wrapper(runtime, db))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	assets, err := os.OpenRoot(filepath.Join(c.Root, "web", "dist"))
	if err == nil {
		defer assets.Close()
		mux.Handle("/", static(assets))
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	generated, err := panel.EnsureAdmin(db, c.Admin, c.Password)
	if err != nil {
		return err
	}
	if generated != "" {
		log.Printf("created admin account %q with generated password: %s (change it in the panel)", c.Admin, generated)
	}
	server := &http.Server{Handler: http.MaxBytesHandler(mux, c.MaxBody), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	log.Printf("MCP endpoint: %s/mcp   panel: %s/", c.PublicURL, c.PublicURL)
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	var failure error
serve:
	for {
		select {
		case <-ctx.Done():
			break serve
		case err := <-done:
			if !errors.Is(err, http.ErrServerClosed) {
				failure = err
			}
			break serve
		case <-ticker.C:
			if err := db.Prune(c.RetainDays); err != nil {
				log.Printf("prune audit records: %v", err)
			}
		}
	}
	stop, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	// Release MCP streams and wait for SSH jobs before closing their audit store.
	shutdown := make(chan error, 1)
	go func() { shutdown <- server.Shutdown(stop) }()
	runtime.Close()
	if err := <-shutdown; err != nil {
		server.Close()
		if failure == nil {
			failure = err
		}
	}
	return failure
}

func static(root *os.Root) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/mcp") || strings.HasPrefix(r.URL.Path, "/internal/") {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		}
		if !fs.ValidPath(name) || strings.Contains(name, "\\") {
			http.NotFound(w, r)
			return
		}
		f, err := root.Open(name)
		if errors.Is(err, os.ErrNotExist) {
			f, err = root.Open("index.html")
		}
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, info.Name(), info.ModTime(), f)
	})
}
