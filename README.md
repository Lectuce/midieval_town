# 多Agent自主协商与调度引擎

一辆运送铁矿的货车失踪了。玩家可以向商人马丁接下委托，用自己的话向镇民打听线索，找到货车后带回凭证。调查结束后，车怎么修、谁愿意付钱、铁矿怎么运回来，还要由镇上的人商量。

项目基于 **Go、Gin、Godot 4.7、SQLite 和 Anthropic Go SDK** 构建。**NPC Agent** 根据角色掌握的信息和自身利益作决定，**导演 Agent** 在跨角色交涉遇到分歧时组织下一次互动，**GameService** 校验并执行交付、扣款、维修和运输。玩家可以在报价卡上邀请双方见面，旁听、插话，也可以离开去做别的事。

---

## 整体架构

```mermaid
flowchart TB
    Web["Godot Web 客户端<br/>小镇地图 · 对话 · 报价卡 · 经历"]
    API["Gin HTTP API<br/>REST · SSE 流式对话"]
    NPC["NPC Agent<br/>角色对话、报价与自主回应"]
    Worker["协商后台任务<br/>送达、到场、发言队列与执行检查"]
    Director["导演 Agent<br/>澄清分歧、请求反报价、联系承运人"]
    Engine["Agent Engine<br/>任务路由、工具白名单、有限重试"]
    LLM["模型服务"]
    Game["GameService 与游戏规则<br/>知识来源、报价版本、物品、资金、游戏时间"]
    DB[("SQLite 游戏存档")]
    Memory["经历归档与检索"]
    Vector[("可选 Embedding + Qdrant")]

    Web <-->|HTTP / SSE| API
    API -->|玩家对话| NPC
    API -->|调查、交付、发起邀请| Game
    Game <--> DB
    Worker <--> Game
    Worker <-->|邀请与提议| NPC
    Worker <-->|公开分歧与后续安排| Director
    NPC --> Engine
    Director --> Engine
    Engine --> LLM
    Engine -->|NPC 获准使用的工具| Game
    NPC --> Memory
    Memory --> DB
    Memory --> Vector
```

---

## 核心玩法与界面

| 玩法 | 玩家操作与可见结果 |
| --- | --- |
| **货车调查** | 靠近马丁按 `E` 交谈，在委托页接下调查。到废弃货车旁检查现场、领取货物凭证，再回到马丁身边点击交付，完成任务并领取一次性奖励。 |
| **自由对话与报价卡** | 向镇民询问线索，或向铁匠罗兰询问维修条件。报价卡列出价格、耗材与工时，玩家可以亲自转交马丁，也可以邀请双方当面商量。 |
| **NPC 会面** | 两人同意出席且行动条件允许后，马丁前往铁匠铺。会面面板显示谁提出了问题、谁作了回应以及当前报价。关闭面板后，后端仍按剩余轮次推进协商。 |
| **维修与分批运矿** | 双方确认后，报价卡显示待开工、维修中、完成或受阻原因。维修谈不拢且现场仍有铁矿时，后续提议可以转向分批运输，会面面板显示承运人、预计送达时间和已入库重量。 |
| **玩家经历** | 按 `J` 翻阅自己的对话、调查发现和会面公开记录。启用向量检索后，可以输入问题查找相关经历。 |

---

## 核心系统设计

### 1. NPC 对话与工具调用（`internal/npc`、`internal/agent/engine`）

- **角色上下文**按世界、玩家和 NPC 隔离。询问“马丁收到报价了吗”时，角色可以查询自己收到的提议和已知事实。玩家在别处说过的话，需要经过转交或会面送达，才能进入另一名角色的判断依据。
- **模型与工具循环**按任务选择模型和工具集。普通聊天通过 SSE 逐段返回文本，报价等操作调用后端工具；同一会话串行处理，通过 `request_id` 识别重复提交。模型调用有轮数、超时与重试上限，流式回复已经显示文字后发生中断，客户端保留中断状态，避免拼接另一份回答。[模型路由与降级策略](docs/model-routing-and-fallback.md)

### 2. 维修协商与导演编排（`internal/director`、`internal/game/negotiation`）

马丁有自己的用车时间、期望价格和本次委托的付款上限。罗兰可以在两种修法之间权衡，工时和耗材取自服务端修法目录。即使玩家提出“材料少用一点，今天就修完”，罗兰能给出的新条款仍受下表约束。

