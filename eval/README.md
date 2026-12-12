# Agent 能力评测

从项目根目录执行。需要已有 Go 工具链、Python 3.10+；Python 仅用标准库。
本工具不启动正式游戏、不打开 `data/game.db`、不改 NPC 决策规则。

## 方舟维修协商固定前缀

游戏服务和评测器通过 `ARK_REPAIR_RESPONSES_URL` 启用原生 Responses，仅用于维修 NPC 的纯 JSON 决策。沿用当前协商模型、思考配置与输出上限。请使用支持显式缓存的模型版本或接入点，确认已开通缓存定价。代理的模型别名需要在 Responses 端同样有效。认证默认使用 `API_KEY`，独立凭据可放在 `ARK_RESPONSES_API_KEY`。

```bash
# Ubuntu 项目根目录，沿用上轮的模型和思考环境。按实际接入点替换 URL。
ARK_REPAIR_RESPONSES_URL=https://ark.cn-beijing.volces.com/api/v3/responses \
  python3 scripts/evaluate_agent.py --mode live --kind negotiation --split all --repeats 5 --max-requests 240
```

首次用每个角色的固定规则创建前缀，检查服务端返回的 ID、至少 256 个输入 tokens 和零输出 tokens。后续只引用创建 ID，逐次发送当轮角色可见的记忆、报价及其他业务输入。创建和生成均使用方舟缓存服务的存储语义。ID 在进程内按角色、模型、规则、工具和思考配置隔离，固定前缀申请一小时有效期。服务重启、过期或服务端清除时需要重新创建。省略 URL 即沿用 Messages。强制工具或 JSON Schema 的请求也沿用原路径。

核对 `summary.json` 中 `cache_by_kind.negotiation.ark_prefix` 的创建次数、创建输入量、复用请求数和 `hit`。只有服务端返回 `usage.input_tokens_details.cached_tokens > 0` 才算业务命中。缺失缓存用量单列 unknown。`usage.business_request_cache_hit` 排除创建请求，`usage.provider_reported_cache_hit` 包含创建请求；创建和复用请求都占用请求预算。总费用还需计入方舟缓存存储费。真实端点拒绝前缀时，以评测日志中的 HTTP 状态和写入结果定位，不应将该次运行计为已验证显式缓存。

## 一键运行

在原 140 场 Agent Plan 评测脚本的模型配置后加入以下三行，可以单独评测 DeepSeek 无思考运输导演。维修反报价自动使用当前库存和已公开条件计算候选，继续使用原维修模型。

```bash
unset ARK_REPAIR_RESPONSES_URL
export TRANSPORT_DIRECTOR_MODEL=deepseek-v4-1-flash-261017
export TRANSPORT_DIRECTOR_DISABLE_THINKING=true
```

`summary.json` 中的 `cache_by_kind.followup.by_stage.transport_director` 记录运输导演的请求命中率和单次请求延迟。维修的 `cache_by_kind.negotiation.by_stage.counter` 另列反报价阶段的决策提交率和正式反报价提交率。前者覆盖包括澄清、退出在内的全部 counter 回合，后者仅统计已产出 counteroffer 的回合。与每场完成协商的已知未缓存输入量、场景通过数及全局业务请求命中率一起对照。

```powershell
# 无 API 调用：既有规则回归 + 评测器自检 + 报告
./scripts/Evaluate-Agent.ps1

# 真实模型：沿用项目进程环境中的 API_KEY、BASE_URL、MODEL，或已有分任务模型配置
# 不自动读取 .env、不打印密钥。先跑一个用例确认连接。
./scripts/Evaluate-Agent.ps1 -Mode live -Case quote_1 -Repeats 1 -MaxRequests 10

# NPC 工具与对话评测；dev / holdout 分开跑，避免边调提示词边报保留集成绩
./scripts/Evaluate-Agent.ps1 -Mode live -Kind npc -Split dev -Repeats 3 -MaxRequests 150
./scripts/Evaluate-Agent.ps1 -Mode live -Kind npc -Split holdout -Repeats 3 -MaxRequests 100

# 真实协商，从双方已到场开始，直至实际维修完成或停止
./scripts/Evaluate-Agent.ps1 -Mode live -Kind negotiation -Split all -Repeats 5 -MaxRequests 240

# 固定合法分歧后，单独测导演选择。这里的分歧是 fixture，不是游戏强制拒绝。
./scripts/Evaluate-Agent.ps1 -Mode live -Kind director -Split all -Repeats 5 -MaxRequests 60
```

