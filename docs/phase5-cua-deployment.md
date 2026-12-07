# 阶段五部署说明 · CUA/GUI 兜底与三系统后台无感矩阵

> 适用:CyberStrike 二开 enhanced 层,分支 `enhanced/phase5-cua-gui`。
> CUA 执行层以**外部 MCP** 形态挂入,不改主循环;风控复用阶段一两开关。
> 本文覆盖:要装什么、怎么挂、三种操作系统的"后台无感"怎么选、风控怎么落。

---

## 0. 一句话定位

- **headless 优先**:能用命令行/API/HTTP 完成的,一律不碰图形界面。
- **CUA 是兜底**:只有必须经图形界面人机交互(只有 GUI 的客户端/后台、渲染页点选、图形确认、远程桌面内操作)时,才降级调 CUA,由 `gui-operator` 子代理执行。
- CUA 的"手"= **Cua Driver**(trycua/cua,MIT 核心);Linux 无感后台另推 **agent-workspace-linux**(隐藏桌面)。两者都是**独立外部进程**,本仓库只给接线配置和本说明,不分发其源码。

---

## 1. 要装什么(外部组件,自行安装在"要操作的那台机器"上)

| 组件 | 作用 | 平台 | License | 安装位置 |
|---|---|---|---|---|
| **Cua Driver** (`cua-driver`) | 跨平台 GUI 执行驱动(截图/点击/键盘/无障碍树) | macOS / Windows / Linux / VM | MIT 核心(感知扩展 OmniParser 为 AGPL,**不装即规避**) | 要被操作的那台桌面/VM 上 |
| **agent-workspace-linux** | Linux 隐藏桌面(Xvfb)+ 自带浏览器 + 原生 stdio MCP(~86 工具) | Linux/X11(pre-1.0) | MIT | Linux 日常机/节点上 |

> 可选"大脑":Gemini Computer Use 可作 CU 专用决策模型(出动作,需执行层),但 CyberStrike 现有模型即可直接驱动 Cua 的 MCP 工具,通常无需额外配。

安装与权限以上游官方文档为准:
- Cua Driver 集成选择:https://cua.ai/docs/concepts/choose-a-cua-driver-integration
- Cua 支持的 harness(含 Pi=CyberStrike 多代理):https://cua.ai/docs/use-cua-with
- agent-workspace-linux:https://github.com/agent-sh/agent-workspace-linux

---

## 2. 怎么挂进 CyberStrike(纯配置)

把 `enhanced/config/external_mcp_cua.example.yaml` 的片段合并进你的 `config.yaml` 的 `external_mcp.servers` 段。最小 stdio 形态:

```yaml
external_mcp:
  servers:
    cua-driver:
      type: stdio
      command: cua-driver
      args: ["mcp"]
      env:
        CUA_DRIVER_PERMISSION_MODE: standard
      external_mcp_enable: true
```

启动后,工具会以 `cua-driver::get_window_state`、`cua-driver::click` … 形式自动注册进统一工具注册表(上游 `external_manager.go` 自动加 `服务名::工具名` 前缀),主代理与 `gui-operator` 子代理都能调用。

> driver 跑在隔离 VM、CyberStrike 跑在另一台时,改用 HTTP 形态(`type: http` + `url` + `Authorization` header),见样例第 3 段。

---

## 3. 三系统"后台无感"矩阵(不抢鼠标键盘)

核心诉求:在日常机上让 CyberStrike 后台操作图形界面,**不夺走你的鼠标键盘**。无感程度按操作系统差异很大。

| 系统 | 推荐无感方案 | 机制 | 无感程度 | 备注 |
|---|---|---|---|---|
| **Linux(日常机)** | **agent-workspace-linux(隐藏桌面)** | Xvfb 虚拟显示 + 自带浏览器,操作全在隐藏 `:99` 等显示上,不碰你的真实桌面 | ★★★★★ 最干净 | 今天就能做到真无感;仅 X11,Wayland 需退 Xvfb |
| Linux(备选) | Cua Driver + 独立 `DISPLAY` / Xvfb | 把 driver 指向一个独立虚拟显示 | ★★★★ | 需自己拉起 Xvfb;Cua 的私有显示(Linux)官方未发布 |
| **Windows** | **独立会话 / 小 VM** | 单独登录会话或轻量 VM 里跑 Cua Driver,操作该会话桌面 | ★★★★(VM)/ ★★★(独立会话) | Cua 默认 background(UIA+PostMessage)best-effort,**部分应用必须前台 SendInput 会抢光标**;要真无感走独立会话/VM;Windows 私有显示 RFC 未完成 |
| **macOS** | **小 VM** | VM 内装 Cua Driver,操作 VM 桌面 | ★★★★ | 宿主直接跑会抢光标;无成熟隐藏桌面方案,VM 最稳 |
| **靶场机(任意系统)** | **直接 foreground 操作该机** | Cua Driver 直接操作靶场机桌面,无需无感 | 不要求无感 | 最简单;建议先在靶场机跑通再上日常机 |

