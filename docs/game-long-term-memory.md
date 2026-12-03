# 玩家与 NPC 长期记忆接入

实现日期：2026-12-03。落实开发大纲“长期连续性”中的经历保存和相关记忆检索；
不把关系数值、模型分级或真实服务验收写成已完成。本次是本地代码接入，未部署 Linux。

## 游戏内效果

- 玩家右上角“经历 [J]”：回顾自己和各 NPC 的旧对话、发现证据、已完成任务，以及自己发起的会面的公开发言；可翻阅更早记录、输入问题回想。
- NPC 普通聊天、回应邀请和自主会面决策前，都检索本人记忆，最多 6 条，正文合计最多 3000 字。
- 玩家向马丁说过的事情不会自动进入罗兰的记忆。罗兰只有确实参与对话，或者收到会面消息，才获得对应经历。
- 玩家可以离开会面；日记明确标记“公开会面记录”，不假装玩家当时在场。依据既有会面查询权限，而非新增全镇窃听权限。
- 历史说法按说话者归属保存。“我给你了”仅表示曾这么说，不生成交付、付款、协议或任何资源操作。当前报价、需求、收件和库存仍查 GameService。

## 实现与边界

| 文件 | 职责 |
| --- | --- |
| `internal/game/memory/store.go` | 新建记忆表和存档命名空间，分批从已提交来源生成记忆；所有者、来源去重、翻页及 Prompt 边界 |
| `internal/game/memory/service.go` | 检索预算、SQLite 回退、后台向量索引、重试退避 |
| `internal/game/memory/vector.go` | 复用现有 Embedding 和 Qdrant 客户端，独立 collection，强制范围过滤 |
| `internal/npc/agent.go` | 普通对话读取本 NPC 的旧经历 |
| `internal/npc/negotiation.go` | 回应邀请时读取本 NPC 的旧经历 |
| `internal/npc/discussion.go` | 自主协商读取本 NPC 的旧经历；不向导演提供角色私人记忆 |
| `internal/handler/memory.go` | 当前单玩家自己的记忆查询接口 |
| `frontend/scripts/memory_journal.gd` | 紧凑可滚动的玩家日记窗口 |
| `main.go` | 创建记忆服务，注入两个 NPC Engine 适配器，启动和关闭后台任务 |

本版采用**有来源的情节记忆**：保留对话原句与“当时说”的归属，不额外调用大模型提炼所谓事实。
没有把原 CLI 的全局文件记忆和原始 `messages_json` 直接搬进游戏。
不读取独立的思考块、工具结果、未公开预算和导演私有计划；已有公开回复本身若包含错误内容，仍只是当时的说法，不会被重新认定为事实。
同一发言可能分别存在于两位角色的记忆里，这是两个不同的知情记录。

SQLite 的 `game_memories` 是经历档案和索引待办；原对话、证据及会面事件仍是来源。
后台从缺失的来源补记录，旧存档无需清空；每类每批最多 64 条。NPC 会面记忆必须有
`negotiation_event_receipts` 且事件已经完成、公开。晚到的收件记录也能补入。
记录复制与外部向量调用分离，外部请求期间不持有 SQLite 事务或行游标。
后台索引每批最多 8 条、每条限时 5 秒；失败退避，最长 300 秒后再试。
首次大量历史导入和索引逐步完成，不保证刚启动就能搜全存档。

Qdrant 只保存向量、记忆 ID 和范围标签；正文回 SQLite 读取并二次核对权限。
范围是 `存档命名空间 + world_id + player_id + owner_kind + owner_id`。
所有者身份来自服务端，不由模型或 HTTP 查询参数选择。
同一玩家的日志可以合并多个 NPC 的对话，NPC 只能读自己的那一份。
不同存档不能靠相同的自增 ID 互相覆盖；复制同一份存档则保留同一命名空间。

`recorded_at` 是归档时间，不是精确游戏发生时间；已有证据复用发现时间。
旧对话表本来没有发生时间，不能把导入时间说成原始事件日期。
本版尚不提供摘要归并、自动关系数值更新、主动遗忘或玩家删改记忆功能。

