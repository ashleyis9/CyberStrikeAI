# 阶段十:逐主机 trust 全权限开关

> 定位:红队自用。所有涉及的机器与目标均由使用者本人拥有并授权。

## 1. 要解决的问题

阶段九把架构拆成 **VPS 大脑 + 本地执行节点**:节点默认处于**锁死模式**——只跑白名单结构化
工具、无裸 shell、全程沙箱、隧道只出不入,被黑也驱动不了 VPS、越不出白名单。这对"保 VPS
安全"很好,但渗透操作拟真常常需要在某台授权测试机上拿到**完整主机权限**(裸 shell / 任意命令),
锁死模式做不到。

诉求:**VPS 必须绝对安全不变**,同时允许把**某一个**授权节点临时放开到全权限。

## 2. 两档模型(逐主机、默认全 OFF)

| 档位 | 能力 | 触发 |
|------|------|------|
| **锁死**(默认) | 只有白名单结构化工具 + 沙箱;裸 shell 工具存在但被门控拒绝 | 节点启动即此档;`trust_off` 回落 |
| **全权限**(trusted) | 额外放开 `<编号>::shell`:以 runner 的 OS 身份在该主机上执行任意命令行(继承完整环境、真实工作目录) | 用户对话指令 `@<编号> trust_on` |

- **逐主机独立**:trust 是单个节点进程的内存状态,A 节点 trusted 不影响 B 节点。
- **默认全 OFF**:每个节点启动都是锁死;要放开必须由人显式发指令。
- **重启即回落**:trust 只在内存,节点重启/断线重连后恢复锁死。被黑后即便被重启也不会"记住"曾 trusted。

## 3. 节点编号与寻址

每个执行节点有一个**稳定、简短、人类可读的编号** = 它的 mTLS 证书 CN(部署时 `gen-cert -cn <编号>`
一次定好,之后不可改,用于命名空间 `<编号>::<工具>` 与指令寻址)。前端"执行设备"下拉和
"节点权限"面板都显示该编号,并显示证书 **SHA-256 指纹**作为抗冒充的加密身份。
与编号并存的还有**可编辑的备注名/标签**(UI 里随便改,只是显示用;编号本身不可改)。

## 4. 对话指令用法

在对话窗口直接输入(**不会发给 LLM**,由前端解析后调后端接口):

```
@<编号> trust_on            # 开启全权限(按节点默认 ttl,若配了自动回落)
@<编号> trust_on 30m        # 开启并 30 分钟后自动回落(支持 30s / 30m / 2h / 1800 秒)
@<编号> trust_off           # 立刻回落锁死
```

成功后弹提示(含到期时间);"节点权限"面板实时标注:🔓 全权限 / 🔒 锁死 / ⛔ 永锁。

## 5. 作用域:全局 per-node(为何不做按会话)

trust 的作用域是**全局 per-node**,不是按会话。原因:

