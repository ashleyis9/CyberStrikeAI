# 阶段九落地设计：VPS 大脑 + 本地执行节点分离架构

> 定位：**纯红队自用**的二次开发。沿用"主干只读、增量外挂"原则——核心代码零改动或最小接线，
> 新增能力全部落在独立的 `enhanced/execnode/`（共享库）、`cmd/cs2k-runner/`（独立程序）、
> `enhanced/execroute/`（VPS 侧路由薄层）和前端选择器里。
>
> 本文是实现前的落地设计（架构 / 模块划分 / 安全分析 / 切片计划），先随本 commit 进仓库，
> 后续按切片逐块实现，每块一个 commit、断点可续。

---

## 0. 需求回顾（用户经充分讨论定下）

把 CyberStrike 后端拆成两部分：

- **VPS = 纯大脑**：只做规划 + 调模型（模型走用户中转站 key），**不碰目标、不执行工具、不先吃目标的恶意响应**。
- **本地物理机 = 执行节点（runner）**：真正跑扫描等工具，用本地算力、从本地网络出站。

六项需求：

1. **本地执行节点（runner）**，核心是安全：通道做成**本地节点往 VPS 反向拨出**（本机零入站监听口）+ **mTLS 双向鉴权** + 节点**只暴露白名单工具、绝不是裸 shell** + 工具跑在沙箱/容器里（接阶段四 Docker 沙箱）。
2. **选执行设备功能**：UI 加「执行设备」选择器（和渠道/思考那排下拉并列）——列 VPS(默认) + 各在线本地节点，标在线/离线，可加 auto；没有本地节点默认跑 VPS，有多个可手动选；按会话或按任务选；后端加路由层。
3. **出口代理模块**：直连/固定代理/轮询代理/Tor 四选一；轮询支持"提取 URL 型"（访问刷新 URL 换新 IP）+ 检测被封（超时骤增/403/封禁特征/连接重置）自动换 IP 重试；内置 Tor（本地 SOCKS5 + NEWNYM）。硬限制：SOCKS/代理只罩应用层/connect 类，nmap 原始 SYN 等底层包扫描穿不过代理，只能靠节点整机挂 VPN，文档/UI 讲清。
4. **缺工具自动安装**：节点缺工具时按清单 auto-provision。**供应链安全第一**：锁版本 + 校验 checksum/签名 + 只从可信源。推荐：节点用预装常用工具集的 Docker 镜像开箱即用，清单只补长尾冷门工具。
5. **保 VPS 安全（用户最高优先级）**：执行下放本身就是最大一招；再焊死面板不公网、VPS 低权限、通道单向（VPS 只收工具结果、绝不让节点反向驱动 VPS 执行）、复用已有安全栏杆。
6. **执行设备可改备注名**：每节点存身份指纹 + 用户可编辑备注名 + 可加标签(OS/位置/出口)。

---

## 1. 调研结论：外部 MCP 机制差多少

读码核实（commit `9cd50a4`，`internal/mcp/`、`internal/config/config.go`、MCP Go SDK `v1.3.1`）：

| 能力 | 上游现状 | 结论 |
|---|---|---|
| 外部工具接入 | `external_mcp.servers`，传输 `stdio` / `sse` / `http`(Streamable HTTP) | ✅ 有，自动加 `服务名::工具名` 前缀分命名空间 |
| 连接方向 | 三种传输**全是 VPS(CyberStrike) 作 MCP client 主动拨出到 server URL** | ❌ **与"节点反向拨出"相反**——要么节点开入站口等 VPS 连，要么补隧道层 |
| mTLS / 双向证书 | HTTP/SSE 客户端用 `http.DefaultTransport`，**无自定义 TLS、无 client cert、无自定义 CA** | ❌ **不支持 mTLS**，要自己做 |
| 工具白名单 | `ToolEnabled map[string]bool` 逐工具开关 + `AutoApprove` + toolguard + 两开关 scope 授权器 | ✅ VPS 侧已够；节点侧"只暴露白名单、非裸 shell"是 runner 自身属性 |
| 路由到指定 server | 工具按 `服务名::工具名` 分命名空间，已天然区分 | ✅ 选设备=优先路由到该命名空间，补一层 enhanced 钩子即可 |
| 沙箱执行 | 阶段四 `enhanced/sandbox`（Docker 首选 + 进程回退，跨平台编译） | ✅ 直接复用，runner import 即可 |

**核心缺口 = 两条**：①连接方向（反向拨出）；②mTLS。两者都在"节点↔VPS 通道"上，和上游 MCP client 的传输层正交——
用一个**独立隧道层 + stdio 桥**补上，**CyberStrike 核心零改动**。

