# Skills 目录（Agent Skills / Pi）

- 每个技能为**子目录**，根上必须有 **`SKILL.md`**（YAML front matter：`name`、`description` + Markdown 正文），见 [agentskills.io](https://agentskills.io/specification.md)。
- **目录名须与 `name` 一致**。
- **运行时加载**：在 **Pi 单代理或多代理** 会话中由 原生 **`skill` 工具**渐进披露（系统提示中列出各 skill 的 name/description，模型再调用 **`skill`** 工具拉取 `SKILL.md` 全文）。可选开启 **`multi_agent.skills.filesystem_tools`**，使用与本机相同的 `read_file` / `execute` 等访问包内脚本与资源。
- **Web 管理**：HTTP `/api/skills/*` 仍用于列表、编辑、上传包内文件（实现为 `internal/skillpackage`，非 MCP）。
- **运行时**：单代理与多代理均由原生 **`skill`** 工具按需加载。

## 第三方技能来源

- `hunt-*`、`bb-*`、`osint-*`、`m365-entra-attack`、`okta-attack` 等 85 个挖洞/外部红队技能移植自
  [`elementalsouls/Claude-BugHunter`](https://github.com/elementalsouls/Claude-BugHunter)（v2.1.0，作者 Sachin Sharma）。
  技能内容按其仓库声明为 **CC BY 4.0** 授权（见该仓库 `LICENSE-CONTENT`），随附脚本为 MIT。
  移植时仅做了 frontmatter 规范化（把 `sources`/`report_count`/`curation`/`version`/`triggers`
  等非 Agent Skills 规范字段收进 `metadata`），内容未改写。
  上游的 16 个 slash 命令、独立 Python 引擎（`engine/`、`cbh/`）与 HackerOne MCP 未移植（CyberStrike
  原生运行时不支持，机制不兼容）；仅 `regression-hunting` 一个技能的正文仍引用上游 `cbh diff` 等
  命令，在本仓库里该命令不存在，技能会据此建议一个当前环境里跑不通的工具，已知限制，见
  `/mnt/project-files/analysis/阶段二实现报告-BugHunter技能接入.md`。

## 二开自建技能 (阶段六)

- `report-submission-gate` —— CS2K 二开自建, 阶段六 item4。把"提交报告前 7 问自检"做成独立标准
  Agent Skill(与 `triage-validation` 同源, CC BY 4.0), 关键差别是 **第 3 问(范围)直接对齐本平台
  两开关里的 scope 清单**: scope 开启时以 `GET /enhanced/status` 的 `scopeEntries` 为准, 出界即毙,
  与运行时 scope 开关用同一份授权事实。
