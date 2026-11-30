package panel

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf16"

	"mcp-for-shell/internal/store"
)

const cookieName = "mcps_sid"

type adminRecord struct {
	Username     string `json:"username"`
	PasswordHash string `json:"passwordHash"`
}

func EnsureAdmin(db *store.Store, username, initialPassword string) (string, error) {
	var record adminRecord
	exists, err := db.GetSetting("admin", &record)
	if err != nil || exists {
		return "", err
	}
	generated := ""
	if initialPassword == "" {
		generated, err = store.RandomToken(12)
		if err != nil {
			return "", err
		}
		initialPassword = generated
	}
	hash, err := store.HashPassword(initialPassword)
	if err != nil {
		return "", err
	}
	if err = db.SetSetting("admin", adminRecord{username, hash}); err != nil {
		return "", err
	}
	return generated, nil
}

func (p *panel) admin() (adminRecord, error) {
	var record adminRecord
	ok, err := p.Store.GetSetting("admin", &record)
	if err == nil && !ok {
		err = errors.New("administrator not initialized")
	}
	return record, err
}

type loginAttempt struct {
	count int
	until time.Time
}

func (p *panel) cookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: p.SessionCookieName, Value: value, MaxAge: maxAge, Path: "/",
		Secure:   p.TLS || strings.HasPrefix(p.PublicURL, "https://"),
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
	}
}

func (p *panel) login(w http.ResponseWriter, r *http.Request) {
	body, ok := object(w, r)
	if !ok {
		return
	}
	username, okUser := asString(body["username"])
	password, okPass := asString(body["password"])
	if !okUser || !okPass {
		fail(w, 400, "参数错误")
		return
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	if p.TrustProxy {
		if forwarded, _, _ := strings.Cut(r.Header.Get("X-Forwarded-For"), ","); strings.TrimSpace(forwarded) != "" {
			ip = strings.TrimSpace(forwarded)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	p.cleanupLocked(now)
	attempt := p.attempts[ip]
	if !now.Before(attempt.until) {
		attempt = loginAttempt{until: now.Add(15 * time.Minute)}
	}
	if attempt.count >= 10 {
		fail(w, 429, "失败次数过多，请 15 分钟后再试")
		return
	}
	record, err := p.admin()
	if err != nil {
		result(w, nil, err)
		return
	}
	passwordOK := store.VerifyPassword(password, record.PasswordHash)
	if subtle.ConstantTimeCompare([]byte(record.Username), []byte(username)) != 1 || !passwordOK {
		attempt.count++
		p.attempts[ip] = attempt
		fail(w, 401, "用户名或密码错误")
		return
	}
	id, err := store.RandomToken(32)
	if err != nil {
		result(w, nil, err)
		return
	}
	delete(p.attempts, ip)
	p.sessions[id] = now.Add(p.SessionTTL)
	http.SetCookie(w, p.cookie(id, int(p.SessionTTL/time.Second)))
	writeJSON(w, 200, map[string]any{"ok": true, "username": record.Username})
}

func (p *panel) cleanupLocked(now time.Time) {
	if now.Before(p.nextCleanup) {
		return
	}
	for id, until := range p.sessions {
		if !now.Before(until) {
			delete(p.sessions, id)
		}
	}
	for ip, attempt := range p.attempts {
		if !now.Before(attempt.until) {
			delete(p.attempts, ip)
		}
	}
	p.nextCleanup = now.Add(time.Minute)
}

func (p *panel) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(p.SessionCookieName); err == nil {
		p.mu.Lock()
		delete(p.sessions, cookie.Value)
		p.mu.Unlock()
	}
	http.SetCookie(w, p.cookie("", -1))
	writeJSON(w, 200, ok)
}

func (p *panel) authenticated(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(p.SessionCookieName)
		if err != nil {
			fail(w, 401, "未登录")
			return
		}
		p.mu.Lock()
		now := time.Now()
		p.cleanupLocked(now)
		valid := now.Before(p.sessions[cookie.Value])
		p.mu.Unlock()
		if !valid {
			fail(w, 401, "未登录")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (p *panel) me(w http.ResponseWriter, _ *http.Request) {
	record, err := p.admin()
	result(w, map[string]string{"username": record.Username}, err)
}

func (p *panel) password(w http.ResponseWriter, r *http.Request) {
	body, ok := object(w, r)
	if !ok {
		return
	}
	current, okCurrent := asString(body["current"])
	next, okNext := asString(body["next"])
	if !okCurrent || !okNext || jsLength(next) < 8 {
		fail(w, 400, "新密码至少 8 位")
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	record, err := p.admin()
	if err != nil {
		result(w, nil, err)
		return
	}
	if !store.VerifyPassword(current, record.PasswordHash) {
		fail(w, 400, "当前密码错误")
		return
	}
	record.PasswordHash, err = store.HashPassword(next)
	if err != nil {
		result(w, nil, err)
		return
	}
	if err = p.Store.SetSetting("admin", record); err != nil {
		result(w, nil, err)
		return
	}
	clear(p.sessions)
	http.SetCookie(w, p.cookie("", -1))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func asString(raw json.RawMessage) (string, bool) {
	var s string
	valid := len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &s) == nil
	return s, valid
}

// JavaScript and Zod measure string lengths in UTF-16 code units.
func jsLength(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}