**选择建议**
- 你要在 Win/Mac/Linux 多台部署 + 自建靶场:
  - **靶场机先行**:直接 Cua foreground,打通链路最快。
  - **Linux 日常机**:上 agent-workspace-linux 隐藏桌面,真无感。
  - **Windows/Mac 日常机**:起一台小 VM(或 Windows 独立会话),Cua Driver 进 VM。隐藏桌面在这两个系统今天都不成熟,VM 是稳妥选择。
- 隐藏桌面 / 独立 VM **本身就是 scope 开关的物理边界**:让这台 VM 的网络只能到授权目标,模型即使失控,爆炸半径就是这台 VM。

---

## 4. 风控怎么落(复用两开关,不新造)

CUA 比命令行难拦(一次 click 的"目标"可能只是坐标)。分三层,全部已接入:

**第 1 层 · 环境隔离(最硬)**
- 一个 CUA 端点 = 一台桌面/VM。让该 VM 只能网络到授权目标。
- scope 开 = 只挂"授权目标对应的那个 CUA 端点";想操作别的桌面 → 没有对应端点工具可用。

**第 2 层 · scope 授权器的 CUA 分支(语义级,阶段五实现)**
- 浏览器导航动作的 `url` 会被 scope 按授权域名/网段判定,**出界即拦**(`enhanced/config/tool_risk.yaml` 的 `gui_prefixes` + `gui_url_params` 驱动)。
- 窗口/应用名、像素坐标动作**没有网络语义,scope 判不了**——这类刻意**不**走通用兜底(否则窗口标题里偶然的域名会被误拦),交第 1 层 + 第 3 层兜底。

**第 3 层 · 档位把 CUA 全族归高危(阶段一已预置)**
- `cua-driver::*` / `agent-workspace-linux::*` 在风险表归 **destructive**。
  - **激进档(无人值守)**:图形动作被 toolguard 硬拦(无人在回路,不自动操作桌面)。
  - **标准/谨慎档**:图形动作走 **HITL 人工审批**。
- 减负:按"每窗口/每会话批准一次",或 `reviewer=audit_agent` 让 AI 审计每个高危 GUI 动作,别逐动作人盯。

**已明说的覆盖不到项**
- 像素坐标回退动作无语义,scope 覆盖不到,只靠隔离 VM + HITL。
- GUI 动作链又快又多,逐动作 HITL 很累 → 用每窗口/会话批准或 audit_agent。

---

## 5. 验收自测清单

- [ ] 外部 MCP 已挂:启动后工具注册表里出现 `cua-driver::*`(日志或 `/config` 工具列表)。
- [ ] 风险分类生效:`cua-driver::click` 归 destructive(激进档应被拦、标准档应弹 HITL)。
- [ ] scope URL 判定:scope 开 + 清单只含授权域名时,`cua-driver::navigate` 打授权外 URL 被拦,打授权内 URL 放行。
- [ ] gui-operator 子代理可派:协调者委派 GUI 任务时,子代理先声明"为何必须用 GUI"。
- [ ] 无感验证:日常机上后台操作时鼠标键盘不被夺(Linux 隐藏桌面 / Win-Mac VM)。

---

## 6. 仍需你的手(与前四阶段共同前置)

- `update.repo` 指向自己 fork(脱离上游,配置项非代码)。
- 在目标机器上安装 Cua Driver / agent-workspace-linux 并填好 `external_mcp.servers`。
- Win/Mac 日常机准备独立会话或小 VM。
- 中转站真实 base_url/api_key 填入 `config.yaml`(阶段三报告)。
