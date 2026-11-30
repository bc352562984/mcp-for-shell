package backend

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type noticeKey struct{}
type notice struct {
	session  *mcp.ServerSession
	progress any
}

// Keep only the delivery address when detaching a task from its MCP request.
func shareNotice(dst, src context.Context) context.Context {
	if n, ok := src.Value(noticeKey{}).(notice); ok {
		return context.WithValue(dst, noticeKey{}, n)
	}
	return dst
}

func (b *Backend) notifyPassword(ctx context.Context, id, name string) func() {
	n, ok := ctx.Value(noticeKey{}).(notice)
	if !ok {
		return func() {}
	}
	url := b.publicURL + "/sudo/" + id
	msg := fmt.Sprintf("服务器 %s 需要 sudo 密码，请在管理面板输入：%s", name, url)
	delivery, cancel := context.WithCancel(ctx)
	if n.progress != nil {
		n.session.NotifyProgress(delivery, &mcp.ProgressNotificationParams{ProgressToken: n.progress, Message: msg})
	}
	n.session.Log(delivery, &mcp.LoggingMessageParams{Level: "warning", Logger: "sudo", Data: msg})
	init := n.session.InitializeParams()
	if init == nil || init.Capabilities == nil || init.Capabilities.Elicitation == nil || init.Capabilities.Elicitation.URL == nil {
		return cancel
	}
	go func() {
		res, err := n.session.Elicit(delivery, &mcp.ElicitParams{Mode: "url", URL: url, Message: msg, ElicitationID: id})
		if err == nil && res.Action != "accept" {
			b.mu.Lock()
			if p := b.pending[id]; p != nil {
				delete(b.pending, id)
				p.reply <- ""
			}
			b.mu.Unlock()
		}
	}()
	return func() {
		cancel()
		n.session.NotifyElicitationComplete(ctx, &mcp.ElicitationCompleteParams{ElicitationID: id})
	}
}