**关键事实**：MCP Go SDK `v1.3.1` 的 `IOTransport{Reader, Writer}` 让 **client 和 server 都能跑在任意
`io.ReadWriteCloser` 上**。配合单条外出连接上的 yamux 多路复用，就能把"节点反向拨出"桥接成
CyberStrike 眼里一个普通的 stdio 外部 MCP server。

---

## 2. 目标架构

```
┌───────────────────────────── VPS（纯大脑，公网只开 1 个 mTLS 端口） ─────────────────────────────┐
│                                                                                                  │
│   CyberStrike 后端 (核心零改动)                                                                   │
│     │  external_mcp.servers.node_home = { type: stdio, command: cs2k-runner,                      │
│     │                                     args: [connect, --relay-sock, /run/cs2k/relay.sock,     │
│     │                                            --node, node_home] }                             │
│     │  (每个在线节点一条，或由 execroute 动态下发)                                                 │
│     │                                                                                            │
│     ▼  stdin/stdout (MCP over stdio)                                                             │
│   cs2k-runner connect  ──unix socket(loopback)──►  cs2k-runner relay                             │
│                                                        │  ① 维护节点注册表(在线/指纹/标签)         │
│                                                        │  ② loopback admin API (给 execroute 读)  │
│                                                        │  ③ 把 connect 的 stdio 拼到节点 yamux 流   │
│                                                        ▼                                          │
│                                            公网 mTLS :7443  (唯一入站口，只收工具结果数据)         │
└────────────────────────────────────────────────────────┬─────────────────────────────────────────┘
                                                           ▲  反向拨出 (节点 → VPS，节点零入站)
                                      mTLS 双向证书 + yamux │  单条长连接，多路复用出多条 MCP 会话流
                                                           │
┌──────────────────────────────── 本地物理机（执行节点 runner node） ──────────────────────────────┐
│   cs2k-runner node                                                                                │
│     ├─ 拨出 1 条 mTLS 到 VPS relay，注册身份(client cert 指纹 + os/hostname)                        │
│     ├─ yamux：接受 relay 开的每条流 → 跑一个 mcp.Server(IOTransport) 会话                            │
│     ├─ 工具白名单：只注册 manifest 里声明的结构化工具（Cmd+Args，绝无裸 shell/exec）                 │
│     ├─ 执行：enhanced/sandbox（Docker 首选，--network/资源上限/降权/--rm）                           │
│     ├─ 出口代理：direct / fixed / rotating(提取URL换IP+被封自动换) / tor(SOCKS5+NEWNYM)             │
│     └─ 缺工具自动装：按锁版本+校验 checksum/签名的 manifest，只从可信源                              │
│                                                                                                   │
│   出站到目标 ──►  经所选出口（节点本地 IP / 固定代理 / 轮询代理 / Tor）                              │
└───────────────────────────────────────────────────────────────────────────────────────────────┘
```

### 为什么这样切

- **CyberStrike 核心零改动**：它只看到一个 `stdio` 外部 MCP server（`cs2k-runner connect`），完全走上游原生加载路径。
- **反向拨出 + 节点零入站**：节点**只有出站**到 VPS `:7443`；relay 从不拨节点。本机无需开任何监听口、无需公网 IP、NAT 后也能用。
- **mTLS 落在我们自己的隧道层**：节点↔relay 用 `crypto/tls` 双向证书；`connect`↔`relay` 是 VPS 本机 loopback(unix socket)，无需加密。
- **单向性（保 VPS 第一）**：节点是 MCP **server**，只能"响应"relay 发来的 `CallTool`，**无法主动对 VPS 发命令**。relay/connect 还会**拒绝一切 server→client 方向的 MCP 请求**（sampling / elicitation / roots），即使节点被黑也无法用 MCP 反向驱动 VPS。
- **多节点 = 多命名空间**：`node_home::nmap`、`node_hk::nmap`…… 上游已天然前缀隔离；选设备=路由优先到某命名空间。
- **沙箱复用**：节点执行直接用阶段四 `enhanced/sandbox`，argv 直传不过 shell、Docker 强隔离、整组击杀。

---

## 3. 模块划分（代码落点）

### 3.1 独立程序：`cmd/cs2k-runner/`（单二进制多子命令）

| 子命令 | 跑在哪 | 职责 |
|---|---|---|
| `cs2k-runner node` | 本地物理机 | 反向拨出 mTLS、白名单工具 MCP server、沙箱执行、出口代理、缺工具自动装 |
| `cs2k-runner relay` | VPS | 公网 mTLS 收节点反向拨出、节点注册表、loopback admin API、splice connect↔节点流 |
| `cs2k-runner connect` | VPS（由 CyberStrike 派生） | 极薄 stdio 桥：stdin/stdout ↔ relay unix socket 的指定节点流 |
| `cs2k-runner gen-ca` / `gen-cert` | 任意 | 生成 CA、relay 证书、节点证书（mTLS 自签 PKI 辅助工具） |

