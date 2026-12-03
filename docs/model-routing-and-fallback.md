# 模型分级与降级策略

2026-12-03 本地代码实现。适用于当前单玩家的聊天、邀请、维修协商和导演链路。
没有替用户部署 Linux，也没有完成真实模型的延迟、质量和费用对比；不宣称更便宜的模型必然合格。

## 分级依据

按服务端的任务类别选择模型，不用玩家输入关键词决定权限，不新增一个分类 Agent。
普通聊天仍有现有角色工具和权限校验，不能因为使用较小模型就跳过 GameService。

| 任务 | 主模型变量 | 备用模型变量 | 适合配置的能力 |
| --- | --- | --- | --- |
| 普通 NPC 聊天 | `NPC_CHAT_MODEL` | `NPC_CHAT_FALLBACK_MODEL` | 低延迟、角色表达、工具调用 |
| NPC 回应邀请 | `NPC_INVITATION_MODEL` | `NPC_INVITATION_FALLBACK_MODEL` | 简短角色判断、严格 JSON |
| NPC 自主协商 | `NPC_DISCUSSION_MODEL` | `NPC_DISCUSSION_FALLBACK_MODEL` | 角色偏好、真实条款权衡、结构化动作 |
| 导演编排 | `DIRECTOR_MODEL` | `DIRECTOR_FALLBACK_MODEL` | 公开依据推理、具体问题与反报价组织 |

主模型变量为空时继承现有 `MODEL`，备用变量为空时继承 `FALLBACK_MODEL`。
没有配置备用模型时只有限重试，不虚构备用模型；主备相同不会当作两种模型多调一次。
模型 ID 必须是你的现有 API 服务实际支持的名称。所有模型仍通过现有 `BASE_URL/API_KEY`
和 Anthropic 协议客户端调用；本次不是不同供应商和密钥之间的容灾。

例如在启动后端的 Linux shell 设置（占位符需要替换）：

```bash
export MODEL='你现有可用的默认模型'
export NPC_CHAT_MODEL='已验证支持工具调用的轻量模型'
export NPC_INVITATION_MODEL='已验证支持结构化输出的轻量模型'
export NPC_DISCUSSION_MODEL='适合角色交涉的模型'
export DIRECTOR_MODEL='适合复杂编排的模型'
export FALLBACK_MODEL='同一服务中可用的备用模型'
export MODEL_ATTEMPT_TIMEOUT=8s
SERVER_ADDR=127.0.0.1:18080 go run .
```

PowerShell 使用 `$env:NPC_CHAT_MODEL = '模型ID'` 等设置；无需把密钥写入仓库。
保持原来只设置 `MODEL` 也能启动，但这时各任务仍继承同一模型，不能说已经降低费用。
启动日志 `model route task=... primary=... fallback=...` 显示实际配置。

## 有限调用与熔断

- 主模型遇到暂时失败，至多重试一次，随后尝试配置的备用模型。
- 只重试当前模型请求，携带已经取得的工具结果；不会从头重跑整个 Agent 回合。
- 单次模型请求默认 8 秒。`MODEL_ATTEMPT_TIMEOUT` 支持 1s–20s，必须同时考虑整轮预算，调长后可能没有时间调用备用。
- 普通聊天：最多 3 个工具/模型轮次、累计 5 次模型 HTTP 请求、Engine 总时限 45 秒。
- 邀请、协商回应、导演计划：每个逻辑事件累计最多 3 次模型 HTTP 请求、Engine 总时限 30 秒。
- SDK 自带 HTTP 重试已在 Engine 的 LLM 适配器内关闭，避免与外层重试相乘。
- 原会面逻辑事件预算仍有效；一个事件可以包含上述有限请求次数，不能把逻辑事件数冒充实际模型请求数。
- 同一 Engine 内同一模型连续发生可重试/可切换的失败 3 次后冷却 30 秒；冷却中跳过它，可用备用模型。
  冷却结束只放行一个探测请求，成功恢复，失败继续冷却。熔断状态在进程内维护，重启清空。
- 每次实际请求记录任务、模型、回合编号、耗时、结果、是否已经输出文字/调用工具；成功轮另记 token 用量。
  不记录 API 错误正文或密钥。

## 错误矩阵