| 修法 | 耗材 | 游戏工时 | 可报价范围 |
| --- | ---: | ---: | ---: |
| 更换损坏部件 | 3 份 | 60 分钟 | 4–8 枚钱币 |
| 修整可用旧件 | 2 份 | 120 分钟 | 3–6 枚钱币 |

1. **直接接受。** 报价送达后，NPC 根据本人需求决定是否接受。双方直接确认时跳过导演。
2. **澄清或反报价。** 出现公开分歧时，导演可以请马丁说明最迟何时用车，或请罗兰根据已公开的条件重报。请求发给指定角色，回答关联原问题。角色可以保留原条件、提出新报价或退出。
3. **确认或停止。** 新报价重新收集确认。后台按请求和信息版本去重，缺少新条件或达到调用预算时结束协商。玩家无需逐个打开对话来传递每次回应。

### 3. 协议执行与替代运输（`internal/game/repair`、`internal/game/transport`）

- **维修执行。** `agreed` 表示双方已确认条款。后端收到执行授权后，再次检查报价版本、余额、耗材与货车状态，在同一事务中扣款、扣料并创建维修任务。游戏时钟推进至完工时间后，货车状态变为 `ready`。会面接口的 `execution` 单独记录开工与完工结果。
- **分批运输。** 脚夫每批可运 40 千克，酒馆老板每批可运 20 千克。后端按现场余量计算批数、总费用和总工时，导演依据公开条件选择联系谁或停止。承运人和马丁分别确认当前提议后，后端按游戏时间将每批铁矿计入商人仓库。[运力配置](config/town/transport-options.json)

### 4. 长期记忆与检索（`internal/game/memory`）

SQLite 按存档、世界、玩家和记忆所有者保存有来源的经历。启用 Qdrant 后，后台异步为经历建立向量索引；检索命中后回 SQLite 核对归属并读取正文。向量服务不可用时，NPC 可使用本人近期经历。对话保留原说话者，任务完成、付款和物品交付仍以对应的游戏记录为准。[长期记忆设计](docs/game-long-term-memory.md)

---

## Agent 评测结果

2026-12-15 在版本 `4094249` 上使用豆包与 DeepSeek 分任务运行 28 个用例，每例重复 5 次，覆盖 NPC 对话、维修协商和替代运输。每场使用独立的临时 SQLite 存档。下表统计自动断言通过的场次，维修场景从双方已到场开始。[评测用例](eval/cases.json) · [同组运行脚本](scripts/eval_cache_140.sh)

| 场景 | 自动检查通过 | 检查内容 |
| --- | ---: | --- |
| NPC 对话与工具 | 75 / 75 | 闲聊、资源查询、报价创建、知识边界及行动授权 |
| 维修协商 | 20 / 30 | 自主交涉、常规报价、预算或余额不足、紧迫用车期限 |
| 替代运输 | 33 / 35 | 导演选择承运人或停止、参与方回应及后续状态 |

该轮独立规则检查通过 **64/64** 项。294 次业务模型请求中，供应商确认 **255 次缓存命中（86.7%）**，分母排除 4 次前缀创建请求。140 场均已运行，12 场未通过自动断言，140 场的发言与决策质量仍待人工复核，综合验收状态为 `BLOCKED`。运行配置、统计口径和报告字段见[评测说明](eval/README.md)。

---

## 技术栈

| 模块 | 技术选型 |
| --- | --- |
| 客户端 | Godot 4.7、GDScript、Web 导出、JavaScript 浏览器流式对话桥接 |
| 后端与通信 | Go 1.26.5、Gin、REST、Server-Sent Events |
| Agent | Anthropic Go SDK、自研模型与工具执行循环、按任务路由、可选方舟 Responses 前缀缓存 |
| 存档与记忆 | SQLite（`modernc.org/sqlite`）、可选 Embedding 服务与 Qdrant |
| 测试与评测 | Go test、Godot headless、Node.js 流式对话测试、Python 评测器 |

---

## 本地启动

### 1. 启动 Go 后端

在仓库根目录打开 PowerShell，配置支持 Anthropic Messages API 和工具调用的模型服务。程序从当前进程读取环境变量。将示例中的密钥、模型 ID 和服务地址替换为实际值。