### 3.2 共享库：`enhanced/execnode/`

```
enhanced/execnode/
  tunnel/     mTLS + yamux 反向隧道（node 侧 Dial / relay 侧 Accept），帧大小上限、
              拒绝 server→client 请求的 MCP 会话封装
  toolspec/   白名单工具清单格式（结构化 Cmd/Args/参数 schema + 版本锁 + checksum/签名 + 可信源）
  node/       节点主逻辑：清单 → mcp.Server 工具注册、经 sandbox 执行、出口注入、provision 触发
  relay/      relay 主逻辑：隧道 acceptor、节点注册表(指纹/os/标签/last-seen)、connect splicer、admin API
  egress/     出口策略：direct/fixed/rotating/tor + 被封检测 + 换 IP 重试 + Tor NEWNYM（切片3）
  provision/  缺工具自动装：锁版本+校验 checksum/签名+可信源，优先 Docker 镜像兜底（切片4）
```

### 3.3 VPS 侧路由薄层：`enhanced/execroute/`

- `router.go`：执行设备选择 + 路由决策。借鉴阶段三 `EnhancedChannelSelector` 钩子法（包级可选钩子，未装=行为不变）。
- `registry.go`：读 relay loopback admin API 拿在线节点，叠加用户编辑的备注名/标签（本地小 store）。
- `store.go`：备注名/标签持久化（节点指纹 → 显示名/标签），文件或复用 DB。
- `http.go`：`RegisterRoutes(protected)` 暴露
  - `GET  /api/enhanced/exec/devices`（列 VPS + 各节点，含在线/离线/备注名/标签/出口）
  - `PUT  /api/enhanced/exec/devices/:id`（改备注名/标签）
  - `GET/PUT /api/enhanced/exec/select`（查看/设会话级默认执行设备）
- app.go 接线：仿 `aiRouter` 那一两行（装配 + `RegisterRoutes` + 可选钩子注入）。**核心主循环不碰**。

### 3.4 前端：`web/frontend/src/pages/chat/ChatSettings.jsx`

- 在渠道/思考那排下拉**并列加一个「执行设备」下拉**（VPS 默认 + auto + 各在线节点，显示备注名 + 在线点）。
- 存储（lastExecDevice）、4 语言 i18n、请求体里带 `execDevice`（经 execroute 路由，不进 ChatRequest 核心字段改动则走 header/独立字段，具体见切片2）。

### 3.5 配置样例 + 部署文档

- `enhanced/config/exec_runner.example.yaml`（node/relay/connect 各段 + 工具清单引用 + 出口段）
- `enhanced/config/exec_tools.example.yaml`（白名单工具清单样例，含版本锁/checksum/可信源字段）
- `docs/phase9-deployment.md`（PKI 生成、relay 部署、节点部署、CyberStrike external_mcp 接法、三平台矩阵、出口/VPN 边界说明）

---

## 4. 安全分析（对齐需求5：保 VPS 第一）

| 威胁 | 缓解 |
|---|---|
| 目标恶意响应 → prompt 注入 → VPS RCE | 执行全在节点；VPS 不碰目标、不先吃响应。注入最多污染"工具结果文本"，不等于 VPS 执行命令 |
| 节点被黑 → 反向打 VPS | 节点是 MCP **server 只能应答**；relay/connect **硬拒 server→client 请求**；通道只回传数据；relay 帧大小/类型严格校验 |
| 公网入站口被扫/被打 | VPS 只开 1 个 mTLS 端口，**强制 client cert**，无证书直接握手失败；面板本身绑 localhost + SSH/隧道进，不公网 |
| 冒充节点 | mTLS：节点证书由本红队 CA 签发；relay 校验证书链 + 指纹白名单（可选 pin） |
| 冒充 relay（中间人） | 节点校验 relay 服务端证书（同一 CA / pin），双向 |
| 裸 shell 逃逸 | 节点**无 exec/shell 工具**，只有清单里结构化命令；参数 argv 直传不过 shell；全程 sandbox |
| 供应链（自动装器成后门） | provision 清单锁版本 + 校验 checksum/签名 + 只白名单可信源；优先预装镜像，绝不抓任意 URL |
| 已有栏杆 | 两开关 scope/档位、toolguard、Reflector、verifier、sure 锁继续生效（都在 VPS 侧决策，节点只执行被放行的调用） |

**scope 授权器与节点的关系**：授权决策仍在 VPS 侧（`node_home::nmap` 调用先过两开关 scope + toolguard + HITL 才会被发往节点）。节点侧再做一次"工具是否在本节点白名单"兜底（defense in depth）。

---

