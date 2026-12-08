# Claude 订阅号渠道 —— 平台侧外壳与登录模块对接契约(内嵌登录模块形态)

本功能在「系统设置 → 模型与工具 → 模型通道与连接测试」里新增入口
**「添加 Claude 订阅号」**。形态:平台内加一个按钮 →(手动填 / 一键登录导入)→
回填成一条普通的 `openai_compatible` 渠道 → 连接测试 / 拉模型 / 选模型(与其它渠道一致)。

## 严格边界(务必理解)

- **登录 / OAuth / 凭据存储 / setup-token / 请求指纹 / 防封,全部由用户自写的「登录模块」负责,
  本仓库一行都不写、不实现、不调外部登录、不背书。**
- 平台只提供:**接入点(hook)+ 按钮 + 调用 + 等待/轮询 + 回填 + 渠道的保存/测试/拉模型/选择**。
- 登录逻辑留空给用户的模块对接;**未注册登录模块时,平台自动回退为「只支持手动填」**。
- 用订阅登录态驱动平台自动调用的合规/封号风险由用户自负,与本入口无关。

## 平台侧实现落点

- 后端扩展层:`enhanced/subscription/`
  - `provider.go` —— 登录入口 hook(`LoginProvider`/`LoginPoller`)、注册 API、结果→渠道草稿归一
  - `http.go` —— `GET /enhanced/subscription/status`、`POST /enhanced/subscription/login`、`POST /enhanced/subscription/poll`
- 主干接线钩子(最小改动):
  - `internal/handler/config_ai_channel.go` —— `AIChannelUpdate` 的 `create` 字段,允许「添加渠道」新建一条通道(复用现有保存/校验/应用管线);默认 `false` 时行为与历史完全一致。
  - `internal/app/app.go` —— 注册 `subscription.New().RegisterRoutes(protected)`(一行)。
- 前端:`web/frontend/src/pages/settings/sections/SubscriptionChannelModal.jsx` + `ProbePanel.jsx` 头部「添加 Claude 订阅号」按钮。

---

## A. 你的登录模块(你写)如何注册

在你的包里实现登录逻辑,并在 `init()` 时把它挂到平台的注册点。平台启动即能发现。

```go
package yourloginmodule

import (
    "context"
    "cyberstrike-ai/enhanced/subscription"
)

func init() {
    // 阻塞式(a):阻塞到登录完成或超时,直接返回结果/错误。
    subscription.Register(func(ctx context.Context, account string) (subscription.LoginResult, error) {
        // account 是前端「账号/实例名」输入框的值(可能为空)。
        // 在这里执行你的 Claude 订阅登录:开浏览器 OAuth / 邮件确认 / setup-token,随你。
        // 期间请尊重 ctx(ctx.Done() 到了就尽快返回 ctx.Err(),平台已设超时)。
        return subscription.LoginResult{
            BaseURL:       "http://127.0.0.1:8787/v1",
            Key:           "sk-...",                       // = BRIDGE_KEY
            Models:        []string{"claude-opus-4-1"},    // 可选
            Model:         "claude-opus-4-1",              // 可选;缺省取 Models[0]
            ContextWindow: 200000,                          // 可选
            MaxOutput:     32000,                           // 可选 = max_completion_tokens
            Name:          "Claude 订阅-主力",              // 可选:渠道展示名
        }, nil
    })

    // 异步方案(b)可选:若登录是异步的(等邮件授权),改成立即返回 Pending+Handle,
    // 再实现 RegisterPoller 供平台轮询。见下方 §C。
}
```

> 平台把这个包 import 进来即可触发 `init()` 注册(例如在平台的某个装配点空导入
> `_ "你的模块路径"`)。注册点是 `subscription.Register` / `subscription.RegisterPoller`,
> 不是裸包级变量,避免并发读写竞态。

### `LoginResult` 字段(权威)

