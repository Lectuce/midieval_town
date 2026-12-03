
# Cyber Town

> Agent-Driven Narrative RPG

一款正在开发中的 AI 单人叙事 RPG。玩家来到一座依赖铁矿贸易的中世纪小镇，通过自由语言与商人、铁匠、守卫和酒馆老板交涉，调查一辆离奇失踪的铁矿货车。

项目的重点不是让大模型“扮演整个世界”，而是让 Agent 成为游戏系统中的受限参与者：NPC Agent 理解玩家表达、维持角色立场并申请合法行动；确定性的 GameService 保存事实、校验规则并执行状态变更；导演 Agent 只在关键事件后规划可验证的后续机会。

## 项目亮点

- **自由语言驱动玩法**：玩家无需从固定选项中选择，可以直接询问、解释、交涉或提出条件。
- **Agent 与规则分层**：模型负责语言理解和开放式决策，任务、证据、位置与奖励始终由游戏服务裁决。
- **角色级上下文隔离**：会话按 `WorldID + PlayerID + NPCID` 隔离，NPC 只获得自己的身份与对话历史。
- **可控的工具调用**：共享 Engine 通过服务端选定的 ToolSet 限制能力，并将不可授权的调用挡在规则边界之外。
- **流式游戏对话**：Gin 提供 SSE 接口，Godot 客户端可以逐段展示 NPC 回复。
- **可恢复的权威状态**：SQLite 持久化世界、玩家、NPC、任务、证据和对话；初始化不会覆盖已有存档。
- **并发与幂等保护**：玩家位置使用版本号做乐观并发控制；对话使用 `request_id` 避免重复模型调用和重复落库。

## 核心玩法

第一版围绕“失踪的铁矿货车”展开：

1. 玩家向商人马丁了解失踪货物并接受调查任务。
2. 玩家在小镇中移动，与不同 NPC 交谈，拼接各自掌握的信息。
3. 玩家前往货车现场进行调查，游戏服务根据任务状态、坐标和楼层校验行为。
4. 找到的证据被写入存档，并在后续对话和任务流程中成为可验证事实。
5. 领取货物凭证，通过交付按钮完成调查任务并获得一次性奖励。
6. 向罗兰取得维修报价，转交马丁，或邀请双方会面并旁听自主协商。
7. 报价与反报价必须绑定合法修法和需求版本，确认与开工再次校验；后续继续补齐导演的具体澄清，让协商影响真实维修结果。

## 架构设计

```mermaid
flowchart LR
    Godot[Godot 客户端] -->|HTTP / SSE| API[Gin API]
    API --> Dialogue[NPC 对话服务]
    API --> Game[GameService]
    Dialogue --> Engine[共享 Agent Engine]
    Engine --> LLM[LLM API]
    Engine --> Tools[受限工具集]
    Tools --> Game
    Dialogue --> DB[(SQLite)]
    Game --> DB
    DB -. 协商分歧事件 .-> Director[导演 Agent · 已有基础编排]
    Director -. 合法计划 .-> Game
```

### 职责边界

| 模块 | 职责 | 是否拥有最终决定权 |
| --- | --- | --- |
| NPC Agent | 理解玩家表达、生成符合人设的回应、申请角色行动 | 否 |
| 导演 Agent | 根据公开分歧组织澄清、请求反报价或停止，不替角色同意 | 否 |
| Agent Engine | 执行模型—工具循环，控制轮数、超时和工具权限 | 否 |
| GameService | 校验位置、任务、证据、物品和状态版本 | 是 |
| SQLite | 保存可恢复的权威游戏状态与对话记录 | 是 |

这条边界解决了生成式游戏最关键的问题：NPC 可以灵活回应，但不能因为一句台词就凭空创造证据、完成任务或发放奖励。

## 当前进度

更新日期：2026-12-03。以下“已有实现”指本地源码中已有对应入口和逻辑，
不代表本次已执行完整测试或确认 Linux 正在运行相同版本。

