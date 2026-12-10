# Atoms Full

一句话生成可交互应用：先拆方案，确认后写代码，经过静态校验，存入 Postgres，并可发布成公开链接。

线上入口：<http://14.103.134.242>（火山引擎 ECS，纯 IP 访问，无需登录）

## 技术栈

- 前端：Next.js 15（静态导出到 `web/out`），单页工作台
- 后端：Go + chi + Eino compose graph（`plan -> generate -> validate`，静态中断 + checkpoint 恢复）
- 数据库：Postgres 16（项目、版本、消息、记录、运行、Eino checkpoint）
- 生成物：单文件 HTML，零外链，数据只能通过 `window.atomData` 读写
- 预览：`iframe sandbox + postMessage` 数据桥
- 发布：`/p/{slug}`，发布页用 `fetch('/api/apps/{slug}/records')` 数据桥

## 目录

```
cmd/server/          Go 服务入口
cmd/einotest/        Eino 中断/恢复验证程序
internal/api/        HTTP、SSE、records、发布路由
internal/graph/      Eino 图：plan / generate / validate
internal/planner/    规则化方案拆解
internal/llm/        模型网关（兼容旧 Atoms 网关）或 Ark 直连
internal/htmlex/     模型输出抽取、旧网关 shim 清理
internal/validate/   结构、体积、零外链、脚本语法、atomData、重复 id 校验
internal/shim/       预览/发布注入的数据桥与 CSP
internal/store/      Postgres 存储层、checkpoint store
web/                 Next.js 工作台
```

## 本地运行

后端：

```bash
cp .env.example .env
# 填 DATABASE_URL，可选 MODEL_GATEWAY_URL 或 MODEL_BASE_URL / MODEL_API_KEY / MODEL_NAME
go build -o /tmp/atoms-server ./cmd/server
set -a && . ./.env && set +a
PORT=8090 WEB_ROOT=$PWD/web/out /tmp/atoms-server
```

前端：

```bash
cd web
npm install
npm run build
# 产物在 web/out，由 Go 服务静态托管
```

打开 `http://127.0.0.1:8090/`。

## 增量修改

已有版本的项目再次提交要求时，走独立流程，不再整份重生成：

1. `POST /api/projects/{id}/revise` 创建 `mode=patch` 的任务，方案继承上一版，只替换摘要。
2. Eino 补丁图 `atoms_patch`（`patch -> [interrupt] -> apply`）先跑 `patch` 节点：
   - 直连模型可用（`MODEL_BASE_URL` + `MODEL_API_KEY` + `MODEL_NAME` 都配了）时，模型按补丁协议只输出 SEARCH/REPLACE 块（aider 风格三标记），后端用 `internal/patch` 逐块做唯一匹配并作用到上一版 HTML。锚点先逐字匹配，再忽略行尾空白、再忽略行首尾空白；出现 0 次或多于 1 次都判失败。
   - 只有旧网关（只能回整份 HTML）或补丁没命中、校验不过时，自动回退整份重写，并把原因写进 `note`。
3. 候选版本与行级 diff（`internal/patch.Diff`，上下文 3 行）先存进 `runs.candidate_html / diff / strategy`，SSE 推 `diff` + `awaiting_apply`，**不落版本**。
4. `POST /api/projects/{id}/resume` 确认后进入 `apply` 节点，重新校验再创建新版本。
5. `POST /api/projects/{id}/discard` 放弃，版本号不变；`GET /api/projects/{id}/pending` 供刷新或进程重启后恢复待确认状态。

实测（staging + mock 模型）：15KB 应用做一次标题+页脚改动，模型只回了 404 字符补丁文本，diff 命中 2 处，确认后生成 v2；进程重启后待确认补丁仍可应用。

## 工具、技能包与意图识别

一条消息进来先判"用户到底想干嘛"，再决定走哪条链路。

1. `internal/intent`：规则分类器，输出 `new_app / modify_app / tool_call / ask / clarify`，并带上命中的技能包、要执行的工具、槽位、置信度、判定理由，以及真正要走的动作 `action`（`generate / revise / tool / clarify`）。
   - 有历史版本 + 修改动词（改/加/删/换/优化…）且不是"新建"→ `modify_app`，`action=revise`
   - 命中新建动词或技能包关键词 → `new_app`，`action=generate`
   - 短句里出现"几点 / 算一下 / 随机数 / 字数"等触发词 → `tool_call`；默认 `action=clarify`（见下面的意图闸门），设 `INTENT_ALLOW_DIRECT_TOOL=1` 才放行直连工具
   - 问句 → `ask`，`action=clarify`
   - 其余一律 `clarify`（不再兜底当成新建应用），返回 `hint` 和 2 条 `examples`

**意图闸门**：只有 `new_app` 和 `modify_app`（且已有版本）会真正动手。`clarify` 时后端不建 run、不调模型，`generate` / `revise` 直接返回 `422 {ok:false, hint, examples, intent}` 并把这句和引导语写进对话；前端把输入框内容原样留着，展示一张引导卡（提示 + 可点击示例，点一下就填进输入框），用户改一句再发。这样"你好""随便弄一下"这类话不会莫名生成一个应用，也不会把上一版改坏。

