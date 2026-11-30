package config

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Root, DataDir, Addr, PublicURL string
	TLS, TrustProxy                bool
	Cert, Key, Admin, Password     string
	SessionCookieName              string
	SessionTTL                     time.Duration
	MaxBody                        int64
	RetainDays                     int
}

func Load(root, envFile string) (Config, error) {
	var c Config
	cwd, err := filepath.Abs(root)
	if err != nil {
		return c, err
	}
	c.Root = cwd
	if envFile != "" {
		if !filepath.IsAbs(envFile) {
			envFile = filepath.Join(c.Root, envFile)
		}
		if err := loadEnv(envFile); err != nil {
			return c, err
		}
	}
	get := func(name, def string) string {
		if v := os.Getenv(name); v != "" {
			return v
		}
		return def
	}
	flag := func(name string) bool {
		switch strings.ToLower(get(name, "")) {
		case "true", "on", "1", "yes":
			return true
		}
		return false
	}
	number := func(key string, def, max int64) (int64, error) {
		n, e := strconv.ParseInt(get(key, strconv.FormatInt(def, 10)), 10, 64)
		if e != nil || n < 1 || n > max {
			return 0, fmt.Errorf("invalid %s (expected 1..%d)", key, max)
		}
		return n, nil
	}
	port, err := number("PORT", 8787, 65535)
	if err != nil {
		return c, err
	}
	ttl, err := number("SESSION_TTL_HOURS", 12, int64((1<<63-1)/time.Hour))
	if err != nil {
		return c, err
	}
	mb, err := number("FILE_MAX_WRITE_BYTES", 5<<20, ((1<<63-1)-(1<<20))/2)
	if err != nil {
		return c, err
	}
	retain, err := number("AUDIT_RETAIN_DAYS", 180, 365000)
	if err != nil {
		return c, err
	}
	c.SessionTTL = time.Duration(ttl) * time.Hour
	c.SessionCookieName = os.Getenv("SESSION_COOKIE_NAME")
	if c.SessionCookieName != "" {
		if err := (&http.Cookie{Name: c.SessionCookieName, Value: "check"}).Valid(); err != nil {
			return c, errors.New("invalid SESSION_COOKIE_NAME")
		}
	}
	c.MaxBody = 2*mb + (1 << 20)
	c.RetainDays = int(retain)
	p := strconv.FormatInt(port, 10)
	c.Addr = net.JoinHostPort(get("HOST", "0.0.0.0"), p)
	c.TLS = flag("TLS_ENABLED")
	c.TrustProxy = flag("TRUST_PROXY")
	scheme := "http"
	if c.TLS {
		scheme = "https"
	}
	c.PublicURL = strings.TrimRight(get("PUBLIC_URL", scheme+"://localhost:"+p), "/")
	c.DataDir = get("DATA_DIR", "data")
	if !filepath.IsAbs(c.DataDir) {
		c.DataDir = filepath.Join(c.Root, c.DataDir)
	}
	c.Cert = get("TLS_CERT", "")
	c.Key = get("TLS_KEY", "")
	if c.TLS && (c.Cert == "" || c.Key == "") {
		return c, errors.New("TLS_ENABLED requires TLS_CERT and TLS_KEY")
	}
	if c.TLS {
		c.Cert = tlsFile(c.Root, c.Cert)
		c.Key = tlsFile(c.Root, c.Key)
	}
	c.Admin = get("ADMIN_USERNAME", "admin")
	c.Password = os.Getenv("ADMIN_PASSWORD")
	return c, nil
}

func tlsFile(root, name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	// npm starts the legacy server in the server/ workspace.
	legacy := filepath.Join(root, "server", name)
	if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		return legacy
	}
	return filepath.Join(root, name)
}