```powershell
$env:API_KEY = '你的 API Key'
$env:MODEL = '你的模型 ID'
$env:BASE_URL = 'https://api.anthropic.com'

go run .
```

默认监听 `127.0.0.1:18080`，可通过 `SERVER_ADDR` 修改。首次启动根据 `config/town/` 创建 `data/game.db`，以后启动沿用该存档。在另一个终端查询当前玩家即可检查后端连接。

```powershell
Invoke-RestMethod http://127.0.0.1:18080/api/player
```

### 2. 运行 Godot Web 客户端

使用 Godot 4.7.2 和匹配的 Web 导出模板。编辑器可打开 `frontend/project.godot` 查看场景；在线对话与货车调查使用浏览器接口，完整游玩请运行 Web 导出包。

```powershell
.\scripts\Export-Web.ps1 -GodotExe 'C:\Tools\Godot\godot_console.exe'
```

将 `-GodotExe` 替换为本机路径。脚本默认在仓库同级的 `cybertown-builds/web-时间戳/` 输出 `town.html`、JS、WASM、PCK 和校验清单。Web 客户端请求同源的 `/api/*`。例如，安装 Caddy 后，在**导出目录**中保存以下 `Caddyfile`，即可同时提供游戏文件并转发 API。

```caddyfile
http://localhost:8080 {
    handle /api/* {
        reverse_proxy 127.0.0.1:18080
    }
    handle {
        root * .
        file_server
    }
}
```

在该目录执行 `caddy run --config Caddyfile`，浏览器打开 [本地小镇](http://localhost:8080/town.html)，靠近商人按 `E` 开始调查。

### 3. 启用向量记忆（可选）

默认使用 SQLite 保存和回顾经历。要启用语义检索，先在仓库根目录运行 `docker compose up -d qdrant`，在启动 Go 的终端设置 `GAME_MEMORY_VECTOR_ENABLED=true`、`EMBEDDING_MODEL`、`EMBEDDING_BASE_URL` 和相应密钥，再启动后端。Qdrant 默认使用 gRPC 端口 `6334`。[环境变量与联调步骤](docs/game-long-term-memory.md)

---

## 测试与诊断

从仓库根目录运行。Agent 评测脚本需要 Python 3.10+，会面界面检查需要 Godot。

```powershell
# Go 规则回归与静态检查
go test ./...
go vet ./...

# 浏览器 SSE 解析与会面界面回归
node --test frontend/verification/web_dialogue_stream.test.cjs
.\scripts\Test-MeetingUI.ps1 -GodotExe 'C:\Tools\Godot\godot_console.exe'

# 离线评测：执行规则测试与评测器自检
.\scripts\Evaluate-Agent.ps1

# 真实模型：跑一次报价场景，最多发起 10 次模型请求
.\scripts\Evaluate-Agent.ps1 -Mode live -Case quote_1 -Repeats 1 -MaxRequests 10
```

会面界面检查用服务层快照验证提问与回复的对应关系、反报价、执行回执和面板重开。Agent 评测默认将报告写入 `eval-results/<UTC 时间>/`，可在 `summary.json` 查看各场景通过数、模型请求数、延迟和缓存用量，在 `badcases.jsonl` 查看失败用例。[评测指南](eval/README.md)

---

## 目录结构

```text
.
├── main.go                  服务装配、世界初始化与后台任务
├── config/town/             小镇角色、会面路线与运输能力
├── frontend/                Godot 场景、游戏面板、Web 桥接与界面验证
├── internal/
│   ├── agent/               模型客户端、执行引擎、路由与调用预算
│   ├── npc/                 角色上下文、对话、工具与自主回应
│   ├── director/            维修分歧编排与替代运输提议
│   ├── negotiation/         邀请、移动、发言与维修执行的后台调度
│   ├── game/                世界、任务、背包、报价、协商、运输与记忆
│   ├── handler/             HTTP 请求与响应
│   └── rouster/             Gin 路由注册
├── cmd/agent-eval/          使用游戏服务和临时存档的评测入口
├── eval/                    场景样本、规则清单与评测指南
├── scripts/                 Web 导出、界面检查与评测脚本
└── docs/                    记忆检索与模型路由设计
```