| 字段 | Go 类型 | JSON | 含义 | 缺省 |
| --- | --- | --- | --- | --- |
| `BaseURL` | string | `base_url` | 回填给渠道的 OpenAI 兼容端点 | **必填**,空则平台报错 |
| `Key` | string | `key` | 回填给渠道的 `api_key`(BRIDGE_KEY) | **必填**,空则平台报错 |
| `Models` | []string | `models` | 可用模型列表 | 可选,回填「选择模型」下拉 |
| `Model` | string | `model` | 默认模型 | 缺省取 `Models[0]` |
| `ContextWindow` | int | `context_window` | 上下文窗口 | 可选 |
| `MaxOutput` | int | `max_output` | 最大输出 tokens | 可选 |
| `Name` | string | `name` | 渠道展示名 | 可选 |
| `Pending` | bool | `pending` | 仅异步(b):登录进行中 | 见 §C |
| `Handle` | string | `handle` | 仅异步(b):轮询句柄 | 见 §C |

---

## B. 平台端点(平台已实现,给你参考)

### `GET /enhanced/subscription/status`
前端据此判断是否展示「一键登录导入」按钮。
```json
{ "registered": true }
```

### `POST /enhanced/subscription/login`
按钮点击触发。请求:
```json
{ "account": "主力" }
```
响应二选一:
- 已完成 → `{ "draft": { "provider":"openai_compatible","base_url":"...","api_key":"...","model":"...","models":[...],"context_window":200000,"max_completion_tokens":32000 } }`
- 进行中(异步 b)→ `{ "pending": true, "handle": "<id>" }`

未注册登录模块 → `HTTP 501 { "error":"...请改用手动填写...", "registered": false }`。

### `POST /enhanced/subscription/poll`(异步 b)
```json
{ "handle": "<id>" }
```
响应同 `/login`:仍 `{pending:true,handle}` 或最终 `{draft}`。

---

## C. 异步登录(登录要点邮件)——二选一,告诉平台用哪种

- **(a) 阻塞式**:`LoginProvider` 阻塞到登录完成或超时,直接返回最终 `LoginResult`/`error`。
  平台单次调用超时默认 **8 分钟**(`subscription.New().Timeout`,已设成 ≥ 登录模块阻塞上限;
  需要再长可构造 `&Service{Timeout: ...}`),前端那条登录请求也等到约 9 分钟,好让平台的 504 文案先回来。
  按钮会一直转圈等它返回。**最简单,推荐先用这个。** 请在实现里尊重 `ctx`(到期尽快返回)。
- **(b) 轮询式**:`LoginProvider` 立即返回 `{Pending:true, Handle:"<你生成的id>"}`;
  另外 `subscription.RegisterPoller(func(ctx, handle) (LoginResult, error){...})`。
  平台每 **3s** 调一次 `/poll`,最多约 **6 分钟**,直到你返回 `{Pending:false, ...最终结果}` 或 `error`。

## D. 容错(平台绝不卡死)

- 未注册 → 501,前端回退只手动填。
- 登录模块返回 `error` → 502,错误文案原样展示。
- 超时(ctx 到期)→ 504。
- 返回 `Pending:true` 但没给 `Handle` → 502(约定缺失)。
- 返回缺 `base_url` / `key` → 502,明确报错。
- 登录模块内部 `panic` → 平台兜住,502,不拖垮平台。

## E. 手动填(不依赖登录模块,随时可用)

弹窗里可直接填/粘 `base_url`、`BRIDGE_KEY`(= `api_key`)、模型名,点「保存为渠道」。
对应你 VPS 侧 `./manage.sh info <实例>` 打印出的「交付信息」。这条不走登录模块。

## F. 保存之后

保存走现有 `PUT /api/config` 的 `ai_channel`(带 `create:true`)+ `POST /api/config/apply`,
因此连接测试、`/config/list-models` 拉模型、选择/切换模型、故障切换、择优路由等能力对这条渠道全部自动可用,
**与其它渠道完全一致,无需另造**。

