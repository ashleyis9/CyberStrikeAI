# 阶段九部署说明（切片 1：VPS 大脑 + 本地执行节点）

本文说明如何部署"VPS = 大脑 / 本地物理机 = 执行节点"的分离架构。
架构与安全分析见 `docs/phase9-vps-brain-local-exec.md`。

> 切片 1 交付的是**通道底座**：反向 mTLS 隧道 + 白名单工具节点 + relay + stdio 桥。
> 选设备 UI（切片 2）、出口代理（切片 3）、缺工具自动装（切片 4）后续补上。

---

## 组件回顾

| 组件 | 跑在哪 | 说明 |
|---|---|---|
| CyberStrike 后端 | VPS | 纯大脑，核心零改动。把节点作为 `stdio` 外部 MCP server 接入 |
| `cs2k-runner relay` | VPS | 收节点反向拨出（公网 mTLS）、给 connect 桥拼流、loopback admin API |
| `cs2k-runner connect` | VPS | CyberStrike 派生的极薄 stdio 桥（你不用手动跑，写进 external_mcp 配置即可） |
| `cs2k-runner node` | 本地物理机 | 反向拨出、暴露白名单工具、沙箱执行 |

节点**只出站**，本机不开任何监听口；VPS 只开 1 个 mTLS 端口（唯一入站，只收工具结果数据）。

---

## 一次性：生成红队自建 PKI

在一台可信机器上（之后把对应证书分发到 relay / 各节点）：

```bash
# 1) 生成 CA
cs2k-runner gen-ca --dir ./pki

# 2) 签发 relay 服务端证书（--san 填 VPS 的公网域名/IP，供节点校验）
cs2k-runner gen-cert --dir ./pki --ca-crt ./pki/ca.crt --ca-key ./pki/ca.key \
    --cn relay --server --san vps.example.com --san 1.2.3.4

# 3) 每个节点签一张客户端证书（--cn = 节点名 = VPS 侧看到的身份/命名空间）
cs2k-runner gen-cert --dir ./pki --ca-crt ./pki/ca.crt --ca-key ./pki/ca.key \
    --cn node_home
cs2k-runner gen-cert --dir ./pki --ca-crt ./pki/ca.crt --ca-key ./pki/ca.key \
    --cn node_hk
```

分发：
- relay 需要 `ca.crt` `relay.crt` `relay.key`
- 每个节点需要 `ca.crt` + 自己的 `<节点名>.crt/.key`
- `ca.key` 只留在签发机，**绝不分发**。

---

## VPS 侧：起 relay

```bash
mkdir -p /run/cs2k
cs2k-runner relay \
    --tunnel :7443 \
    --ca   ./pki/ca.crt \
    --cert ./pki/relay.crt \
    --key  ./pki/relay.key \
    --socket /run/cs2k/relay.sock \
    --admin 127.0.0.1:7900
```

- `--tunnel :7443`：公网 mTLS 端口（防火墙只放这一个入站）。
- `--socket`：loopback unix socket，给 connect 桥用（0600 权限，仅本机当前用户）。
- `--admin 127.0.0.1:7900`：loopback 只读 API，`GET /nodes` 返回在线节点（切片 2 的选设备 UI 会读它）。

### CyberStrike 接入（核心零改动，只加配置）

在 CyberStrike 的 `config.yaml` 里，把每个节点作为一个 `stdio` 外部 MCP server：

```yaml
external_mcp:
  servers:
    node_home:
      type: stdio
      command: /usr/local/bin/cs2k-runner
      args: ["connect", "--socket", "/run/cs2k/relay.sock", "--node", "node_home"]
      external_mcp_enable: true
    node_hk:
      type: stdio
      command: /usr/local/bin/cs2k-runner
      args: ["connect", "--socket", "/run/cs2k/relay.sock", "--node", "node_hk"]
      external_mcp_enable: true
```

CyberStrike 会把它们的工具加前缀暴露为 `node_home::nmap`、`node_hk::nmap` …（上游原生命名空间）。
切片 2 会加「执行设备」下拉，自动按在线节点生成/路由，无需手填。

---

## 本地物理机：起 node

把 `ca.crt` + `<节点名>.crt/.key` 和一份工具清单放到节点，写 `node.yaml`
（见 `enhanced/config/exec_runner.example.yaml` 和 `exec_tools.example.yaml`），然后：

```bash
cs2k-runner node --config node.yaml
```

节点会反向拨出到 `relay_addr`，断线自动重连。连上后日志打印暴露的工具。

---

## 安全要点（对齐"保 VPS 第一"）

- **面板不公网**：CyberStrike Web 面板绑 localhost，经 SSH 隧道访问；防火墙默认拒入站，只放 relay 的 `:7443`。
- **单向通道**：节点是 MCP server，只能应答 VPS 的工具调用。relay 的 splice 会**丢弃节点发来的任何 JSON-RPC 请求**（sampling/elicitation/roots），被黑的节点也无法反向驱动 VPS。
- **mTLS 双向**：无有效客户端证书的连接直接握手失败；节点也校验 relay 服务端证书。
- **白名单工具**：节点只暴露清单里的结构化工具，无裸 shell；参数 argv 直传不过 shell；全程沙箱执行。
- **已有栏杆继续生效**：两开关 scope/档位、toolguard、HITL、Reflector、verifier、sure 锁都在 VPS 侧决策，工具调用先过这些闸门才会被发往节点。

