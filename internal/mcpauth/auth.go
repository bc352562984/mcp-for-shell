// Package mcpauth verifies public MCP credentials before dispatching to Go sessions.
package mcpauth

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"mcp-for-shell/internal/store"
)

const tokenIDHeader = "X-Mcp-Token-Id"

var bearer = regexp.MustCompile("(?i)^Bearer\\s+(\\S+)")

func Wrapper(next http.Handler, db *store.Store) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := r.Header.Get("Authorization")
		match := bearer.FindStringSubmatch(raw)
		if match == nil {
			message := "缺少 Authorization 头。正确写法：Authorization: Bearer <API 令牌>"
			if raw != "" {
				message = "Authorization 头缺少 \"Bearer \" 前缀。正确写法：Authorization: Bearer <API 令牌>"
			}
			rpcError(w, http.StatusUnauthorized, message)
			return
		}
		token, err := db.VerifyToken(match[1])
		if errors.Is(err, sql.ErrNoRows) {
			rpcError(w, http.StatusUnauthorized, "API 令牌无效或已被吊销")
			return
		}
		if err != nil {
			rpcError(w, http.StatusInternalServerError, "令牌验证失败")
			return
		}
		req := r.Clone(r.Context())
		for _, headers := range []http.Header{req.Header, req.Trailer} {
			for name := range headers {
				switch strings.ToLower(name) {
				case "authorization", "proxy-authorization", "x-mcp-token-id", "x-mcp-worker-key":
					delete(headers, name)
				}
			}
		}
		req.Header.Set(tokenIDHeader, strconv.FormatInt(token["id"].(int64), 10))
		next.ServeHTTP(w, req)
	})
}

func rpcError(w http.ResponseWriter, status int, message string) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer realm=\"mcp-for-shell\"")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32000, "message": message},
	})
}
