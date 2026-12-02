// Package panel serves the HTTP API used by the bundled Vue administration panel.
package panel

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
	"sync"
	"time"

	"mcp-for-shell/internal/store"
)

type Options struct {
	Store              *store.Store
	PublicURL          string
	TLS                bool
	TrustProxy         bool
	SessionTTL         time.Duration
	SessionCookieName  string
	MaxBodyBytes       int64
	Runtime            http.Handler
	RuntimeOverview    func(*http.Request) (map[string]any, error)
	RetireServer       func(int64) error
	CloseTokenSessions func(int64) error
	ValidatePatterns   func([]string) error
}

type panel struct {
	Options
	mu          sync.Mutex
	sessions    map[string]time.Time
	attempts    map[string]loginAttempt
	nextCleanup time.Time
}

// New returns a handler mounted under /api/ without stripping the path prefix.
func New(opts Options) http.Handler {
	if opts.SessionCookieName == "" {
		opts.SessionCookieName = cookieName
	}
	if opts.SessionTTL == 0 {
		opts.SessionTTL = 12 * time.Hour
	}
	if opts.MaxBodyBytes == 0 {
		opts.MaxBodyBytes = 11 << 20
	}
	p := &panel{Options: opts, sessions: make(map[string]time.Time), attempts: make(map[string]loginAttempt)}
	protected := http.NewServeMux()
	protected.HandleFunc("GET /api/auth/me", p.me)
	protected.HandleFunc("POST /api/auth/password", p.password)
	protected.HandleFunc("GET /api/overview", p.overview)
	protected.HandleFunc("GET /api/environments", p.environments)
	protected.HandleFunc("GET /api/environments/{id}", p.environment)
	protected.HandleFunc("PUT /api/environments/order", p.reorderEnvironments)
	protected.HandleFunc("POST /api/environments", p.saveEnvironment)
	protected.HandleFunc("PUT /api/environments/{id}", p.saveEnvironment)
	protected.HandleFunc("DELETE /api/environments/{id}", p.deleteEnvironment)
	protected.HandleFunc("GET /api/servers", p.servers)
	protected.HandleFunc("GET /api/servers/names", p.serverNames)
	protected.HandleFunc("GET /api/servers/{id}", p.server)
	protected.HandleFunc("POST /api/servers", p.saveServer)
	protected.HandleFunc("PUT /api/servers/{id}", p.saveServer)
	protected.HandleFunc("PATCH /api/servers/{id}/environment", p.moveServer)
	protected.HandleFunc("DELETE /api/servers/{id}", p.deleteServer)
	protected.HandleFunc("POST /api/servers/{id}/trust", p.trust)
	protected.HandleFunc("GET /api/tokens", p.tokens)
	protected.HandleFunc("GET /api/tokens/{id}", p.token)
	protected.HandleFunc("GET /api/tokens/{id}/servers", p.tokenServers)
	protected.HandleFunc("POST /api/tokens", p.saveToken)
	protected.HandleFunc("PUT /api/tokens/{id}", p.saveToken)
	protected.HandleFunc("DELETE /api/tokens/{id}", p.dropToken)
	protected.HandleFunc("POST /api/tokens/{id}/revoke", p.dropToken)
	protected.HandleFunc("GET /api/tools", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, catalog) })
	protected.HandleFunc("GET /api/policy", p.policy)
	protected.HandleFunc("PUT /api/policy", p.policy)
	protected.HandleFunc("GET /api/audit", p.audit)
	protected.HandleFunc("GET /api/audit/export.csv", p.audit)
	protected.HandleFunc("DELETE /api/audit/{id}", p.deleteAudit)
	protected.HandleFunc("POST /api/audit/delete", p.deleteAudit)
	protected.HandleFunc("GET /api/stats", p.stats)
	for _, route := range []string{
		"POST /api/servers/{id}/test", "GET /api/tasks", "GET /api/tasks/{id}", "POST /api/tasks/{id}/kill",
		"GET /api/sudo", "GET /api/sudo/{id}", "POST /api/sudo/{id}", "POST /api/sudo/{id}/cancel",
	} {
		protected.HandleFunc(route, p.runtime)
	}
	protected.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { fail(w, 404, "Not found") })
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth/login", p.login)
	mux.HandleFunc("POST /api/auth/logout", p.logout)
	mux.Handle("/api/", p.authenticated(protected))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, opts.MaxBodyBytes)
		mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func result(w http.ResponseWriter, data any, err error) {
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, data)
	case errors.Is(err, sql.ErrNoRows):
		fail(w, http.StatusNotFound, "不存在")
	case errors.Is(err, store.ErrConflict):
		fail(w, http.StatusConflict, "名称已存在")
	case errors.Is(err, store.ErrEnvironmentMissing):
		fail(w, http.StatusConflict, "所选环境已不存在，请刷新后重新选择")
	default:
		log.Printf("panel storage or runtime error: %v", err)
		fail(w, http.StatusInternalServerError, "操作失败")
	}
}

var ok = map[string]bool{"ok": true}

func object(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, bool) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		fail(w, http.StatusUnsupportedMediaType, "需要 application/json")
		return nil, false
	}
	var data map[string]json.RawMessage
	decoder := json.NewDecoder(r.Body)
	err = decoder.Decode(&data)
	if err == nil && data != nil {
		err = decoder.Decode(new(any))
		if err == io.EOF {
			return data, true
		}
	}
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		fail(w, 413, "请求过大")
	} else {
		fail(w, 400, "参数错误")
	}
	return nil, false
}

func idParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 400, "id 必须为正整数")
		return 0, false
	}
	return id, true
}

func (p *panel) runtime(w http.ResponseWriter, r *http.Request) {
	if p.Runtime == nil {
		fail(w, 503, "运行服务不可用")
		return
	}
	p.Runtime.ServeHTTP(w, r)
}

func (p *panel) overview(w http.ResponseWriter, r *http.Request) {
	var servers, active int64
	err := p.Store.DB.QueryRow("SELECT COUNT(*) FROM servers").Scan(&servers)
	if err != nil {
		result(w, nil, err)
		return
	}
	err = p.Store.DB.QueryRow("SELECT COUNT(*) FROM api_tokens WHERE revoked=0").Scan(&active)
	if err != nil {
		result(w, nil, err)
		return
	}
	if p.RuntimeOverview == nil {
		fail(w, 503, "运行服务不可用")
		return
	}
	snapshot, err := p.RuntimeOverview(r)
	if err != nil || snapshot == nil {
		fail(w, http.StatusServiceUnavailable, "运行服务不可用")
		return
	}
	writeJSON(w, 200, map[string]any{
		"servers": servers, "tokens": active, "publicUrl": p.PublicURL, "tls": p.TLS,
		"mcpSessions": snapshot["mcpSessions"], "runningTasks": snapshot["runningTasks"],
		"pendingSudo": snapshot["pendingSudo"], "sshConnections": snapshot["sshConnections"],
	})
}