---

## 出口与底层扫描的硬限制（切片 3 会做出口模块，这里先讲清边界）

- 出口代理（固定/轮询/Tor）**只覆盖应用层/connect 类流量**（HTTP、TCP connect 扫描等）。
- `nmap -sS` 等**原始 SYN/底层包扫描穿不过 SOCKS/HTTP 代理**，必须让**节点整机挂 VPN** 才能改出口 IP。
- Tor 慢、很多目标封 Tor 出口、只走 TCP、共享出口 opsec 差，只当兜底。

---

## 平台矩阵

| 节点平台 | 沙箱后端 | 说明 |
|---|---|---|
| Linux | Docker 首选，进程后端可回退 | 最顺；谨慎档可要求"无容器不执行" |
| Windows | Docker Desktop | 多数渗透工具只 Linux → 建议用预装工具集的 Linux 容器镜像（切片 4） |
| macOS | Docker Desktop | 同上 |

节点程序本身 Go 跨平台编译；建议靶场机先跑通。

---

## 出口代理（切片 3）

在节点 `node.yaml` 的 `egress:` 段配置工具出站出口（见 `exec_runner.example.yaml`）：

- `direct`（默认）：走节点本地 IP。
- `fixed`：固定代理（`http(s)://` 或 `socks5://`，可带账号密码）。
- `rotating`：轮询换 IP。两种：`gateway`（轮询网关，每连接自动换）或 `refresh_url`（"提取URL型"，访问刷新 URL 取新代理）。被封（超时骤增/403/429/封禁特征/连接重置）会自动换 IP 重试 `max_retries` 次。
- `tor`：本地 Tor（SOCKS5 + 控制端口 `SIGNAL NEWNYM` 换电路）。节点上需自己跑 Tor。

**实现方式**：代理以 `HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY` 环境变量注入工具子进程。出口在**节点侧**（目标流量从节点发出），每个节点各自带自己的出口设置，上报的出口摘要会显示在「执行设备」下拉里。

**硬限制（务必知道）**：
- 代理只覆盖**应用层/connect 类**流量（HTTP、TCP connect 扫描、多数 recon 工具）。
- `nmap -sS` 等**原始 SYN / 底层包扫描穿不过 SOCKS/HTTP 代理**，要改这类扫描的出口 IP，只能让**节点整机挂 VPN**。
- Tor 慢、很多目标封 Tor 出口、只走 TCP、共享出口 opsec 差，**只当兜底**。

---

## 缺工具自动安装（切片 4）

节点缺某工具时，可按清单（`exec_tools.yaml` 里每个工具的 `source` / `version` / `checksum`）自动安装。在 `node.yaml` 的 `provision:` 段开启。

**供应链安全第一（默认关闭，不主动乱装）**：
- 只认白名单来源：`apt:<pkg>`、`go:<module>@<version>`、`docker`、`url:https://...`。
- `url` 源**必须**带 `checksum: "sha256:..."`，且下载主机在 `trusted_url_hosts` 白名单内；下载后校验一致才落地，不一致直接拒绝（fail-closed）。
- `go` 源**必须锁版本**（`module@vX.Y.Z`，不接受 `@latest`），走 Go module proxy + `sum.golang.org` 自带校验。
- `apt` 源在给了 `version` 时锁版本安装。
- `docker` 源表示"该工具由容器镜像提供"，主机不安装。

**推荐生产路径**：执行节点直接用**预装常用工具集的 Docker 镜像**（nmap/nuclei/httpx/sqlmap/ffuf… 开箱即用），`provision` 清单只负责按需补长尾冷门工具。这样既省事又把供应链面收到最小。

**注意**：`provision` 在主机上安装（apt/go/url），对 **process 执行后端**有效；若工具执行走 **Docker 后端**，工具必须在**镜像**里，主机安装不会进容器——此时请用预装镜像而非主机 provision。`url`/`apt` 落地到 `/usr/local/bin` 等通常需要相应权限。

---

## 网络层出口：让原始包扫描（nmap -sS）也隐藏 IP（高级）

应用层代理（fixed/rotating/tor）只罩 connect 类流量，`nmap -sS` 等**原始 SYN 包穿不过**。要让原始包也走指定出口 IP，用**网络层出口**：工具容器共享一个 sidecar 容器的网络命名空间（netns），该 netns 的唯一出口是 sidecar 的 tun 设备。

两档：

