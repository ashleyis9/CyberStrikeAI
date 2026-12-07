package node

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"cyberstrike-ai/enhanced/execnode/trust"
	"cyberstrike-ai/enhanced/execnode/tunnel"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// shellInputSchema 是裸 shell 工具的 MCP 输入 schema。
var shellInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "command": {
      "type": "string",
      "description": "要在该节点主机上执行的命令行(经节点配置的 shell -c 执行)。仅当该节点处于 trust 全权限模式时可用。"
    }
  },
  "required": ["command"],
  "additionalProperties": false
}`)

// registerTrustShell 在 trust 启用且 shell 工具开启时, 向 MCP server 注册一个受 trust 门控的裸 shell 工具。
// 锁死模式下调用直接拒绝; trust 全权限模式下以 runner 的 OS 身份在主机上执行任意命令(渗透拟真)。
func (n *Node) registerTrustShell(srv *mcp.Server) {
	if n.trust == nil || !n.trust.ShellEnabled() {
		return
	}
	name := n.trust.ShellToolName()
	srv.AddTool(&mcp.Tool{
		Name:        name,
		Description: "【受 trust 门控】在本节点主机上执行任意命令行。默认锁死不可用; 需用户在对话窗口 @<节点编号> trust_on 开启全权限后方可执行。",
		InputSchema: shellInputSchema,
	}, n.shellHandler(name))
}

func (n *Node) shellHandler(toolName string) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, err := decodeArgs(req)
		if err != nil {
			return errResult(fmt.Sprintf("参数解析失败: %v", err)), nil
		}
		command, _ := args["command"].(string)
		command = strings.TrimSpace(command)
		if command == "" {
			return errResult("缺少 command 参数"), nil
		}
		// 当前 trust 状态(含触发会话, 供审计归属)。
		st := n.trust.State()
		if !st.Trusted {
			n.trust.AuditExec(st.Session, command, 0, false, "节点处于锁死模式, 拒绝裸命令")
			return errResult(fmt.Sprintf(
				"节点 %q 处于锁死模式(trust_off), 裸 shell 不可用。请在对话窗口输入 `@%s trust_on` 开启全权限后重试。",
				n.opts.Name, n.opts.Name)), nil
		}
		var extraEnv []string
		if n.opts.Egress != nil {
			extraEnv = n.opts.Egress.EnvFor()
		}
		res, ran := n.trust.RunShell(ctx, command, extraEnv)
		if !ran {
			// trust 在执行瞬间被回落(竞态): 拒绝并审计。
			n.trust.AuditExec(st.Session, command, 0, false, "执行瞬间 trust 已回落, 拒绝")
			return errResult(fmt.Sprintf("节点 %q 已回落锁死模式, 本次裸命令未执行。", n.opts.Name)), nil
		}
		n.trust.AuditExec(st.Session, command, res.ExitCode, true, "")
		return shellResultToMCP(toolName, command, res), nil
	}
}

func shellResultToMCP(toolName, command string, res trust.ShellResult) *mcp.CallToolResult {
	var b strings.Builder
	fmt.Fprintf(&b, "[trust-shell %s] $ %s\n", toolName, command)
	fmt.Fprintf(&b, "[退出码=%d 用时=%s", res.ExitCode, res.Duration.Round(time.Millisecond))
	if res.TimedOut {
		b.WriteString(" 超时")
	}
	if res.Truncated {
		b.WriteString(" 输出被截断")
	}
	b.WriteString("]\n")
	if res.Stdout != "" {
		b.WriteString("--- stdout ---\n")
		b.WriteString(res.Stdout)
		if !strings.HasSuffix(res.Stdout, "\n") {
			b.WriteByte('\n')
		}
	}
	if res.Stderr != "" {
		b.WriteString("--- stderr ---\n")
		b.WriteString(res.Stderr)
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: b.String()}},
		IsError: res.ExitCode != 0 || res.TimedOut,
	}
}

// TrustHandler 处理 relay→node 的 trust 指令, 返回执行后的状态(与可能的拒绝原因)。
// 这是节点侧应用 trust 的唯一入口; 节点作为 MCP server 没有任何路径能自己调用它。
func (n *Node) TrustHandler(cmd tunnel.TrustCmd) (tunnel.TrustState, error) {
	if n.trust == nil {
		return tunnel.TrustState{}, fmt.Errorf("本节点未启用 trust")
	}
	switch strings.ToLower(strings.TrimSpace(cmd.Action)) {
	case "on":
		st, err := n.trust.Grant(cmd.Actor, cmd.Session, time.Duration(cmd.TTLSeconds)*time.Second)
		return trustStateToWire(st), err
	case "off":
		st := n.trust.Revoke(cmd.Actor, cmd.Session, "manual")
		return trustStateToWire(st), nil
	default:
		return trustStateToWire(n.trust.State()), fmt.Errorf("未知 trust 动作: %q", cmd.Action)
	}
}

// WireTrustPush 把 trust.Manager 的状态变化(如超时自动回落)非阻塞地喂进 push 通道,
// 供 tunnel.NodeConfig.TrustPush 把变化推给 relay。节点未启用 trust 时为空操作。
func (n *Node) WireTrustPush(ch chan<- tunnel.TrustState) {
	if n.trust == nil {
		return
	}
	n.trust.SetOnChange(func(s trust.State) {
		select {
		case ch <- trustStateToWire(s):
		default: // 通道满或暂时无连接 drain: 丢弃本次推送, 下次重连 Hello 会重新同步
		}
	})
}

func trustStateToWire(s trust.State) tunnel.TrustState {
	w := tunnel.TrustState{
		Trusted:  s.Trusted,
		Eligible: s.Eligible,
		Actor:    s.Actor,
		Session:  s.Session,
		Reason:   s.Reason,
	}
	if !s.Since.IsZero() {
		w.Since = s.Since.UnixMilli()
	}
	if !s.ExpiresAt.IsZero() {
		w.ExpiresAt = s.ExpiresAt.UnixMilli()
	}
	return w
}
