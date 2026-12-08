# Claude 订阅号(经桥)渠道 —— 平台侧外壳与桥接口契约

本功能在「系统设置 → 模型与工具 → 模型通道与连接测试」里新增一个入口
**「添加 Claude 订阅号」**,让用户把自己维护的外部程序 **claude-bridge** 暴露出来的连接信息,
配成一条普通的 `openai_compatible` 渠道。

## 严格边界(务必理解)

- **登入/授权/凭据抓取/请求指纹伪装等逻辑,全部在用户自己的桥(claude-bridge)里,不在本仓库。**
- 平台只做**连接配置的触发与导入**:
  - 一键导入时,平台后端向桥的一个 HTTP 端点发起请求;
  - **登录那一下是桥执行的**,平台只负责发起调用、接收返回、把连接信息回填成一条渠道。
- 保存后,这条渠道就是一条普通的 `provider=openai_compatible` 渠道,
  **连接测试 / `/config/list-models` 拉模型 / 选择切换模型** 全部走现有通道能力,与其它渠道无异。
- 用「订阅登录态」驱动平台自动调用所带来的合规/封号风险由用户自负,与本入口无关:
  本入口只做连接配置的触发与导入。

## 两种添加方式

1. **手动**:在弹窗里直接填/粘 桥地址(`base_url`)、`BRIDGE_KEY`(`api_key`)、模型名,点「保存为渠道」。
   对应用户 VPS 侧 `./manage.sh info <实例>` 打印出的「交付信息」。
2. **一键登录导入**:填好桥地址与 `BRIDGE_KEY` 后,点「一键登录导入(经桥)」。
   平台后端调用桥的信息/登录端点,把返回的连接信息(base_url、key、模型列表、上下文窗口、最大输出)
   自动回填进表单,再点「保存为渠道」。

## 桥接口契约(平台作为调用方)

平台一键导入时,对用户桥发起一次 HTTP 调用:

| 场景 | 方法 | 路径(默认) | 鉴权 |
| --- | --- | --- | --- |
| 拉取实例信息 | `GET` | `{base_url}/instance-info` | `Authorization: Bearer <BRIDGE_KEY>` |
| 点按钮触发登录 | `POST` | `{base_url}/login` | `Authorization: Bearer <BRIDGE_KEY>` |

> 平台前端的「一键登录导入」按钮默认走 `POST /login`(`login=true`),
> 让桥先执行登录再返回;只想读信息不触发登录时用 `GET /instance-info`。
> 端点路径可由请求里的 `path` 字段覆盖,最终以你桥的实现为准。

**容错**:若把 `base_url` 填成了以 `/v1` 结尾的 OpenAI 端点(交付信息里的那个),
平台会自动剥掉结尾的 `/v1` 再拼接端点路径,因此两种填法都能用。

### 期望返回 JSON(至少)

```json
{
  "base_url": "http://127.0.0.1:8787/v1",
  "key": "sk-bridge-xxxxxxxx",
  "models": ["claude-opus-4-1", "claude-sonnet-4-5"],
  "model": "claude-opus-4-1",
  "context_window": 200000,
  "max_output": 32000,
  "name": "Claude 订阅-主力"
}
```

字段说明(均尽量容错,缺失不致命):

| 字段 | 含义 | 别名 | 缺省处理 |
| --- | --- | --- | --- |
| `base_url` | 回填给渠道的 OpenAI 兼容端点 | `api_base` | 缺失时回落到请求里填的桥地址 |
| `key` | 回填给渠道的 `api_key`(BRIDGE_KEY) | `api_key` / `bridge_key` | 缺失时回落到请求里填的 `BRIDGE_KEY` |
| `models` | 可用模型列表 | — | 可选;回填到「选择模型」下拉 |
| `model` | 默认模型 | — | 缺省取 `models[0]` |
| `context_window` | 上下文窗口 | — | 可选 |
| `max_output` | 最大输出 tokens | `max_completion_tokens` | 可选 |
| `name` | 渠道展示名 | — | 可选 |
| `error` | 桥自报错误(即便 HTTP 200) | — | 非空时平台直接报该错误 |

### 错误语义(平台绝不卡死)

- 桥不可达 / 连接拒绝 → `连接桥失败(请确认桥已启动且地址正确)`
- 超时 → 15s 后返回超时错误
- `401/403` → `桥拒绝鉴权,请检查 BRIDGE_KEY 是否正确`
- 其它非 `200` → 带上状态码与返回体片段
- 返回非合法 JSON → `桥返回的不是合法 JSON`
- 返回里既没有 `base_url` 也没填桥地址 / 既没有 `key` 也没填 `BRIDGE_KEY` → 明确报错

## 平台侧实现落点

- 后端扩展层:`enhanced/bridge/`
  - `bridge.go` —— 纯调用逻辑 `Import(ctx, client, ImportRequest) (ChannelDraft, error)`
  - `http.go` —— `POST /enhanced/bridge/import`(挂在需鉴权的 protected 组)
- 主干接线钩子(最小改动):
  - `internal/handler/config_ai_channel.go` —— `AIChannelUpdate` 增加 `create` 字段,
    允许「添加渠道」入口新建一条当前不存在的通道(复用现有保存/校验/应用管线);
    默认 `false` 时行为与历史完全一致。
  - `internal/app/app.go` —— 注册 `/enhanced/bridge/import` 路由(一行)。
- 前端:`web/frontend/src/pages/settings/sections/BridgeChannelModal.jsx` +
  `ProbePanel.jsx` 头部「添加 Claude 订阅号」按钮。

保存走现有 `PUT /api/config` 的 `ai_channel`(带 `create:true`)+ `POST /api/config/apply`,
因此连接测试、拉模型、选模型、故障切换、择优路由等能力对这条渠道全部自动可用。