| 出口档 | 覆盖范围 | 语义/代价 |
|---|---|---|
| `direct`/`fixed`/`rotating`/`tor`（应用层代理） | HTTP、TCP connect 扫描等应用层/connect 类 | 原始 SYN 不覆盖 |
| **`vpn`（整机出口，首选）** | **全部出站，含原始 SYN/底层包** | **全保真**，扫描语义不变，IP = VPN 出口 |
| `tun2socks`（全局代理） | 全部出站（经选定 SOCKS/轮询代理） | 原始 SYN 过 TCP 代理**退化成 connect 扫描语义** + 性能下降 |

**实现**：工具容器以 `docker --network container:<sidecar>` 跑，共享 sidecar 的 netns。sidecar 由你在节点上先跑起来（凭据/生命周期你掌控，节点不自动管理 VPN 凭据）。

**VPN（gluetun 示例）**：
```bash
docker run -d --name cs2k-vpn --cap-add=NET_ADMIN \
  -e VPN_SERVICE_PROVIDER=<provider> -e WIREGUARD_PRIVATE_KEY=<key> \
  qmcgaw/gluetun
```
然后节点 `egress: { mode: vpn, vpn: { sidecar_container: cs2k-vpn } }`。工具容器即从 VPN IP 出站，`nmap -sS` 原始包也走 VPN。

**tun2socks**：先跑一个 tun2socks 容器（把你的 SOCKS/轮询代理变成一个 tun），节点 `egress: { mode: tun2socks, tun2socks: { sidecar_container: cs2k-t2s } }`。

**安全/限制**：
- 网络层出口**仅 Docker 后端有效**。若节点回退到进程后端，沙箱会 **fail-closed 拒绝执行**（而不是从真实 IP 泄露出去）。
- sidecar 的网络就绪性由你保证；sidecar 挂了工具容器会无网络（不会偷偷走宿主 IP）。
- 说明：本机未对真实 VPN/sidecar 做运行时联调（需真实 VPN 凭据与特权 Docker 环境），已对配置解析/网络模式透传/进程后端 fail-closed 做单测覆盖。

## 出口自检 preflight：执行前实地验证出口真的生效、没泄露真实 IP

因为云端环境没法联调真 VPN，给 runner 加了**出口自检**：节点启动时先经配置好的出口打一次 IP-echo，确认**出口 IP ≠ 节点真实 IP**。验证不过默认 **fail-closed 拒绝启动**，绝不让任何工具从真实 IP 出站。你在自己机器上一跑，启动日志就能看到出口到底有没有生效。

配置（`egress.preflight`）：

```yaml
egress:
  mode: vpn            # 或 fixed / rotating / tor / tun2socks
  vpn: { sidecar_container: cs2k-vpn }
  preflight:
    echo_url: "https://api.ipify.org"   # 返回"调用方公网 IP"的端点，自建或公共由你选；空=不自检
    require: true                        # true(默认)=不过就拒绝启动；false=只告警放行
    # probe_cmd: "curl -fsS {{url}}"     # 仅 vpn/tun2socks 用：在沙箱里取出口 IP 的命令，默认 curl
    # timeout_seconds: 15
```

判定逻辑：

| 情况 | 结果 |
|---|---|
| 出口 IP ≠ 真实 IP | ✓ 通过，日志打印两个 IP |
| 出口 IP == 真实 IP（出口没生效 = 会泄露） | ✗ **永远 fail-closed**（不看 require） |
| 探测失败 / 取不到真实 IP 基线 | `require:true`→拒绝启动；`require:false`→告警放行 |
| `echo_url` 未配 | 跳过（只告警"出口未经实地验证"），不阻断 |

实现细节：
- 应用层代理（fixed/rotating/tor）：runner **进程内**分别经代理和直连打 echo_url，对比两个 IP。
- 网络层出口（vpn/tun2socks）：出口在 sidecar 的 netns 里，进程内看不到，于是**在沙箱里**（共享 sidecar netns）跑 `probe_cmd`（默认 `curl`）取出口 IP，和 runner 直连得到的真实 IP 对比。沙箱镜像里需要有 `curl`（或自定义 `probe_cmd`）。
- 本模块不内置任何默认外部 echo 服务，`echo_url` 必须你自己填，避免未经你选择就对外发请求（opsec）。

## 按会话各选执行设备

Web 对话页的「执行设备」下拉现在支持**按会话隔离**：打开某个对话时选的执行设备只对该对话生效（下拉下方标「仅本对话」），不影响别的对话或全局默认（新对话、浏览器插件、Burp 插件仍用全局默认，标「全局默认」）。

实现落点（仍是主干只读、增量外挂）：上游 `CallTool` 已经把 `conversationId` 注入到工具授权器的 `context`（`internal/mcp` 的 `MCPConversationIDFromContext`），所以 `enhanced/execroute` 的授权器能从 ctx 读到当前会话 ID，按"会话 → 执行设备"的覆盖表判定，命中就盖过全局默认。`PUT /api/enhanced/exec/select` 带 `conversation_id` 就按会话设、不带就设全局；`GET .../devices?conversation_id=` 返回该会话的生效设备。**没有改 internal 主干任何代码**。
