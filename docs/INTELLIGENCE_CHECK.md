# 降智检测

在 `/admin/intelligence-check` 管理固定账号的自动或手动检测。检测使用 vendored 的
[Ikaleio/dubias](../third_party/dubias/NOTICE) 模型指纹（`internal/lmfpd`）机制：
每轮生成随机数字序列挑战，提取模型回复的序列特征，与 dubias 参考数据及校准模型
比对，得到闭集概率和候选模型/家族排名。支持 GPT/Codex、Responses 中转、Claude、
Grok、Antigravity、Kiro 和 OpenCode 账号。检测结果表示当前样本与参考库匹配的
可信度，不用于证明上游实际模型身份。

## 目录

- [机制说明](#机制说明)
- [启用和配置](#启用和配置)
- [结果与历史](#结果与历史)
- [自动处置](#自动处置)
- [限流与额度耗尽](#限流与额度耗尽)
- [请求与代理](#请求与代理)
- [存储和任务执行](#存储和任务执行)
- [检测器数据加载](#检测器数据加载)
- [开发验证](#开发验证)

## 机制说明

每轮检测按以下流程执行：

1. 每轮生成 3 个 dubias challenge 样本，每个挑战随机选择一种内置语言模板。
   3 个挑战分别要求模型输出一段从 1 到 355 中选出的整数序列，长度在 292–332 中
   随机且互不相同；模板要求逐个位置独立选择，禁止按序计数、连续递增/递减或使用
   等差、循环、重复区块等规则模式，并禁止调用或借助任何工具（包括 Python、
   代码执行器、计算器、搜索、API、外部随机数生成器）或事先编写/运行代码；同时
   要求直接从第一个值开始输出，允许重复值但不得排序、去重或中途改写。挑战内容
   每轮随机生成，不读取旧题库配置。
2. 每个样本最多尝试 2 次。单次尝试受 `timeout_seconds` 限制；同一挑战的相邻两次
   尝试之间等待 1 秒。请求失败、响应不完整或有效数字不足时重试；中断、凭据被拒
   或账号限流/额度耗尽不会继续重试。
3. 从回复最终可见文本中提取有效数字（1–355，取最长连续段落）。样本接受门槛为
   `有效数字数 >= MinimumNumbers(expected_count)`，即
   `max(80, ceil(0.55 * expected_count))`。只有接受的样本才作为有效输出进入评分；
   原始尝试次数、解析数字数、门槛和是否接受都会记录。
4. 将样本交给 dubias 评分器（`shared-detector-v2`）：提取序列形态、分布、转移等
   特征，与参考库候选比对并排序。评分器按以下顺序确定 `analysis.decision`：
   - 有效样本数（达到 `MinimumNumbers` 的样本）为 0 时，结果为 `unscorable`，
     不产生排名；
   - 有效样本数为 1–2 个时，先检查序列形态：不像模型回复则结果为 `not_model`；
     像模型回复才为 `partial`，只产生排名，不计算概率；
   - 有效样本数为 3 个时，同样先检查序列形态：不像模型回复则结果为 `not_model`；
     像模型回复才为 `scored`，使用校准模型计算参考库闭集内的 top 候选概率
     `probability`（0–1，`probability_status=reference_calibrated`，
     `probability_scope=reference-closed-set`）。
   对于 `partial` 和 `scored`，排名给出 `prediction`（模型）、`family_prediction`
   （家族）、`results` 等字段；校准缺失或与当前检测器不匹配时，`scored` 的
   `probability` 为空。
5. 按 `confidence_threshold`（默认 `0.75`，范围 0–1）判定：
   - `normal`：评分为 `scored` 且 `probability >= confidence_threshold`；
   - `degraded`：评分为 `scored` 但 `probability` 低于阈值或缺失（未校准）；
     或 `partial` / `not_model` / `unscorable`；
   - `error`：上游请求失败、超时、响应未完整完成、参考数据加载失败或指纹评分
     失败等，不计入降智；
   - `interrupted`：服务关闭、执行租约失效、账号限流或额度耗尽跳过、配置或账号
     资格失效等，不计入判定。

旧题库设置 `questions`（含 `expected_answer` / `match_mode` 等字段）和
`judge_mode` 仅作为兼容字段保留在设置与历史结构中，不再生成检测提示词，也不再
参与 `normal` / `degraded` 判定。运行记录中的 `answer_passed` / `latency_passed`
同样只为兼容旧客户端保留，不再表示判定结果。

## 启用和配置

首次初始化时自动检测总开关关闭，已有账号不参与检测。保存配置后，开启所需账号及
总开关。新账号默认参与检测，但仍受总开关、来源开关和切组目标分组限制；此默认值
可以修改。手动检测使用已保存配置，不要求开启自动检测。

| 字段 | 默认值 | 说明 |
| --- | --- | --- |
| `enabled` | `false` | 自动检测总开关 |
| `channels` | Codex/Claude 开，Grok/Antigravity/Kiro/OpenCode 关 | 按账号来源分别控制自动检测；省略字段保留旧行为 |
| `gpt_model` / `claude_model` | `gpt-6-astra` / `claude-sonnet-4-6` | 各渠道检测模型，发送前验证账号能力 |
| `grok_model` / `antigravity_model` | 留空使用 `grok-4.5` / `gemini-4-hydrogen-medium` | 新增来源的检测模型，仍须属于该账号支持的模型目录 |
| `kiro_model` / `opencode_model` | 留空使用 `claude-sonnet-4.6` / `glm-5.3` | 对应来源的检测模型，仍须属于该账号支持的模型目录 |
| `reasoning_effort` | `high` | GPT / Codex 推理强度；其他来源不发送此字段 |
| `confidence_threshold` | `0.75` | dubias 闭集概率达到该值判为 `normal`，范围 0–1；省略字段按默认值处理 |
| `judge_mode` | `answer` | 旧机制字段，仅兼容保留，不参与判定 |
| `questions` | 兼容旧默认值 | 旧题库字段，仅兼容保留，不参与检测或判定；保存时仍接受旧结构校验 |
| `interval_seconds` / `retry_seconds` | 300 / 60 | 正常检测间隔及异常后重试间隔，范围 1–86400 |
| `timeout_seconds` | 180 | 单个样本单次尝试的请求超时，范围 1–3600 秒 |
| `concurrency` | 4 | 手动和自动检测共享的运行上限，范围 1–100 |
| `retention` | 200 | 每账号终态历史保留数，范围 1–10000 |
| `new_accounts_enabled` | `true` | 仅影响以后创建的账号 |
| `action` | `none` | `none`、`pause` 或 `switch_group` |
| `degrade_threshold` / `recover_threshold` | 2 / 1 | 连续未通过及恢复阈值，范围 1–1000 |
| `target_group_id` | 0 | 切组时必须指定与账号渠道相容的有效分组 |
| `adaptive_enabled` / `pause_initial_seconds` / `pause_max_seconds` / `recovery_initial_seconds` / `recovery_min_seconds` | `false` / 1800 / 172800 / 300 / 120 | 可选的自适应退避策略，字段边界和状态迁移见 [自适应降智检测退避](INTELLIGENCE_BACKOFF.md) |

每次运行会并发发送 3 个样本请求；`concurrency` 限制全局同时运行的任务数，不限制
单个任务内的样本请求数，也不限制每日用量。检测间隔按账号分别计算，从每次检测
结束开始计时。默认每个正常账号每小时最多约 12 次自动检测，账号较多时可能持续有
任务在运行。只需检测一次时，保持总开关关闭，使用账号上的「立即检测」。重复保存
相同的账号检测开关会保留原定时间，实际从关闭切换到开启时可立即参与调度。

“自动检测来源”提供 GPT/Codex、Claude、Grok、Antigravity、Kiro、OpenCode 六个
独立开关。以账号的来源识别，不按所调用模型的名字识别：Antigravity 内的 Claude
模型仍属于 Antigravity。只自动检测 GPT 时，开启 Codex，关闭其余五项，再开启总
开关并保存。账号自身的自动检测开关也须开启；来源开关不修改账号选择、历史或已有
处置。

关闭来源会停止新增、领取该来源的自动任务，并隐藏未运行任务的转圈和下次检测时间。
已执行的请求可正常结束，仍遵守配置版本、凭据代次和人工状态的提交保护。
重新开启来源后，原有账号选择恢复参与；手动“立即检测”不受自动来源开关影响。
新增账号的默认参与状态同时受来源开关和 `new_accounts_enabled` 控制。
Grok、Antigravity、Kiro、OpenCode 默认关闭，避免升级后意外产生新的上游用量。

```json
{"channels":{"codex":true,"claude":false,"grok":false,"antigravity":false,"kiro":false,"opencode":false}}
```

以上为设置字段示例，保存 API 时仍须提供完整配置与当前 `revision`。
旧客户端省略新增字段保存时，不会覆盖已保存的来源开关和检测模型；省略
`confidence_threshold` 时按默认值 `0.75` 保存。

配置通过 `PUT /api/admin/intelligence-check/settings` 整体保存，API 使用
`revision` 检查并发编辑，冲突返回 409。`confidence_threshold` 超出 0–1 或不是
数值时，服务端返回 400；管理后台会在值非法时阻止保存（包括 Ctrl/Cmd+S），不会
显示保存成功。`questions` / `judge_mode` 仅为旧客户端兼容而接受，若省略不影响
检测；旧客户端如携带非法旧题库结构仍会按校验规则拒绝。

## 结果与历史

| 状态 | 显示 | 含义 |
| --- | --- | --- |
| `queued` / `running` | 等待执行 / 检测中 | 尚无判定结果 |
| `normal` | 绿色 `#22c55e` | `decision=scored` 且校准闭集概率达到 `confidence_threshold` |
| `degraded` | 红色 `#ef4444` | 评分低于阈值或缺少校准，或 `partial` / `not_model` / `unscorable` |
| `error` | 深红色 `#991b1b` | 请求失败、超时、响应不完整、参考数据加载或评分失败等，不能判为降智 |
| `interrupted` | 已中断 | 服务停止、执行租约失效、账号限流或额度耗尽、配置/资格失效等，不参与判定 |

运行记录包含配置快照、请求模型、响应模型、推理强度、发起来源、`duration_ms`、
token 用量（输入 / 输出 / 推理 / 缓存）、最终输出、错误、自动处置、执行上下文，
以及指纹检测字段：

- `challenges`：本轮挑战 `id`、`expected_count`、`prompt`；
- `samples`：每个样本的 `index`、`challenge_id`、`expected_count`、`state`、
  `output`、`parsed_numbers`、`minimum_numbers`、`accepted`、`duration_ms`、
  `response_model`、`error`、`attempts` 和 token 用量；每个样本仍保留自己的
  `output`、`response_model`、token 用量和 `attempts`；`attempts` 记录每次尝试的
  `attempt`、`state`、`duration_ms`、`parsed_numbers`、`minimum_numbers`、
  `accepted`、`response_model`、`error`、token 用量和可选的 `effective_context`；
- `analysis`：dubias 完整分析结果，包含 `decision`、`prediction`、
  `prediction_name`、`family_prediction`、`family_prediction_name`、按得分排序的
  `results`、`ranking_score`、`probability`、`probability_status`、
  `probability_scope`、`calibration`、`used_outputs`、`diagnostics`、`sequence`、
  `method`、`model_version` 和 `evidence`；
- 顶层摘要包含 `prediction`、`probability`、`decision` 和 `detector_built_at`
  （参考库 `built_at`，标识本次使用的参考数据版本），以及汇总的 `output`、
  `response_model`、token 用量和 `effective_context`。

顶层汇总字段按以下规则生成：`input_tokens` / `output_tokens` / `reasoning_tokens`
/ `cached_tokens` 为各样本对应字段之和（`cached_tokens` 为各
`sample.cached_tokens` 之和）；`response_model` 按样本顺序取首个非空值；
`output` 将各样本非空 `output` 以 `"\n\n"` 连接；`effective_context` 按样本和
尝试顺序取首个非空的 `attempt.effective_context`。每个 `attempt` 的
`effective_context` 为可选字段，记录该次请求的实际执行上下文。

历史记录仍保留兼容字段 `judge_mode`、`question`、`answer_passed`、`latency_passed`；
运行快照会清空 `settings.questions`，且旧题目不再参与评分或轮换。

账号表格、卡片及详情直接共用业务健康条的 `AccountStatusBar` 组件，检测条每格
对应一次检测，显示最近 20 次终态结果。通过率只计算正常 /（正常 + 未通过），
没有可判分结果时显示 `--`。悬浮查看摘要，点击色块打开该次详情。状态条摘要包含
`prediction`、`probability`、`duration_ms` 和 `completed_at`（并保留兼容列
`question_name`），不加载完整响应正文。
状态徽标后提供紧凑的检测和历史图标；等待及执行期间显示转圈。历史弹窗支持分页，
可切换此账号自动检测。关闭账号自动检测后隐藏检测条，仍可查看历史或手动检测。
当前页摘要批量轮询，页面隐藏时暂停。

## 自动处置

仅 `normal` 和 `degraded` 改变降智/恢复连续次数；请求错误及中断既不增加也不打断
降智连续次数（开启自适应且处于暂停恢复确认时，错误或中断会重置恢复确认进度，见
[自适应降智检测退避](INTELLIGENCE_BACKOFF.md)）。达到阈值可暂停业务调度或切换分组，
账号继续参与已启用的检测以观察恢复。

- 暂停使用独立的检测暂停标记。恢复只解除本功能拥有的暂停，不会启用手动禁用
  的账号或清除鉴权、额度等其他状态。关闭暂停策略后，已有暂停不自动解除。
- 切组保存原完整分组集合，恢复时还原仍存在且渠道未改变的原分组。关闭切组
  策略后，已有切组仍可按恢复阈值还原。
- 手动修改账号调度开关取消旧动作归属并重置连续计数。手动修改分组取消旧分组
  还原资格；包括写入相同值及批量操作。独立的检测暂停不因仅修改分组而解除。
- 运行期间修改配置、调整账号调度或更换凭据，旧结果只保留历史，不影响评分或处置。
  旧自动任务结束或执行租约到期时，仍参与检测的账号会保留已安排的未来检测时间。
  如果没有未来计划，则按当前策略重新计时，防止下一次扫描立即重复检测。

## 限流与额度耗尽

账号限流或额度耗尽时，自动检测不向上游发送请求，也不产生检测记录；检测条显示
「等待额度恢复」。判定与新请求的调度口径一致，包括：

- 账号处于用量或限流冷却（上游 429、用量上限、瞬时限流）；
- 5h/7d 用量窗口已打满，且未由积分顶替；
- Antigravity 配额门禁、Grok 额度耗尽；
- 检测模型自身处于限流或额度类冷却。

等待期间不改变连续次数、异常重试退避和最近一次结果。到预计恢复时刻、或最晚一个
检测间隔后重新判断，因此提前重置（如使用重置券、手动恢复账号）也能及时恢复检测。
已排队的自动任务在发送前会再判断一次；检测请求本身被上游以限流或额度拒绝时，记为
`interrupted` 而非 `error`。手动「立即检测」不受等待影响。鉴权失败、账号错误，以及
仅由自动暂停阈值挡住的账号不属于此类。

## 请求与代理

检测固定账号，复用现有 Codex/Responses/Claude/Grok/Antigravity/Kiro/OpenCode
请求执行路径和账号身份配置；Grok 按模型目录选择后端协议和地址；自定义检测模型清空
后恢复来源默认值，旧客户端省略字段则保留原值。Antigravity 走其专属执行器并归一化
为 Responses SSE，不套用 Codex 的账号级 429 冷却。
检测请求遇到 OAuth 401 时按既有执行器刷新一次；最终仍为 401 或上游返回明确
凭据撤销/停用错误时，运行结果记为 `error`（不计为降智）。只有开启自适应调度，
或账号来源为 Antigravity 时，`credential_rejected` 才会写入该凭据代际的
`blocked_credential_generation` 并暂停其自动检测；其他来源在未开启自适应调度时
不会因本次拒绝阻断后续自动检测。更新凭据（代际变化）后恢复自动检测，显式手动
检测仍可用于验证修复，成功时清除阻断。
不换号兜底、不注入质量测试的 HTML 指令、不将管理员浏览器身份转发给上游。
每个样本要求协议成功终态，仅使用最终可见答案，不从思考内容或工具参数取答案；
最终答案超过 256 KiB 记为样本错误。

检测仅使用账号绑定代理；未绑定时明确直连，绑定失败时记录错误且不回退直连。
检测不继承分组代理、全局代理池、全局单代理、Resin 或环境代理。
客户端身份、指纹和时区仍按原账号/全局配置解析。普通业务出站规则保持不变。

检测会产生上游用量，日志使用内部来源 `intelligence_check`，不归到用户 API Key。
历史中的错误和输出经过既有凭据脱敏，执行租约令牌不返回管理 API。

## 存储和任务执行

SQLite 和 PostgreSQL 初始化时新增 `intelligence_check_settings`、
`intelligence_check_accounts`、`intelligence_check_runs` 三张表及相应索引、
新账号初始化触发器。迁移可重复执行，已有账号默认关闭检测。历史摘要列保存
`prediction`、`probability`、`duration_ms`、`completed_ms`（及兼容的
`question_name`），状态条查询无需解析完整 `run_json`。

数据库事务约束共享检测并发及每账号最多一个活动任务，并使用租约和执行者令牌
拒绝过期提交。任务领取时刷新配置快照，冻结来源特定模型、推理强度和检测策略，
但不再冻结旧题目（快照中 `questions` 为空）；结果和自动处置同事务提交；调度变化
通过现有 outbox 同步。历史按账号清理，原质量测试的表和接口继续保留。

每个任务的执行上下文和最小领取租约长度为
`RunLeaseSeconds = timeout_seconds * 2 + 30` 秒，覆盖每个样本最多 2 次尝试、
同一挑战相邻两次尝试间 1 秒重试延迟以及首次加载参考数据。过期运行标记中断；
检测也遵守本实例账号硬并发上限，忙时重新排队。样本请求失败、超时或有效数字不足
时，同一挑战最多尝试 2 次，相邻尝试间等待 1 秒。

API 列表和请求格式见 [API 文档](API.md#降智检测)。

## 检测器数据加载

检测器实现 vendored 自 [Ikaleio/dubias](https://github.com/Ikaleio/dubias) 的 Go
SDK，位于 `internal/lmfpd`，固定在上游 commit
`567fb2bf8c381a30f5871a7311babc1530cb7492`，包含其嵌入的挑战模板，按 MIT 许可
使用。来源与许可声明见 [third_party/dubias/NOTICE](../third_party/dubias/NOTICE)
（同目录含 `LICENSE`）。参考数据不随仓库打包，运行时从 dubias 数据源下载或本地加载。

- `DUBIAS_DATA_DIR`：指定本地参考数据目录，需包含 `unified_bank.json`（参考库
  模型、`built_at` 等）和 `shared_detector.bin`（检测器数据）。设置后直接读取本地
  目录，不下载、不使用下载缓存。
- `DUBIAS_CACHE_PATH`：覆盖下载缓存文件路径；设置 `DUBIAS_DATA_DIR` 时仍直接读取
  本地目录，不使用下载缓存。默认位于操作系统缓存目录下的
  `lmfpd/data.bin`（Linux 使用 `$XDG_CACHE_HOME` 或 `~/.cache`，Windows 使用
  `%LOCALAPPDATA%` 或 `~/AppData/Local`，macOS 使用 `~/Library/Caches`）。
- 未设置 `DUBIAS_DATA_DIR` 时，按顺序尝试
  `https://lm.ikale.io/data/` 和
  `https://cdn.jsdmirror.com/npm/lmfpd-data@latest/` 下载 `bundle.json` 与
  分片数据；数据布局版本为 `lmfpd-data-v1`，检测器版本为 `shared-detector-v2`。
  下载请求遵循 `HTTPS_PROXY` / `HTTP_PROXY` / `NO_PROXY` 环境变量。
- 下载成功的数据以 `bundle.json` + `shared_detector.bin` 写入缓存；缓存可读时优先
  使用缓存，超过 24 小时在后台刷新（stale-while-revalidate）。缓存缺失或损坏时
  重新下载；缓存写入失败只会导致下次重新下载。
- 参考数据在进程内加载一次并缓存；服务启动后在后台以 3 分钟超时预加载，避免首次
  检测承担初始下载时间。加载或下载失败不会缓存错误，下次检测会重试并在日志中
  提示；`DUBIAS_DATA_DIR` / `DUBIAS_CACHE_PATH` 变更需重启进程后重新加载。
- 每次运行将参考库 `built_at` 记录为 `detector_built_at`，便于对照所用数据版本。

## 开发验证

```bash
go test -race -count=1 ./internal/intelligencecheck ./internal/lmfpd
go test -race -count=1 ./admin ./database -run 'Intelligence'
go test -race -count=1 ./auth ./proxy ./proxy/wsrelay -run 'AccountBound|BoundEgress|UpstreamTrace'
npm --prefix frontend test
npm --prefix frontend run typecheck
npm --prefix frontend run test:intelligence
npm --prefix frontend run build
```

浏览器用例使用模拟接口，需要先安装 Playwright Chromium。管理端与数据库的降智
检测测试使用 fake detector，不下载真实参考数据。
PostgreSQL 行为集使用隔离 schema，设置 `CODEX2API_TEST_POSTGRES_DSN` 后运行
`go test -race -count=1 ./database -run '^TestIntelligenceCheckPostgres$'`。
