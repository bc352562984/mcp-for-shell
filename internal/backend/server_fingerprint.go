package backend

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Probe with an intentionally empty pin and without any saved credentials.
// connect rejects every offered host key before SSH user authentication;
// the fingerprint returned by its host key callback is the probe result.
// This reuses the same connection limits, timeout and host key negotiation.
func (b *Backend) probeFingerprint(ctx context.Context, s record) (string, error) {
	probe := record{
		"id": s["id"], "host": s["host"], "port": s["port"],
		"username": s["username"], "hostFingerprint": nil,
	}
	c, fp, err := b.connect(ctx, probe, true)
	if c != nil {
		c.close()
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if fp != "" {
		return fp, nil
	}
	if err == nil {
		err = errors.New("无法获取 SSH 主机指纹")
	}
	return "", err
}

func validHostFingerprint(fp string) bool {
	if !strings.HasPrefix(fp, "SHA256:") {
		return false
	}
	raw, err := base64.RawStdEncoding.Strict().DecodeString(strings.TrimPrefix(fp, "SHA256:"))
	return err == nil && len(raw) == 32
}

func (b *Backend) fingerprintTool(ctx context.Context, t record, tool string, a record) (msg string, err error) {
	name := str(a, "name")
	if !inScope(t, name) || !grants(t, tool) {
		return "", errors.New("令牌无权访问该服务器或使用该工具")
	}
	s, err := b.db.ServerByName(name)
	if err != nil {
		return "", err
	}
	if !flag(s, "enabled") {
		return "", errors.New("服务器已停用")
	}

	auditID, err := b.audit(t, s, "manage", tool, record{})
	if err != nil {
		return "", err
	}
	start := time.Now()
	status := "ok"
	var summary string
	defer func() {
		result := record{"status": status, "durationMs": time.Since(start).Milliseconds(), "summary": summary}
		if err != nil {
			result["status"] = "error"
			result["error"] = brief(err.Error())
		}
		if finishErr := b.db.FinishAudit(auditID, result); finishErr != nil && err == nil {
			err = finishErr
		}
	}()

	pinned := str(s, "hostFingerprint")
	if tool == "test_server" {
		var fp string
		var testErr error
		if pinned == "" {
			fp, testErr = b.probeFingerprint(ctx, s)
		} else {
			var c *connection
			c, fp, testErr = b.connect(ctx, s, true)
			if c != nil {
				c.close()
			}
		}
		state := "connection_failed"
		switch {
		case fp == "":
			status = "error"
		case pinned == "":
			state = "untrusted"
		case fp != pinned:
			state, status = "mismatch", "blocked"
		case testErr == nil:
			state = "verified"
		default:
			status = "error"
		}
		summary = state + " " + fp
		report := record{
			"name": name, "host": s["host"], "port": s["port"],
			"fingerprint": nullable(fp), "trusted": nullable(pinned),
			"matches": fp != "" && fp == pinned, "ok": state == "verified", "status": state,
		}
		if testErr != nil {
			report["error"] = testErr.Error()
		}
		if state == "untrusted" {
			report["message"] = "请通过可信独立渠道核对指纹并由用户确认；未发送登录凭据"
		}
		return jsonText(report), nil
	}

	expected := str(a, "fingerprint")
	if !validHostFingerprint(expected) {
		return "", errors.New("fingerprint 必须是完整有效的 SHA256 主机指纹")
	}
	if pinned != "" {
		return "", errors.New("该服务器已有可信指纹；请使用 test_server 检查，指纹变更必须在管理面板核实处理")
	}
	observed, err := b.probeFingerprint(ctx, s)
	if err != nil {
		return "", err
	}
	if observed != expected {
		return "", fmt.Errorf("主机指纹与用户确认的指纹不一致（实际：%s），未信任", observed)
	}
	// Recheck authorization after the network operation, before changing trust.
	current, err := b.db.Token(t["id"].(int64))
	if err != nil || flag(current, "revoked") || !inScope(current, name) || !grants(current, tool) {
		return "", errors.New("令牌授权已变化，未信任")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	id := s["id"].(int64)
	saved, err := b.db.PinInitialFingerprint(id, name, str(s, "host"), s["port"].(int64), s["updatedAt"].(int64), expected)
	if err != nil {
		return "", err
	}
	if !saved {
		return "", errors.New("服务器配置或信任状态已变化，请重新测试并核对指纹")
	}
	if err = b.RetireServer(id); err != nil {
		return "", err
	}
	summary = "trusted " + expected
	return jsonText(record{
		"name": name, "host": s["host"], "port": s["port"],
		"fingerprint": expected, "trusted": expected, "matches": true,
		"status": "trusted", "message": "首次指纹已确认；请调用 test_server 验证 SSH 登录",
	}), nil
}
