package node

import (
	"context"
	"fmt"
	"time"

	"cyberstrike-ai/enhanced/execnode/egress"
	"cyberstrike-ai/enhanced/sandbox"
)

// EgressPreflight 在节点开始服务前, 实地验证出口真的生效、没从真实 IP 泄露:
//
//   - 取节点"真实 IP"(进程内直连 echo_url)作为对照基线。
//   - 取"出口 IP":
//   - 应用层代理(fixed/rotating/tor): 进程内经代理请求 echo_url。
//   - 网络层出口(vpn/tun2socks): 在沙箱里(共享 sidecar 的 netns)跑探测命令取 IP。
//   - 若出口 IP == 真实 IP(泄露)→ 永远 fail-closed(返回 error, 节点拒绝启动)。
//   - 若探测失败/取不到基线 → 按 require 决定 fail-closed 还是仅告警。
//
// 返回 (日志行, error)。error != nil 表示自检未过且应阻断启动。
// 未配 echo_url 或 direct 模式 → 返回一行说明, error=nil(不阻断)。
func (n *Node) EgressPreflight(ctx context.Context) ([]string, error) {
	if n.opts.Egress == nil || n.opts.Egress.Mode() == egress.ModeDirect {
		return []string{"egress preflight: 直连模式, 无需验证出口"}, nil
	}
	pc := n.opts.Egress.Preflight()
	if !pc.Enabled() {
		return []string{"egress preflight: 未配置 egress.preflight.echo_url, 跳过(出口未经实地验证, 建议配上以防真实 IP 泄露)"}, nil
	}
	echoURL := pc.EchoURL
	timeout := pc.Timeout()
	var logs []string

	realIP, err := n.opts.Egress.ProbeDirectIP(ctx, echoURL, timeout)
	if err != nil {
		msg := fmt.Sprintf("egress preflight: 取节点真实 IP 基线失败: %v", err)
		if pc.FailClosed() {
			return append(logs, msg), fmt.Errorf("出口自检无法取得基线真实 IP(require=true, 拒绝启动): %w", err)
		}
		return append(logs, msg+" (require=false, 仅告警放行)"), nil
	}
	logs = append(logs, fmt.Sprintf("egress preflight: 节点真实 IP 基线 = %s", realIP))

	var egressIP string
	if n.opts.Egress.NetworkMode() != "" {
		egressIP, err = n.probeEgressViaSandbox(ctx, pc, echoURL, timeout)
	} else {
		egressIP, err = n.opts.Egress.ProbeProxyIP(ctx, echoURL, timeout)
	}
	if err != nil {
		msg := fmt.Sprintf("egress preflight: 经出口(%s)探测 IP 失败: %v", n.opts.Egress.Summary(), err)
		if pc.FailClosed() {
			return append(logs, msg), fmt.Errorf("出口探测失败(require=true, 拒绝启动): %w", err)
		}
		return append(logs, msg+" (require=false, 仅告警放行)"), nil
	}

	if egressIP == realIP {
		// 出口 IP 和真实 IP 一样 = 出口没生效, 流量会从真实 IP 出去 = 泄露。永远阻断。
		return append(logs, fmt.Sprintf("egress preflight: ✗ 出口 IP(%s) 与节点真实 IP 相同 = 出口未生效/会泄露真实 IP", egressIP)),
			fmt.Errorf("出口自检失败: 出口 IP 与节点真实 IP 相同(%s), 拒绝启动以防从真实 IP 出站", egressIP)
	}
	logs = append(logs, fmt.Sprintf("egress preflight: ✓ 出口生效, 出口 IP = %s(≠ 真实 IP %s)", egressIP, realIP))
	return logs, nil
}

// probeEgressViaSandbox 在沙箱里(共享 sidecar netns)跑探测命令取出口 IP。
func (n *Node) probeEgressViaSandbox(ctx context.Context, pc egress.PreflightConfig, echoURL string, timeout time.Duration) (string, error) {
	cmd, args := pc.ProbeArgv(echoURL)
	spec := sandbox.Spec{
		Cmd:         cmd,
		Args:        args,
		Timeout:     timeout + 5*time.Second,
		Network:     true,
		NetworkMode: n.opts.Egress.NetworkMode(),
	}
	res, err := n.opts.Sandbox.Run(ctx, spec)
	if err != nil {
		return "", fmt.Errorf("沙箱探测执行失败(netns 出口仅 Docker 后端有效): %w", err)
	}
	if res.ExitCode != 0 || res.TimedOut {
		return "", fmt.Errorf("沙箱探测命令退出码=%d 超时=%v stderr=%s", res.ExitCode, res.TimedOut, res.Stderr)
	}
	ip := egress.ParseIP(res.Stdout)
	if ip == "" {
		return "", fmt.Errorf("沙箱探测输出里没解析到 IP(probe_cmd 是否返回了 IP? stdout=%q)", res.Stdout)
	}
	return ip, nil
}