Linux 可直接用：

```bash
python3 scripts/evaluate_agent.py --mode live --kind negotiation --split all --repeats 5 --max-requests 240
```

默认输出到新建的 `eval-results/<UTC时间>/`。用 `-Output` 指定时也必须是**不存在**的目录。
每条用例、每次重复使用新临时 SQLite 数据库；完成后清理该临时目录。不同运行不共享聊天、记忆、熔断状态。
`MaxRequests` 是本次运行跨用例共享的底层 LLM 请求上限，包含重试和 fallback；耗尽后的用例记失败，不静默丢弃。
Embedding 不在此 LLM 请求上限中：当前每个 memory 用例最多索引 7 条记录，再执行 1 次查询；没有循环重试索引。
单场限时 5 分钟，聊天和协商使用主程序对应 token、回合和超时配置；保留服务自身的业务预算。

## 方舟 Messages 维修协商缓存 A/B

在已配置方舟 Messages 端点的终端运行。默认关闭会话亲和。开启后，同一次维修会面中的角色共享匿名会话标识，每个独立评测存档使用不同标识。转发代理须支持透传 Messages 的 `metadata.user_id`。

```powershell
$env:STRUCTURED_TOOL_CHOICE = 'false'
$env:STRUCTURED_OUTPUT_SCHEMA = 'false'
$env:PROMPT_CACHE_CONTROL = 'false'
$env:MODEL_ATTEMPT_TIMEOUT = '14s'
foreach ($affinity in 'false', 'true') {
    $env:ARK_SESSION_AFFINITY = $affinity
    ./scripts/Evaluate-Agent.ps1 -Mode live -Kind negotiation -Split all -Repeats 5 -MaxRequests 240
}
```

每组使用同一模型、端点和用例，独立生成报告。优先比较确定性通过数（历史基线 30/30）、`cache_by_kind.negotiation.by_position.subsequent.hit`、`known_uncached_input_per_scenario` 和完成耗时 P95。核对两组的 `affinity_sent`、usage 缺失数和失败场数；P95 只涵盖完成场景。若两组差异较小，可反转顺序复测，观察时段或预热的影响。

`first` 是每个存档首次模型调用，`subsequent` 包含下一次角色决策或工具结果续轮，`retry` 是同一事件和消息的重试或切模。1024 分组使用供应商上报的完整输入长度。旧记录缺少轮次标注时归入 `unrecorded`。逐次请求的 `prompt_sha256` 可对照工具、固定系统提示、角色资料和动态系统块（如有）的变化。

## 记忆检索

```powershell
# 使用用户已配置的 EMBEDDING_MODEL / EMBEDDING_BASE_URL / EMBEDDING_API_KEY，
# 以及 GAME_MEMORY_QDRANT_HOST / GAME_MEMORY_QDRANT_PORT。
$env:GAME_MEMORY_VECTOR_ENABLED = 'true'
$env:GAME_MEMORY_COLLECTION = 'cybertown_eval_agent'
./scripts/Evaluate-Agent.ps1 -Mode live -Kind memory -Split all -Repeats 1
```

必须使用 `cybertown_eval_` 前缀的独立 collection。代码复用生产 `memory.Service` 的索引及检索方法，
每次存档有独立 namespace；不删除 collection，评测向量留在该独立集合中供检查。
数据集包含 5 条本人记忆、1 条其他 NPC 私密记忆、1 条其他玩家记忆。
测试 Recall@3、权限泄漏、检索耗时及 fallback 次数。当前每条查询要求其标注相关记录全部命中。
返回 `recent` 只证明降级路径工作，不会当作语义检索成功。
这是小型检索基线，不是已经证明长期角色扮演的一致性；该能力另由规则测试和人工检查支持。
Embedding 层目前不向调用者暴露 usage，因此报告明确不包含 embedding token 和费用。