2. `internal/skillpack`：7 个技能包（客户台账、待办清单、开销记账、库存、计算工具、时间工具、笔记）。命中后给方案补实体字段、页面视图、设计基调和交互要点，字段以用户自己写的为准；技能 id 与要点会写进 `plan.skill / plan.skillHints`，一路带到生成提示词里。
3. `internal/toolkit`：服务端工具注册表，当前 5 个只读工具 `now / calc / uuid / rand_int / text_stats`，10 秒超时、参数上限 32KB，每次调用写 `tool_calls` 审计表。`calc` 是自写的递归下降求值器，不执行任何代码。
4. 生成的应用通过平台注入的 `window.atoms.tools` 调工具：预览走 `postMessage` 转发到 `/api/projects/{id}/tools`，发布页走 `POST /api/apps/{slug}/tools`；CSP 仍然禁掉 `fetch`，生成物只用桥、不直接联网。
5. 校验（`internal/validate`）新增工具检查：允许 `atoms.tools.call`，但调到未注册的工具会直接判失败。

行为上的差异：

- 工作台发消息前会先调 `POST /api/intent`，返回 `action=clarify` 就不发 `/generate`、不建项目，只显示引导卡。
- `action=tool`（需 `INTENT_ALLOW_DIRECT_TOOL=1`）：直接执行工具并给出结果，不建项目、不调模型、不占生成锁，项目开着也照办，版本不变。
- 其余情况仍是原来的"方案确认 → 生成"或"补丁/重写 → diff 确认"。

## 环境变量

| 变量 | 说明 |
| --- | --- |
| `DATABASE_URL` | Postgres 连接串，必填 |
| `MODEL_GATEWAY_URL` | 兼容旧 Atoms 网关的生成接口（`{requirement, appKey, previousHtml}`，SSE `artifact`） |
| `MODEL_BASE_URL` | Ark/OpenAI 兼容接口的 base URL，例如 `https://ark.cn-beijing.volces.com/api/v3` 或 Agent Plan 的 `https://ark.cn-beijing.volces.com/api/plan/v3` |
| `MODEL_API_KEY` | 模型 key（Agent Plan 要用专属 key） |
| `MODEL_NAME` | 模型名，例如 `ark-code-latest` |
| `WEB_ROOT` | 静态前端目录，默认 `./web/out` |
| `PUBLIC_BASE_URL` | 发布链接的公开域名，例如 `https://atoms-full.thevibehosting.com` |
| `PORT` | 监听端口，默认 `80` |

生成（`generate`）优先走 `MODEL_GATEWAY_URL`；增量修改要真补丁必须配齐 `MODEL_BASE_URL` / `MODEL_API_KEY` / `MODEL_NAME`，否则自动降级成“整份重写 + diff 确认”。

## 接口

- `GET /health`
- `GET/POST /api/projects`
- `GET /api/projects/{id}`
- `POST /api/intent`（意图识别：`{text, projectId}` → `{kind, action, skill, tools, slots, confidence, reason, hint, examples}`）
- `GET /api/skills`、`GET /api/tools`（技能包与工具清单）
- `POST /api/tools/run`（没有项目时直接调工具）
- `POST /api/projects/{id}/generate`（SSE：`intent` / `step` / `plan` / `awaiting_confirm` / `artifact` / `tool` / `answer` / `error` / `done`）
- `POST /api/projects/{id}/revise`（SSE：`intent` / `step` / `diff` / `awaiting_apply` / `tool` / `answer` / `error` / `done`）
- `POST /api/projects/{id}/resume`（方案确认或补丁确认都走这里，按任务 `mode` 路由到对应的 Eino 图）
- `POST /api/projects/{id}/discard`（放弃待确认补丁）
- `GET /api/projects/{id}/pending`（读取待确认的方案或补丁）
- `POST /api/projects/{id}/restore`
- `POST /api/projects/{id}/publish`
- `POST /api/projects/{id}/records`（预览数据桥）
- `POST /api/apps/{slug}/records`（发布页数据桥）
- `POST /api/projects/{id}/tools`、`POST /api/apps/{slug}/tools`（应用运行时调用工具）
- `GET /p/{slug}`

匿名会话通过请求头 `X-Atoms-Session` 传递；发布页不需要会话，按 slug 访问。

## 已知边界

- 方案节点目前是规则化拆解（叠加技能包），不是 LLM planner；生成节点才会调用模型。
- 意图识别是规则版，没有接模型分类；`clarify`（含提问、闲聊、工具直呼）只给引导，不生成，也不回答。想恢复"问几点/算一下"直接出结果，启动时设 `INTENT_ALLOW_DIRECT_TOOL=1`。
- 工具目前只有内置只读工具，没有写操作（发消息、写日历）和二次确认；自定义工具注册未开放。
- 生产环境当前通过 `MODEL_GATEWAY_URL` 复用旧最小 Atoms 应用的 Ark 网关，所以线上增量修改实际跑的是“整份重写 + diff 确认”；配上方舟/Agent Plan 直连 key 后无需改代码即可切到真补丁。
- 补丁锚点必须是原文里逐字存在的连续完整行；模型写省略号或半句时会被判失败并回退整份重写。
- 免费 Vibe 实例 256MB，已把 Postgres 调到低内存配置，Go 侧设置 `GOMEMLIMIT`；并发生成有全局单任务锁。
- `iframe` 沙箱允许脚本、表单和模态框，不允许同源；生成物不允许 `localStorage` / `fetch`，避免绕过数据桥。
