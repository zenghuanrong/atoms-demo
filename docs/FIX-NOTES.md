# 修复说明（本轮收尾快照）

> 状态口径：**本轮收尾阶段没有再部署**。线上 `/root/app/atoms-server` 运行的是此前构建的旧二进制；`internal/llm/llm.go` 的超时 / token 调整仍在工作区**未提交、未部署**。下面「已验证」仅指此前已部署版本上实测通过的项；「未验证」指本轮未在最终二进制上复验。

## 一、改动文件与对应问题

| 文件 | 改动解决的问题 |
| --- | --- |
| `internal/intent/intent.go` | 意图闸门：已有版本里的评价性 / 方向性反馈被误判成 clarify；问句「支持吗」被修改动词「支持」提前吃掉 |
| `internal/intent/intent_test.go` | 补充评价 / 期望 / 问句 / 新建 / 工具 / 无版本正反例，含「支持吗」回归用例 |
| `web/app/page.tsx` | 发送后不清空、无本地气泡；刷新后待确认 / 待应用卡片丢失；方案卡落库方式写死不可改 |
| `web/lib/api.ts` | 非安全上下文下 `crypto.randomUUID` 兜底、会话参数迁移等基础能力（前人未提交改动，本轮保留） |
| `.gitignore` | 忽略 `.db.env`、`.vibe-create.json` 等本地文件 |

## 二、意图判定规则（`internal/intent`）

判定顺序：空消息 → 工具直呼 → 修改动词 → 反馈 / 方向句 → 新建动词 → 技能包 → 问句 → clarify。

1. **评价性不满反馈**（仅 `hasVersion=true`）：正则 `evalRE` 命中「不够 + 形容词」及贬义评价词（不够好看 / 太丑 / 难看 / 不好用 / 不满意…）。
2. **描述期望效果的需求句**（仅 `hasVersion=true`）：同时命中期望口吻词（希望 / 想要 / 可以 / 会出现 / 样子…）与具体效果词（种类 / 页面 / 选 / 颜色 / 列表 / 按钮 / 筛选…），且长度 ≥ 10 字；两类词同时命中才判 revise，避免「可以吗」客套句误判。
3. **问句剥离（stripAskWords）**：规则 2 匹配修改动词前，先把 `askWords`（怎么用 / 是什么 / 为什么 / 能不能 / 可不可以 / 支持吗…）从文本剥掉，再用剥离后的文本匹配 `modifyVerbs`。
   - 「支持吗」→ 剥空 → 不走修改 → 落到问句分支 → `ask/clarify`；
   - 「能不能加一个筛选」→ 剥掉「能不能」后仍命中「加」→ 仍是 `modify_app/revise`，正常修改请求不被误杀。
4. **保留的闸门**：必须有版本；命中新建动词仍走 `new_app/generate`；问句不走修改；工具意图保留 `kind=tool_call`（严格模式 action=clarify，`INTENT_ALLOW_DIRECT_TOOL=1` 时直接执行）；无版本纯评价仍是 clarify；未做「有版本就算 revise」的粗暴兜底。

## 三、前端发送态与刷新恢复（`web/app/page.tsx`）

- **即时清空 + 乐观气泡**：发送开头捕获原文后立即清空输入框，并追加一条本地乐观用户消息；消息列表把服务端 user 消息与乐观项合并，**按文本去重**，避免同一条消息两个气泡；刷新后落库消息替换乐观项。
- **发送中禁用**：busy（planning / generating / applying）时发送按钮与输入框 disabled，防撞后端全局单任务锁。
- **刷新三态恢复**：读取 `GET /api/projects/{id}/pending`：
  - `awaiting_confirm` → 恢复方案卡 + 确认按钮；
  - `awaiting_apply` → 恢复 diff 卡 + 应用 / 放弃按钮；
  - `error` → 错误气泡 + 重试；
  - `generating / applying` 用本会话观测计时，超 5 分钟视为中断落错误态（pending 接口未回时间戳，后续可切服务端时间判定）。
- **方案卡落库方式选择器**：`kind=interactive`（纯前端，内存态，不落库）/ `kind=data`（Postgres 落库）；默认取 `plan.kind`，切到 data 且无实体时给默认主数据（items：名称、备注）；确认方案仍走现有 `confirmPlan` → `/resume`，后端接口未改。数据存服务端 Postgres，刷新 / 重启 / 发布页读同一份。

## 四、线上已验证（此前部署版本上实测通过）

- 意图接口：已有版本「不够好看」「鱼的种类可以选，页面上会出现这条鱼实际的样子」→ `modify_app/revise`；无版本「不够好看」→ `clarify`；「做个计算器」→ `new_app/generate`；「现在几点了」→ `tool_call`（开关开启时 action=tool）；「这个怎么用」→ `ask/clarify`。
- 前端 bundle 已含新增文案；`/health` 与首页 200。
- 补丁链路：diff → 应用 → 落成新版本，`mode=patch`、1 个 hunk，未退回整份重写。
- 记录持久化：data 应用写入记录后，重启 atoms 与发布页 `/p/{slug}` 读到同一份数据。

## 五、尚未验证 / 已知遗留

- **复杂应用三案例全部未生成成功**：俄罗斯方块、销售数据看板、画板（或粒子沙盘）均在 resume → `[generate]` 节点失败，错误为 `context deadline exceeded (Client.Timeout exceeded while awaiting headers)`，等响应头超时。归类：**模型侧超时问题**，不是契约 / 校验问题——小请求探测 2s 返回 200，planner 为规则调用不经过模型，产物未走到 validate 阶段。注意：部署的旧二进制仍是 150s 超时；工作区 `llm.go` 已把超时调到 320s、max_tokens 调到 24000，但**未提交、未部署**，三案例是否恢复需在该改动部署后重测。
- **「支持吗」问句修复的线上复验未在最终二进制上完成**：代码层已修复并有单测覆盖；此前部署的版本抽到过 `ask/clarify`，不作为最终结论。
- `generating` 超 5 分钟中断分支未被真实触发（线上没有可观察的卡死 running run）。
- 真实会话 `86ee884d-32a1-4253-8a26-300147c292dd` 及其项目全程只读，未做写操作。

## 六、本轮测试数据与残留

- 本轮自测项目（session `smoke-20261210-*`，4 个：tetris / tetris2 / dashboard / editor）均为 error 态、无版本、无记录，对应 4 个测试 run 已通过 `/discard` 接口清掉。
- 线上其余 `generating / patching / awaiting_*` run 归属真实会话或其它 worker，未触碰。