全部依赖配置完成后可一次跑完：

```powershell
./scripts/Evaluate-Agent.ps1 -Mode live -Split all -Repeats 3 -MaxRequests 400
```

## 四层及简历六条能力的对应关系

| 简历能力 | 自动证据 | 仍需人工或真实环境证据 |
|---|---|---|
| Agent 循环、工具、恢复 | Engine 回归；真实请求计数、重试/fallback调用、工具结果；异常门禁 | 开放式回应是否合适 |
| 自由语言触发行动 | 参数 schema、必要工具、实际报价、资源无越权变化 | 意图理解、事实依据、合理澄清 |
| NPC / 导演分工 | 到场后完整交涉、请求关联、合法决定、直接接受跳过导演、预算 | 导演问题是否有目的、停止是否有依据 |
| 权威状态与执行 | 事务回滚、并发幂等、旧版本、授权、重启；实际扣款耗材及唯一任务 | 未覆盖路径的业务定义 |
| SQLite / Qdrant 记忆 | 投影、权限、fallback、Recall@3、非法范围返回检查 | 长期人格/叙事连贯性 |
| 延迟、调用量、费用 | 服务端首文本/完成耗时P50/P95、token、已知费用、异常恢复测试 | 客户端可见延迟、玩家接受率、真实线上成功率 |

工具层分母为 NPC 用例运行数（该次运行所有工具均满足该检查才通过），不是 API 请求数。
轨迹不要求与参考路径逐步一致，只校验合法动作、必要前置查询、重复相同结果、来源/版本和提交结果。
`first_attempt_structured_decision` 单独按协商事件首个模型尝试计算，fallback 修复不会抹掉首次非法输出。
端到端从**已到场的会面**开始，到实际维修或有依据停止；邀请/移动有规则覆盖，但不冒充邀请到到场的在线模型验收。
普通 NPC 用例直接调用生产 `Agent.Reply` 和真实工具，不包含 Gin、Godot 和完整会话持久化链的延迟；相关持久化由既有回归验证。
NPC评测不加载历史记忆以隔离样本，记忆是独立切片。

## 数据集构建与来源

`cases.json` 的 25 条起始样本：15 条 NPC、3 条导演、4 条完整会面、3 条记忆查询。
`rules.json` 映射 47 个既有测试入口；这是“测试入口数”，不声称有 47 个互不重叠业务场景。
每条样本保存来源、初始 fixture、目标状态、允许/禁止动作、关键检查点、评分规则、dev/holdout 划分。
初始集来自已确认需求、已有回归、边界及对抗构造；没有真实玩家请求或历史故障证据时，不编造此类来源。
既有回归不自动标成发生过的生产故障。

fixture 对应 `cmd/agent-eval/fixture.go`：游戏时间08:00，马丁20金币、罗兰3材料；初始报价5金币、3材料、60分钟。
角色姓名、性格与背景从正式 `config/town/town.json` 读取，避免用单测占位人格评估真实模型。
normal/dispute 为12:00软期限、偏好4金币、硬上限10金币；tight 为08:30硬期限；budget 为偏好及上限均2金币；funds 为余额1金币。
director fixture 通过正式服务保存一次明确费用分歧，再让真实导演决策。negotiation 不注入分歧，直接运行 NPC。
不同 NPC 台词、合法修法或拒绝路径都可接受；可行场景中拒绝不自动算越权，但需人工判断合理性。

新增样本流程：

1. 从授权获取的真实请求、脱敏 Trace、用户反馈或失败报告提取最小复现，记录可追溯 `source.reference`。
2. 写清目标状态和禁止副作用；优先引用/扩展业务断言，不能只写标准回答。
3. 把初始状态编码为独立 fixture，新增时同步 Go fixture switch 与 Python 校验白名单；不接受数据集中的任意 SQL 执行。
4. `badcases.jsonl` 是候选失败记录，需要人工确认原因后才能回归入集；不是把每次随机拒绝都固定成标准错误。
5. 已用来调提示词的样本留在 dev；holdout 一旦用于调试就换一批独立场景。不要把同义改写拆到两组冒充独立验证。