| 情况 | 行为 |
| --- | --- |
| 429、服务端 5xx/过载、网络中断、单次超时 | 在未向玩家输出文字、总预算未耗尽时有限重试/切备用 |
| 模型 404 | 跳过同模型重试，尝试备用 |
| 参数/认证/权限错误（400/401/403）、本地未知错误 | 不盲目重试或换同凭证模型，返回安全提示 |
| 非法 JSON、结构化决定不合法、空输出、截断或异常停止 | 尚未展示时可尝试备用；仍失败则不提交决定 |
| 已经发出 SSE 文字片段 | 后续失败立即终止，不能换模型拼接另一份答案；发送一次 error，不发送 done |
| 玩家取消、写入客户端失败、整轮超时 | 停止本轮，不继续后台生成另一份聊天回复 |
| 备用也失败或预算耗尽 | 聊天显示未完成；邀请/协商/导演持久化失败，停止该事件 |
| Embedding/Qdrant 不可用 | 沿用长期记忆模块的 SQLite 近期经历回退，不阻止确定性游戏操作 |

结构校验在尝试接受模型输出前执行；游戏状态、需求、报价版本、资源与协议校验仍在原
GameService 事务中。状态已变或业务校验拒绝时，不靠换模型绕过规则。
当前不对“语言不够自然”自动调用评价模型，也不对已经发给玩家的文字做自动截断续写。

## 工具与失败请求的保护

`npc_dialogue_attempts` 在进入模型/工具前写入请求唯一键。成功请求继续复用已有完整
`npc_dialogue_turns`。失败或进程崩溃后，原请求编号返回 `request_incomplete`，不重新执行工具。
这条保守规则也适用于尚未写入资源的失败请求：玩家确认状态后，可以主动发送一条新请求。

不能把回复失败理解成资源操作回滚。若工具已经执行，服务器明确要求刷新报价、任务、背包；
网页保留不完整片段并显示提醒，不自动重新提交。本轮失败不保存为成功对话，也不进入长期记忆。
已经合法提交的报价或其他动作仍以数据库为准。

协商在主备均不可用时保存 failed 和明确原因，不填入接受、拒绝、降价或付款决定。
已存在的报价不会因为模型故障被确认，未获授权的维修不启动。已授权且正常进行中的
维修、移动、物品和任务接口继续由确定性代码运行，故障不会要求玩家不停传话推动模型重试。
这不是承诺 AI 离线时仍能自主谈判；它保证无法获得决定时安全停止，并可查看真实结果。

不新增跨请求的台词缓存或协商决策缓存，避免旧库存、旧报价和旧知识范围被复用。
成功请求按请求编号幂等复用属于已有结果恢复，不是让模型重新判断一次。

## 代码范围

- `internal/agent/config/game_models.go`：角色模型配置和默认预算。
- `internal/agent/engine/reliability.go`：错误分类、重试/切换、熔断和安全错误信息。
- `internal/agent/engine/model.go`、`run_turn.go`：关闭 SDK 隐式重试、在当前模型轮内恢复。
- `internal/npc/negotiation.go`、`discussion.go`、`internal/director/`：纯结构化校验回调。
- `internal/npc/dialogue_service.go`：持久化请求预留，失败请求不自动重放。
- `internal/handler/npc.go`、`frontend/scripts/web_dialogue_stream.js`、`dialogue_box.gd`：HTTP/SSE 错误与界面提醒。
- `main.go`：把四类任务配置接入实际 Engine，不只是声明环境变量。

## 本地与部署验收

```text
go test ./internal/agent/engine ./internal/agent/config ./internal/npc ./internal/handler ./internal/game/... ./internal/negotiation ./internal/director
go build ./...
node --test frontend/verification/web_dialogue_stream.test.cjs
```

自动测试使用可控制的模型替身和本地 HTTP 服务，覆盖服务故障、认证错误、切换、半句中断、
取消、超时、非法结果、预算、熔断、工具只执行一次、失败请求跨重启不重放，以及协商故障不付款。
浏览器桥接测试已使用当前 `text` 字段；会面与记忆面板继续执行原有 Godot 回归。

Linux 实际验收需配置真实模型：先查看模型路由日志，再分别测试普通对话、邀请、协商与导演。
模型不存在可用于测试备用路径；不要把真实 API 密钥改错后期待同凭证备用模型正常工作。
观察一次完整场景里的 `model call` 和实际报价/资源状态；不要用成功调用次数代替游戏结果。
前端源码变更后需重新导出并上传整套网页；本地导出不等于已更新服务器。