## G. 登录阶段展示(弹窗里实时显示"读邮件 / 授权中 / 完成")

平台只负责**接收并暂存阶段 + 前端轮询展示**;登录/读邮件/浏览器自动化那段逻辑仍全在你的
login-module 里,平台不碰、不校验阶段取值(**未知阶段原样透传显示**)。

### flow_id 全自动,你不用生成也不用管理
- **平台前端在你点登录时自动生成一个 `flow_id`**,随 `POST /enhanced/subscription/login` 一起发,
  并自动按它轮询阶段。你**完全不碰 flow_id 的生成/传参/轮询**。
- 平台把这个 `flow_id` 放进 ctx,你的 Go 适配器用 `subscription.FlowID(ctx)` 就能取到它。
- 你唯一要做的,是把"登录走到哪一步"这个**只有你 login-module 才知道的信号**按这个 flow_id 回报给平台。
  阶段的"信号源"物理上在你代码里(平台无从得知读邮件/授权走到哪步),所以只能你来;**但完全可选**——不报就只是弹窗转圈。

### 上报阶段(两种任选,推荐 (A) 你的 node 零改动)
- **(A) Go 适配器轮询你现有的 `/flow/status` 转推(推荐,node 不用改)**:
  适配器拿到 `flowID := subscription.FlowID(ctx)` 后,起个 goroutine 轮询你 login-module 现有的
  `http://127.0.0.1:18900/flow/status`,把拿到的阶段转调 `subscription.ReportProgress(flowID, stage, detail)`。
  这样你的 node login-module 一行都不用改,flow_id 只在平台 + 适配器之间流转。
- **(B) node 直接 HTTP 推**:把 `flowID` 透传进调 node 的请求体,node 推进时自己 POST:
  ```json
  POST /enhanced/subscription/login/progress
  { "flow_id": "<平台给的 flowID>", "stage": "reading_email", "detail": "正在读取第 2 封邮件" }
  ```

`stage` 建议取值(**不强制、不校验**):`reading_email` / `waiting_email` / `authorizing` / `done`;
前端对这几个给了中文标签,其它值原样显示。`detail` 是可选自定义文案,给了就优先显示 `detail`。

### 前端轮询
`GET /enhanced/subscription/login/progress?flow_id=<uuid>` →
`{ "found": true, "stage": "authorizing", "detail": "...", "at": "..." }`,
没有上报过返回 `{ "found": false }`(前端回落为转圈 +「登录进行中…」)。前端每 2s 轮询一次,登录结束即停。

> 阶段展示是纯增强:你的 login-module 不上报也完全不影响登录成功,只是弹窗显示转圈而非具体阶段。

### 已附带的 drop-in 适配器(你那边零 Go 代码)
仓库已带 `enhanced/subscription/login_local.go` —— 平台侧的调用外壳(纯 HTTP 转发,不含任何登录/凭据逻辑):
`init()` 里注册登录入口,阻塞式调 `POST 127.0.0.1:18900/login`,并后台轮询你现有的
`GET 127.0.0.1:18900/flow/status?account=<account>` 把阶段(方式 A)转报给平台。**你的 node login-module 一行不用改。**
要对接的地址/字段**只在这一个文件**:
- login-module 根地址 → 常量 `loginModuleBaseURL`(默认 `http://127.0.0.1:18900`)
- `/login` 返回字段 → `loginResp{base_url,key,model,context_window,max_output_tokens}`
- `/flow/status` 返回字段 → `flowStatusResp{stage,detail}`;轮询按 login-module 要求带
  `?account=<URL 编码的 account>` 定位登录流(不带会一直返回 `idle`,阶段显示不出来)

名字/地址对不上就改这一处,其它文件不动。不想用一键登录(只手动填)可直接删掉本文件。

> 权威契约以本文件为准;对接规范参考 `/mnt/project-files/deploy/claude-订阅登录模块对接规范.md`。