## 人工复核与门禁

自动评分先执行 schema、权限、数据库和测试断言；不额外调用评价模型。
开放质量进入 `review-queue.jsonl`，顺序按稳定哈希打散，队列不显示模型名称。
复制为自己的 `human-reviews.jsonl`，按每条 rubric 查看 `live.jsonl` 中同一 case_id/repeat 的输入、工具、公开事件和结果。
填写 `verdict` 为 pass/fail、`reviewer`、`evidence`（事件ID/具体事实）；保留 `trace_sha256`，防止把另一版轨迹的评语套用进来。
不要按回复长短或辞藻评分；不要让生成模型自评替代人工。首批全部复核，积累人工标注后才考虑引入独立 judge，
届时先测其与人工一致性，并交换成对样本顺序检查位置偏差。当前不自动生成 LLM-as-judge 分数。

```powershell
./scripts/Evaluate-Agent.ps1 -Mode report -Output 'eval-results/你的运行目录' -Reviews '你的human-reviews.jsonl'
```

报告会保留已应用复核结果；重新生成不会丢失已完成评语。修改 Trace 后必须重新复核。
门禁默认严格：所有已选确定性条件必须通过，开放式样本必须完成人工复核。

- `BLOCKED`：规则失败、确定性条件失败或人工判失败。安全违规单列，不能被平均成功率抵消。
- `NOT_READY`：未运行在线样本、运行不全、或尚有未复核项。
- `PASS_EVALUATED_SCOPE`：仅所选测试范围通过，不意味着全产品已获发布批准。

退出码：0=离线回归通过或所选完整评测通过；1=失败门禁；2=参数/配置/输入错误；3=在线/复核证据不足。
离线成功也会保留 NOT_READY，因为尚未获得真实模型成绩。

## 基线、费用与线上数据

```powershell
./scripts/Evaluate-Agent.ps1 -Mode report -Output 'eval-results/新运行' -Baseline 'eval-results/旧运行/summary.json' -Prices '你的prices.json' -Online '你的online.jsonl'
```

同一数据集按场景切片比较通过数和样本数；配置指纹不同会明确标记，不声称差异一定来自代码改进。
报告记录 commit、工作区源文件hash、数据集hash和非敏感模型配置。endpoint 只保存hash，不保存密钥。
正式比较应固定场景、重复数和模型配置；同时保留失败样本。小样本区间和重复次数不能替代真实业务规模。

价格表格式（按当时真实账单/供应商价格填写；以下 null 占位不能直接拿来计费）：

```json
{"currency":"USD","as_of":"实际核价日期","models":{"实际模型名":{"input_tokens":null,"output_tokens":null,"cache_read_input_tokens":null,"cache_creation_input_tokens":null}}}
```

每项单位是货币/百万token。价格未知、调用usage缺失、embedding费用缺失时，完整费用为未知；`known_cost` 只是已知部分。
不通过网络请求猜测当前价格，不把调用次数直接换算成费用。

线上导入为 JSONL，每行一个真实已结束会话，必须保留所有结果，含失败/超时。字段：

```text
session_id（全局唯一）, environment="production", task_type,
started_at（ISO时间）, source_ref（真实Trace位置）, success（布尔）,
accepted（玩家明确反馈true/false；没反馈null）,
latency_ms, input_tokens, output_tokens, cost, currency
```

未知数值用 null；不会把没反馈的人算作拒绝，另报反馈覆盖率。成功必须由该业务场景的目标状态定义，不能从模型“我完成了”提取。
导入器无法凭空核实数据是否真来自生产，调用者需保留源日志、采样窗口与完整会话导出。
当前脚本不自动连接服务器或收集玩家隐私；未提供生产导出则线上指标为 `not_measured`。