| 能力 | 状态 |
| --- | --- |
| 小镇、玩家与 6 名 NPC 的配置化初始化 | ✅ 已完成 |
| 玩家坐标、楼层与版本号持久化 | ✅ 已完成 |
| 共享 Agent Engine 与工具调用循环 | ✅ 已完成 |
| NPC 人设提示词与独立对话历史 | ✅ 已完成 |
| 普通 HTTP 对话与 SSE 流式输出 | ✅ 已完成 |
| 请求幂等、会话串行化与基础限流 | ✅ 已完成 |
| 货车任务接受、现场范围校验与证据入库 | ✅ 已完成 |
| Godot 网页对话、调查、背包和报价面板 | 已有实现；部署后需按实际网页验收 |
| 凭证领取、任务提交、物品校验与一次性奖励 | 已有实现 |
| NPC 已知事实、委托查询与维修报价工具 | 已有实现；不等于完整出示证据或物品交换系统 |
| 维修报价取得、转交和双方确认 | 已有实现 |
| 维修耗材、付款、游戏时间结算及货物装载/运输服务 | 已有规则实现；不等于全部玩法已在客户端接通 |
| 邀请、NPC 自主回应、会面移动与位置插值 | 已有实现 |
| 会面发言查询、旁听面板与插话接口 | 已有实现；需结合实际部署验证体验 |
| 自动报价评估、反报价及有限导演编排 | 已有基础事件链与 PlanDiscussion |
| 马丁的持久化维修需求、罗兰的合法修法目录 | 已实现，并已绑定首次报价、会面反报价、确认和维修执行 |
| 报价修法/需求版本与旧存档兼容 | 已实现可重入迁移；旧报价保留但不能静默确认、协商或开工 |
| 紧凑对话面板 | 已改为对话/委托/维修协商页签、响应式底部面板和内部滚动 |
| NPC 本人需求/能力、公开条件与问题关联 | 第四步已接通：按角色注入，公开字段由权威数据取值，问题/用途/关联保存在事件载荷中 |
| 导演具体问题选择、基于新条件的进展判断 | 第五步已接通：公开依据校验、具体问题送达、关联回答、信息版本去重及有限反报价；真实模型与网页连续验收待部署 |
| 协商协议自动接通维修执行及结果查询 | 第六步已接通：执行授权、原子扣款/耗材、重启补查、游戏时间结算和公开执行回执 |
| 会面与报价卡的执行结果展示 | 第七步代码已接通：修法、问题/回复关联、待开工/维修中/完成/受阻、游戏时间与重新打开后的状态恢复；本地验收与 Web 导出通过 |
| 导演游戏价值的连续场景验收 | 待完成，不能以模型调用成功替代 |
| 玩家与 NPC 长期记忆 | 已接入代码：按所有者保存经历、异步向量索引、普通对话/自主协商检索、玩家“经历 [J]”面板；Qdrant/Embedding 实际服务联调与 Linux 部署待验证 |
| 模型分级与失败降级 | 已接入代码：按聊天/邀请/协商/导演配置模型、有限重试与备用模型、熔断、流式中断保护、持久化请求防重放及协商失败停止；真实模型质量/成本与 Linux 部署待验证 |

> Godot 客户端源码位于 `frontend/`。Linux 的进程、存档和网页导出包属于部署状态，须单独核对。
> `agreed` 只表示协议成立；是否开工以会面接口的 `execution` 为准：`pending` 待检查、`repairing` 已开工、`completed` 已完成、`blocked` 执行受阻。实际货车维修完成状态为 `ready`。
> 旧协议不会自动获得新增执行授权；受阻记录保存原因且不循环重试。现有游戏时钟推进维修，关闭服务期间不自动补算离线时间。

## 技术栈

长期记忆的配置、数据边界与验收步骤见 [玩家与 NPC 长期记忆接入](docs/game-long-term-memory.md)。
模型角色配置、预算、错误处理与验收见 [模型分级与降级策略](docs/model-routing-and-fallback.md)。