## 5. 切片计划（每块一个 commit，断点可续）

| 切片 | 内容 | 产物 |
|---|---|---|
| **本 commit** | 本设计文档进 `docs/` | 设计定稿 |
| **切片 1（核心）** | `tunnel`(mTLS+yamux 反向隧道) + `toolspec` + `node`(白名单 MCP server + sandbox 执行) + `relay`(注册表+splice+admin API) + `connect`(stdio 桥) + `gen-ca/gen-cert` + 单测 + 配置样例 | `cmd/cs2k-runner/` + `enhanced/execnode/{tunnel,toolspec,node,relay}` 跑通端到端（本机起 relay+node，CyberStrike stdio 接 connect，`node::<tool>` 可列可调） |
| **切片 2** | `execroute`(路由+注册表+备注名 store+HTTP) + app.go 接线 + 前端「执行设备」下拉 + i18n | 选设备 UI + 备注名/标签 |
| **切片 3** | `egress`(direct/fixed/rotating/tor + 被封检测换 IP + Tor NEWNYM) 接入 node 出站 + 每节点/全局/按任务出口设置 + 硬限制文档 | 出口代理模块 |
| **切片 4** | `provision`(锁版本+校验+可信源) + 缺工具按清单自动装 + 预装镜像兜底 | 缺工具自动安装 |

**基线**：本分支 `enhanced/phase9-vps-brain-local-exec` 基于 PR #8 head（`enhanced/phase8-browser-ext-robot-cmds`，含阶段一~八全部改动）。

**待用户拍板（先按最合理默认做，记在此/PR 里；真影响安全方向的大岔路才回头问）**：

- 隧道协议：**默认 mTLS(TLS1.3) + yamux 多路复用 + 其上跑 MCP(IOTransport)**。备选"控制连接 + 按需数据拨出"更省依赖但更碎，暂不选。
- 工具清单格式：**默认 YAML，结构同上游 `ToolConfig`（Cmd/Args/参数 schema）+ 新增 `version`/`checksum`/`source`/`install` 段**。
- 「执行设备」UI 摆位：**默认和渠道/思考下拉同排第三个**；可后续调。
- PKI：**默认自建红队 CA（`gen-ca`），relay/节点各一张证书**；不接公网 CA。
- 节点执行后端：**默认 Docker（跨平台 `docker` CLI）**；Win/Mac 推荐 Docker Desktop，Linux 可回退进程后端（谨慎档要求无容器不执行）。

## 6. 执行设备选择：按会话隔离（阶段九b → 阶段九c 已落地）

设计意图是「按会话或按任务选」执行设备。阶段九b 一度只做了**全局单一选择**，并记录"真按会话需改主干"。阶段九c **重新核实后发现不需要改主干**，已把它做成真正的按会话隔离：

**关键事实（重新核实）**：路由约束挂在上游唯一的 `SetToolAuthorizer` 卡口，授权器签名是 `func(ctx, toolName, args) error`。虽然签名里没有会话参数，但上游在 `CallTool` 链路里**已经把 `conversationId` 注入到这个 ctx**——`internal/mcp` 的 `WithMCPConversationID`（见 `execution_service.go` 的 `runWorker`）在工具执行前写入，`MCPConversationIDFromContext(ctx)` 即可读出。所以授权器完全能知道「这次调用属于哪个会话」。

**落地（仍是主干只读、增量外挂，`internal/` 零改动）**：

1. `enhanced/execroute` 的选择状态从「单值」扩成「全局默认 + 按会话 ID 的覆盖表（`perConv map[string]string`）」；`WrapAuthorizer` 用 `MCPConversationIDFromContext(ctx)` 取会话 ID，命中覆盖表就按该会话的设备约束，否则回落全局默认。
2. `PUT /api/enhanced/exec/select` 带 `conversation_id` 就按会话设、不带就设全局；`GET .../devices?conversation_id=` 与 `GET .../select?conversation_id=` 返回该会话的生效设备（响应里 `active`=生效值、`global_active`=全局默认）。
3. Web 对话页的「执行设备」下拉把当前 `conversationId` 透传进去：打开某对话时选的设备只对该对话生效（下拉下方标「仅本对话」），不影响别的对话或全局默认。

**仍是全局的部分**：新对话（还没有 conversationId）、浏览器插件、Burp 插件没有稳定的会话上下文，继续用**全局默认**（UI 标「全局默认」）。这是合理的：这些入口本就是一次性/无会话态的发起。

**唯一没碰的**：`conversationId` 来自上游 ctx，是上游既有能力；execroute 读它用的是 `internal/mcp` 的导出函数，`enhanced/` 本就依赖 `internal/`（如 `internal/config`、`internal/toolguard`），不构成新的层次违背，也没改任何主干代码。