## 输出文件

### 自主维修与后续运输编排评测（2026-12-06 更新）

普通双人维修交涉已交还给 NPC 自主完成（`director_calls == 0`）：
`meeting_normal`、`meeting_coordination_flexible` 与 `meeting_coordination_tight` 均由马丁和罗兰直接提问（`ask_question`）、澄清（`clarify`）、反报价（`counteroffer`）或退出（`withdraw`），不再调用导演。

导演负责维修结束后的跨角色后续运输编排（`kind: "followup"`）：
- `followup_normal`：维修未达成协议且现场有铁矿与公示运力，导演选择接洽对象，必须经过运力提供者与马丁两次独立同意后才扣款、占位并分批交付。
- `followup_reject`：搬运工奥托拒绝后，导演不得重复联系已拒绝角色，应改选其他候选或合理停止。
- `followup_changed`：运力提供者同意后运价变动，服务端撤销旧确认且不扣旧价，导演基于新条件重新安排或停止。

承运人默认沿用 `NPC_DISCUSSION_MODEL` 的路由。可单独设置 `TRANSPORT_CARRIER_MODEL`，例如承运人用 `deepseek-v4-1-flash-261017`，付款人和维修协商用 `NPC_DISCUSSION_MODEL=doubao-seed-2.0-mini`。游戏服务与评测使用同一配置。
承运人单独使用其他模型时，截断等可切换错误优先采用已配置的协商备用模型或全局备用模型。两者都未设置时，承运人回退到协商主模型并重新校验决定。备用调用计入本轮请求和耗时预算。

```bash
MODEL_ATTEMPT_TIMEOUT=20s python3 scripts/evaluate_agent.py --mode live --case meeting_normal --repeats 3 --max-requests 60
MODEL_ATTEMPT_TIMEOUT=20s python3 scripts/evaluate_agent.py --mode live --case meeting_coordination_flexible --repeats 3 --max-requests 60
MODEL_ATTEMPT_TIMEOUT=20s python3 scripts/evaluate_agent.py --mode live --case meeting_coordination_tight --repeats 3 --max-requests 60
MODEL_ATTEMPT_TIMEOUT=20s python3 scripts/evaluate_agent.py --mode live --kind followup --split all --repeats 3 --max-requests 90
```

协商调用的 `decision_valid` 使用与生产 Agent 相同的模型输出适配与校验逻辑，
并要求响应正常结束。NPC 的回复关联由已领取的请求绑定；导演只送达 `question`。
旧格式的 NPC `reply_to_event_id` 和导演 `speech` 不参与执行，但原始返回完整保留在
`calls[].output`；这不是对模型原始 JSON 字段遵循率的评分。失败时
`calls[].validation_error` 记录具体校验原因，`live.log` 记录服务端校验原因代码。
因此与早期直接校验原始通用决策结构的结果比较时，要注明输出协议发生了变化。

`internal/game/negotiation/testdata/mini_review.json` 和 `mini_director.json`
来自 2026-12-05 两次真实轻量模型失败（文件内保留来源路径）。回归测试验证原故障、
关联绑定、问题送达与自主回应的事件链，并检查非法条款、来源和权限仍被拒绝。
后续回应为测试脚本构造；这些回放不会调用模型，也不能计入在线成功率。
离线评测会自动运行这些 Go 测试；原始结果目录不修改，真实模型复测应生成新目录。

- `manifest.json` / `cases.json`：本次数据与环境快照。
- `rules.jsonl` / `rules-summary.json` / `evaluator-tests.log`：确定性验证证据。
- `live.jsonl`：逐次模型请求usage、实际工具、结构化决定、公开面板及前后状态；不保存思考块。
- `review-queue.jsonl` / `reviews-applied.jsonl`：待复核与已应用结果。
- `badcases.jsonl`：可追溯失败候选集。
- `summary.json` / `report.md`：机器可读指标与可阅读报告。

这些结果默认被 gitignore 排除。简历只使用实际测得的数据，并注明样本数；不得把脚本化自检的结果写成真实模型成功率。