- **客户端**：Godot
- **服务端**：Go、Gin
- **Agent**：Anthropic Go SDK、自研模型—工具执行循环
- **存储**：SQLite（权威状态与会话）
- **长期记忆**：SQLite 保存有来源的经历，Qdrant 按世界、玩家与角色隔离进行语义检索（可选启用，不承担任务、物品或世界事实判断）
- **通信**：REST、Server-Sent Events

## 快速开始

### 环境要求

- Go `1.26.5`（以 `go.mod` 为准）
- 一个与 Anthropic Messages API 兼容的模型服务

### 1. 配置模型

当前程序直接读取环境变量，不会自动加载 `.env`：

```powershell
$env:API_KEY = "your-api-key"
$env:MODEL = "your-model-name"

# 使用兼容服务时再设置
$env:BASE_URL = "https://your-endpoint.example/v1"
```

### 2. 启动游戏服务

```powershell
go run .
```

服务默认监听 `http://127.0.0.1:18080`。可通过 `SERVER_ADDR` 覆盖，例如
`SERVER_ADDR=127.0.0.1:9000 go run .`。首次启动会根据 `config/town/town.json`
创建 `data/game.db`；后续启动会保留已有存档。

### 3. 验证核心接口

```powershell
# 查询玩家
Invoke-RestMethod http://127.0.0.1:18080/api/player

# 接受货车调查任务
Invoke-RestMethod `
  -Method Post `
  http://127.0.0.1:18080/api/quests/missing_iron_cart/accept

# 与商人对话
$body = @{
  request_id = [guid]::NewGuid().ToString()
  message = "那辆铁矿货车最后在哪里出现？"
} | ConvertTo-Json

Invoke-RestMethod `
  -Method Post `
  -ContentType "application/json" `
  -Body $body `
  http://127.0.0.1:18080/api/npcs/merchant/chat
```

流式对话端点为：

```text
POST /api/npcs/:npcID/chat/stream
```

它以 SSE `delta` 事件发送增量文本，并以 `done` 事件返回已经持久化的完整结果。

## API 概览

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| `GET` | `/api/player` | 查询当前玩家状态 |
| `GET` | `/api/player/memories` | 玩家经历；`q` 语义检索，未提供时按 `before` 游标翻页；不接受其他玩家/NPC 的身份参数 |
| `PUT` | `/api/player/position` | 保存坐标、楼层和状态版本 |
| `POST` | `/api/npcs/:npcID/chat` | 获取完整 NPC 回复 |
| `POST` | `/api/npcs/:npcID/chat/stream` | 以 SSE 获取流式 NPC 回复 |
| `GET` | `/api/quests/:questID` | 查询任务定义与玩家进度 |
| `POST` | `/api/quests/:questID/accept` | 接受任务 |
| `POST` | `/api/investigation-points/abandoned_cart/inspect` | 调查废弃货车并记录证据 |
| `POST` | `/api/investigation-points/abandoned_cart/claim` | 领取货物凭证 |
| `GET` | `/api/player/inventory` | 查询背包 |
| `POST` | `/api/quests/:questID/complete` | 交付凭证并结算奖励 |
| `GET` | `/api/player/repair-proposals` | 查询玩家取得的报价卡 |
| `POST` | `/api/npcs/:npcID/repair-proposals/:proposalID/deliver` | 转交报价 |
| `POST` | `/api/negotiations` | 发起会面邀请 |
| `GET` | `/api/negotiations/:id` | 查询会面、公开发言和当前报价 |
| `POST` | `/api/negotiations/:id/messages` | 会面中插话 |
| `POST` | `/api/negotiations/:id/cancel` | 明确取消会面 |
| `GET` | `/api/player/negotiations/latest` | 查询最近会面 |
| `GET` | `/api/npcs/positions` | 查询 NPC 权威位置 |

当前接口使用固定的开发身份 `town-1 / player-1`，尚未实现生产级账号与鉴权。

## 项目结构