## 启用

不配置向量开关时，服务自动保存 SQLite 经历，日记可以翻页，NPC 使用近期经历回退。
跨大量旧对话的语义检索，需要 Qdrant 和可用的 Embedding 服务。

在**启动 Go 进程的同一个 Linux shell**中配置：

```bash
export GAME_MEMORY_VECTOR_ENABLED=true
export GAME_MEMORY_QDRANT_HOST=127.0.0.1
export GAME_MEMORY_QDRANT_PORT=6334
export GAME_MEMORY_COLLECTION=cybertown_memories_v1
export EMBEDDING_MODEL='你的嵌入模型名称'
export EMBEDDING_BASE_URL='你的嵌入服务基础地址'
# EMBEDDING_API_KEY 请通过服务器已有的密钥配置设置，不写入仓库。
# 未设置 EMBEDDING_API_KEY 时，复用项目原有 API_KEY。
SERVER_ADDR=127.0.0.1:18080 go run .
```

Windows PowerShell 对应写法是 `$env:GAME_MEMORY_VECTOR_ENABLED = 'true'`，其余变量同理。
启用但缺少必要配置会在启动时明确报错，避免把“未配置”说成“已经启用”。
网络服务暂不可达不阻止游戏启动，查询超时或暂无结果回退近期记录。

**沿用现有嵌入适配器**：当前发送到 `EMBEDDING_BASE_URL + /embeddings/multimodal`，
使用项目现有请求/响应格式与 1024 维向量。不是任意 OpenAI `/embeddings` 接口通用配置。
必须配置与该适配器兼容的服务；不要只换一个供应商 URL 就假设协议一致。
Qdrant 使用当前客户端的本地 gRPC 连接（6334）；本次不新增公网鉴权或 TLS 配置。
游戏 collection 与 CLI 的 `agent_memories` 分开，并附加嵌入模型、地址、维度的指纹。
切换模型会重新索引；不混用不同模型空间。

如果 Qdrant collection 被手工删除或数据盘丢失，可在停服后重置可重建的索引标志：

```sql
UPDATE game_memories SET indexed_key='', attempts=0, retry_at=0;
```

这不会删除经历，重启后按批重建。不要删除任务或物品表。

## 验收

代码检查：

```text
go test ./internal/game/memory ./internal/npc ./internal/handler
go test ./internal/game/... ./internal/negotiation ./internal/director
go build ./...
```

Godot 检查：导入当前 frontend 后运行 `res://verification/memory_ui_test.gd`，并回归
`scripts/Test-MeetingUI.ps1`。导出使用 `scripts/Export-Web.ps1`；脚本已检查 memory_journal 是否入包。

游戏与真实向量服务验收（尚未替用户在 Linux 执行）：

1. 向马丁说“我喜欢蓝色披风”，完成对话；等待后台索引。再谈超过 8 轮无关话题。
2. 查询 `GET /api/player/memories?q=蓝色披风`，应返回 `mode: semantic` 和有来源的旧对话。
   `mode: recent` 只证明降级路径，不证明向量检索成功。
3. 重启后再问马丁“我以前说喜欢什么颜色”，检查能否自然引用旧经历；问未获知此事的罗兰，他不能据此知道答案。
4. 完成一次会面，让双方真正收到发言；之后单独聊天，能回忆属于自己收件范围的交谈。
5. 打开“经历 [J]”，查看玩家对话/调查和公开会面记录；窄窗口可滚动，关闭后恢复游戏操作。
6. 暂停 Qdrant：对话、调查和协商继续，日记说明展示近期记录；恢复后失败索引自动重试。
7. 再说“我已经给你了”，但不点击交付。任务与库存不能因记忆或台词改变。

本地自动测试覆盖真实 SQLite 来源/收件筛选、重启幂等、晚到收件、索引退避、范围二次校验、
玩家接口越权参数、模型输入链路和 UI 尺寸/旧响应保护。向量与模型测试使用替身，
不能替代真实 Embedding/Qdrant/LLM 的联调效果验收。