- trust 是**节点进程的物理状态**——runner 进程要么允许裸 shell、要么不允许,这本身无法"按会话"切分。
  (阶段九 c 的"按会话选执行设备"是 VPS 侧的路由偏好,可以 per-session;但"这台机器是否进入全权限
  模式"是机器的真实状态,天然全局。)
- 语义更诚实、更不易误解:一条 `@n1 trust_on` 就是"n1 这台机现在是全权限",而不是"只有这个对话里 n1
  才是全权限、别的对话不是"——后者会让使用者对一台已放开的机器产生错误的安全预期。

为弥补"全局 = 容易忘关"的风险,提供**可选超时自动回落**(见下)。

## 6. 超时自动回落

- 指令可带时长(`trust_on 30m`);或在节点配置 `trust.default_ttl_seconds` 设默认有效期。
- `trust.max_duration_seconds` 给单次 trust 封顶(显式/默认 ttl 都会被夹到此值)。
- 到点由节点侧定时器自动 `trust_off` 并记一条 `expire` 审计 + 推送状态给 relay(前端据此刷新)。
- 都不配 = 不自动回落,保持 trusted 到手动 `trust_off` 或节点重启。

## 7. VPS 为何绝对安全不受影响(威胁模型)

trust 只放宽"**该节点自己在本机愿意执行的范围**",完全不触碰 VPS 的受攻击面:

1. **数据方向不变**:请求永远是 VPS(MCP client)→ 节点(MCP server)。节点只应答、不发起。
2. **反向过滤不受 trust 影响**:relay 的 splice 仍然**丢弃节点发来的任何 JSON-RPC 请求**
   (sampling/elicitation/roots)。一个被 trust 的节点即便被黑,也和锁死时一样**驱动不了 VPS**。
3. **隧道仍只出不入**:节点零本地监听,trust 不开任何入站口。
4. **trust 不给 VPS 本身加任何能力**:它只改变远端某台节点本机的执行范围。

## 8. 节点无法自提权(HITL 铁律)

"**绝不让被攻陷的 VPS 或节点自行给自己授 trust**"由三层保证:

1. **触发只能来自用户对话指令(HITL)**:前端解析 `@<编号> trust_on/off` → 调
   `POST /enhanced/exec/trust`(鉴权接口,actor = 登录用户)→ relay admin `POST /trust` →
   经隧道控制流下发给节点。这条链路里**没有任何自动循环**(agent、reflector 都碰不到它);
   trust 开关**不是 MCP 工具**,所以 agent 无法把它当工具自己调。
2. **节点侧无自提权路径**:节点应用 trust 的唯一入口是 relay 经控制流下发的 `trust_cmd`
   (relay→node 方向)。节点作为 MCP server 没有任何代码路径能给自己发这条指令;
   relay 又丢弃节点发来的请求,所以被黑节点也无法"反向喊话"让自己被 trust。
3. **运营者一票否决**:节点配置 `trust.remotely_toggleable=false` 时,任何远程 `trust_on`
   都被节点直接拒绝(记 `reject` 审计),该机永远锁死。部署期由机器所有者决定哪些机器允许被远程放开。

## 9. 审计在哪看(两端对照)

- **节点侧**(runner,`trust_audit_file`,默认 `cs2k-trust-audit.log`,JSONL):
  每次 `trust_on`/`trust_off`/`expire`/`reject`,以及 **trusted 期间执行的每一条裸命令**
  (`exec`:命令全文 + 退出码)+ 锁死时被拒的 `denied`。
- **VPS 侧**(execroute,`trust_audit_file`,默认 `enhanced/config/exec_trust_audit.log`,JSONL):
  每次经对话指令下发的 trust 开关——**谁触发(actor)/ 哪个会话(session)/ 何时 / 作用于哪个节点 / 成败**。

两端对照即可完整复盘:"谁在什么时候把哪台节点放开、随后在该节点上执行了什么、何时回落"。

## 10. 防杀软误杀(只做白名单,不做免杀)

测试机上 runner 及其调用的工具可能被 AV **误报**。解决方式**只走正当路径**:

- 由机器所有者给**自己机器**的 AV 显式加排除(Windows Defender 一键脚本见
  `scripts/av-allowlist/`);
- 可选代码签名(证明二进制是你自己构建、未被篡改);
- runner 保持**干净、不混淆、可审计**(标准 Go 编译,无加壳)。

**明确不做**:任何免杀/反检测/加壳/混淆/进程隐藏/篡改安全软件——那越界,且隐藏手段会污染
你自己的测试数据。详见 `scripts/av-allowlist/README.md` 的取舍说明。

## 11. 配置参考

节点侧(`cs2k-runner node` 配置,见 `enhanced/config/exec_runner.example.yaml` 的 `trust` 段):

```yaml
trust:
  remotely_toggleable: true     # false = 本机永远锁死(运营者一票否决)
  default_ttl_seconds: 0        # >0 = trust_on 后自动回落
  max_duration_seconds: 0       # >0 = 单次 trust 封顶
  shell:
    enabled: true               # 是否暴露受门控的裸 shell 工具
    name: "shell"               # 工具名 → <编号>::shell
    timeout_seconds: 600
trust_audit_file: "cs2k-trust-audit.log"
```

VPS 侧(`enhanced/config/exec_router.yaml`):

```yaml
trust_audit_file: "enhanced/config/exec_trust_audit.log"
```

## 12. 自测 / 验证

- `go test ./enhanced/execnode/trust/`:状态机/一票否决/超时回落/裸 shell 门控/审计。
- `go test ./enhanced/execnode/relay/ -run TestTrust`:**端到端 trust 闭环**——节点反向拨出
  (默认锁死)→ 锁死时裸 shell 被拒 → relay 下发 `trust_on` → 节点转全权限 → 裸 shell 真实执行
  → relay 反映 trusted → `trust_off` 回落 → 裸 shell 再次被拒;并校验审计落盘。
- `go test ./enhanced/execroute/`:Device 带 trust/指纹字段、`Trust` 经 relay 下发、拒绝作用于 vps/auto、relay 错误传播。
- 前端 Playwright `exec-device.spec.mjs`:trust 徽标展示 + 对话指令解析(确认不发给 agent)。

## 13. 留给后续的小尾巴

- trust 下发走 relay loopback admin,与阶段九一致只监听 loopback;若未来 relay/execroute
  不在同一主机,需要给 admin 口加 mTLS/认证(当前假设二者同机)。
- 节点侧审计文件轮转未做(长期运行可配 logrotate)。
- 裸 shell 默认经节点配置的 `/bin/sh -c`(Windows `cmd /c`);若要 PowerShell 可改 `trust.shell.command`。