```text
.
├── main.go                      # 游戏 HTTP 服务及后台任务入口
├── frontend/                    # Godot 项目和网页交互脚本
├── config/town/                 # 世界、玩家与 NPC 初始配置
├── internal/agent/engine/       # 可复用的模型—工具执行核心
├── internal/game/               # 权威状态、任务、调查与 SQLite 存储
├── internal/handler/            # HTTP 参数校验与响应映射
├── internal/npc/                # NPC 提示词、Agent 与对话服务
├── internal/director/           # 导演计划生成与旧协调事件处理
├── internal/negotiation/        # 邀请、移动与自主协商后台调度
├── internal/rouster/            # Gin 路由注册
└── docs/                        # 开发大纲与早期技术方案
```

## 测试

```powershell
go test ./...
go vet ./...
```

Agent Engine 使用假模型覆盖两条关键路径：直接文本回复，以及工具调用后继续生成最终回复。测试不需要真实 API Key。

会面前端专项验收（PowerShell）：

```powershell
.\scripts\Test-MeetingUI.ps1
```

该脚本用临时 SQLite 数据库生成真实服务层快照，再由 Godot 检查问题/回复关联、反报价、
维修各状态、重复快照、旧响应过滤及三种屏幕尺寸。模型决定是预设测试输入，不能代替在线模型验收。
测试不会读写实际 `data/game.db`。

导出本次完整 Web 包（PowerShell）：

```powershell
.\scripts\Export-Web.ps1
```

默认写入项目旁 `cybertown-builds/web-时间戳` 新目录。可用 `-GodotExe` 指定引擎路径。
脚本先导入再导出，同时检查退出码与脚本错误日志，核对关键脚本是否入包，生成
`build-info.json` 和 Linux 可直接读取的 LF 格式 `SHA256SUMS`。上传时使用整个新目录，
不混用不同批次的 HTML、JS、WASM 和 PCK。`verification/`、`tests/` 不包含在发布包中。

## 路线图

1. 已建立马丁需求和两种修法，并将修法/需求版本接入首次报价、反报价、确认和执行。
2. 已按角色注入本人需求/能力，支持选择公开条件，持久化具体问题、用途及请求关联。
3. 已接通导演具体问题、公开来源校验、NPC 关联回答、自主反报价与进展去重；领域流程测试通过，未作真实模型演示。
4. 已接通协议后的确定性开工、重启补查和公开结果查询；扣款/耗材/任务/执行回执原子提交，完工按游戏时间结算。
5. 第七步代码已完成：会面面板与报价卡展示真实执行结果，支持关联回复、重新打开和旧响应保护；本地前端/领域测试与 Web 导出通过。
6. **尚待实际验收**：同步 Linux 后端与完整网页包，使用真实模型连续验证直接同意、澄清后反报价、受阻/结束及离开后继续。用户本次要求先完成代码，未部署，不把预设决定的测试当成导演实际选题质量证明。

马丁决定自己的需求和付款偏好，罗兰决定修法与接单条件；玩家无需代填协调目标。
后续以 [`docs/npc-negotiation-implementation-guide.md`](docs/npc-negotiation-implementation-guide.md)
中的 **2026-11-09 正式实施基线**为准，按第 12 节实施、第 13～14 节验收。
这些本地文档和 AGENTS.md 当前被 Git 忽略，普通推送不会自动同步它们。

详细方向见 [`docs/cybertown-development-outline.md`](docs/cybertown-development-outline.md)。早期架构讨论保留在 [`docs/medieval-town-agent-plan.md`](docs/medieval-town-agent-plan.md)，如有冲突，以当前开发大纲和实际代码为准。

## 设计原则

```text
玩家自由表达
→ NPC Agent 理解并提出合法行动
→ GameService 校验、执行并保存真实变化
→ 重要事件触发导演 Agent
→ 导演提出可执行的后续计划
→ GameService 再次校验并落地
→ 玩家在世界中看到变化
```

**模型负责可能性，规则负责真实性。**
