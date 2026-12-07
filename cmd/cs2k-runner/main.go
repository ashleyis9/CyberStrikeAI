// Command cs2k-runner 是 CS2K 二开阶段九的"执行节点/中继"独立程序(主干只读, 外挂件)。
//
// 子命令:
//
//	node     本地物理机上的执行节点: 反向拨出到 VPS relay, 暴露白名单工具, 沙箱执行。
//	relay    VPS 上的中继: 收节点反向拨出(公网 mTLS)、给 CyberStrike 的 connect 桥拼流、admin API。
//	connect  极薄 stdio 桥, 由 CyberStrike 作为 stdio 外部 MCP server 派生。
//	gen-ca   生成自建红队 CA。
//	gen-cert 用 CA 签发 relay / 节点证书。
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "node":
		err = cmdNode(os.Args[2:])
	case "relay":
		err = cmdRelay(os.Args[2:])
	case "connect":
		err = cmdConnect(os.Args[2:])
	case "gen-ca":
		err = cmdGenCA(os.Args[2:])
	case "gen-cert":
		err = cmdGenCert(os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "未知子命令: %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `cs2k-runner — CS2K 执行节点/中继

用法:
  cs2k-runner node     --config node.yaml
  cs2k-runner relay    --tunnel :7443 --ca ca.crt --cert relay.crt --key relay.key \
                       --socket /run/cs2k/relay.sock --admin 127.0.0.1:7900
  cs2k-runner connect  --socket /run/cs2k/relay.sock --node <节点名>
  cs2k-runner gen-ca   --dir ./pki
  cs2k-runner gen-cert --dir ./pki --ca-crt ./pki/ca.crt --ca-key ./pki/ca.key \
                       --cn <名> [--server] [--san host|ip ...]
`)
}
