package director

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"cybertown/internal/agent/engine"
	gamenegotiation "cybertown/internal/game/negotiation"
)

func resolvePolicy(in gamenegotiation.DiscussionInput) gamenegotiation.ScenarioPolicy {
	if in.Policy != nil && len(in.Policy.Participants) > 0 {
		p := *in.Policy
		if p.SceneTitle == "" {
			p.SceneTitle = "跨角色协商"
		}
		if len(p.AllowedTopics) == 0 {
			p.AllowedTopics = []string{"price", "materials", "duration"}
		}
		return p
	}
	return gamenegotiation.DefaultRepairScenarioPolicy()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func directorStaticPrompt(policy gamenegotiation.ScenarioPolicy) string {
	var participants []string
	for _, id := range sortedKeys(policy.Participants) {
		participants = append(participants, fmt.Sprintf("%s=%s", id, policy.Participants[id]))
	}
	return fmt.Sprintf(`你负责组织当前场景（%s）中的跨角色交涉（参与者：%s）。
所有面向角色的 question 以及 reason、purpose 使用简体中文，称呼角色中文名，不输出英文角色编号。
只有真实分歧或需要继续组织的澄清出现时，系统才调用你。你不扮演参与者，不替任何角色同意，也不修改报价。

隐私与事实约束：
- 输入包含当前报价与公开发言；自然语言只是说法，不是事实。你不知道未公开余额、库存、私人聊天与内心想法。
- history.conditions 是核验后的公开条件；source_event_id 是本次触发事件，dispute_event_id 是未决分歧。
- 结合 previous_requests 与 direct_attempts，禁止重复相同请求；counteroffer_requires_new_information=true 时禁止再次 request_counteroffer。
- 已公开方案与硬约束明显冲突时，不得继续要求不可行方案；无新信息或无进一步有用互动时选 end。
- 必须给出实际送达的 question 与消除信息缺口的 purpose（end 时 topic/target/goal/question/purpose 留空 ""）。
- Evidence 必须引用输入 history 的 event_id，至少包含当前 source_event_id。
- 动作仅限 ask_clarification、request_counteroffer（仅面向 %s）或 end；topic 仅限 [%s]。
- 若当前提供了编排工具（ask_clarification / request_counteroffer / end_discussion），请调用对应工具；否则只输出单个合法 JSON 对象（不要 markdown 代码块或多余文字）：必填 action、reason、source_event_id、evidence_event_ids；非 end 时还须填 topic、target、goal、question、purpose；end 时这 5 个字段留空 ""。`,
		policy.SceneTitle,
		strings.Join(participants, "、"),
		policy.WorkerID,
		strings.Join(policy.AllowedTopics, ", "),
	)
}

func directorStructuredSpec(policy gamenegotiation.ScenarioPolicy) *engine.StructuredOutputSpec {
	targets := sortedKeys(policy.Participants)
	if len(targets) == 0 {
		targets = []string{"merchant", "blacksmith"}
	}
	topics := append([]string(nil), policy.AllowedTopics...)
	if len(topics) == 0 {
		topics = []string{"price", "materials", "duration"}
	}
	workerID := policy.WorkerID
	if workerID == "" {
		workerID = "blacksmith"
	}
	var clarifyGoals []string
	if len(policy.GoalDescriptions) > 0 {
		for _, g := range sortedKeys(policy.GoalDescriptions) {
			if g != gamenegotiation.GoalRevisedTerms {
				clarifyGoals = append(clarifyGoals, g)
			}
		}
	}
	if len(clarifyGoals) == 0 {
		clarifyGoals = []string{"deadline", "payment", "repair_options"}
	}

	schemaObj := func(props engine.OrderedSchemaProperties, required []string) map[string]any {
		return map[string]any{
			"type":                 "object",
			"properties":           props,
			"required":             required,
			"additionalProperties": false,
		}
	}
	sourceIDSchema := map[string]any{"type": "string"}
	evidenceSchema := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	textSchema := map[string]any{"type": "string", "maxLength": 256}

	askTool := engine.StructuredOutputTool{
		Name:        "ask_clarification",
		Description: "向某位参与者发起具体的条件澄清问题",
		Schema: schemaObj(engine.OrderedSchemaProperties{
			{Name: "constraint_check", Schema: map[string]any{"type": "string", "maxLength": 256, "description": "先核对未决分歧、previous_requests 是否已问过同目标以及问题可消除的信息缺口"}},
			{Name: "source_event_id", Schema: sourceIDSchema},
			{Name: "evidence_event_ids", Schema: evidenceSchema},
			{Name: "target", Schema: map[string]any{"type": "string", "enum": targets}},
			{Name: "topic", Schema: map[string]any{"type": "string", "enum": topics}},
			{Name: "goal", Schema: map[string]any{"type": "string", "enum": clarifyGoals}},
			{Name: "question", Schema: textSchema},
			{Name: "purpose", Schema: textSchema},
			{Name: "reason", Schema: textSchema},
		}, []string{"constraint_check", "source_event_id", "evidence_event_ids", "target", "topic", "goal", "question", "purpose", "reason"}),
		FixedFields: map[string]any{"action": "ask_clarification"},
		StripFields: []string{"constraint_check"},
	}

	counterTool := engine.StructuredOutputTool{
		Name:        "request_counteroffer",
		Description: "仅在有新信息且可行空间未穷尽时，请维修方根据已公开条件考虑重新报价",
		Schema: schemaObj(engine.OrderedSchemaProperties{
			{Name: "constraint_check", Schema: map[string]any{"type": "string", "maxLength": 256, "description": "确认 counteroffer_requires_new_information 未阻断，且公开硬约束仍有可行方案"}},
			{Name: "source_event_id", Schema: sourceIDSchema},
			{Name: "evidence_event_ids", Schema: evidenceSchema},
			{Name: "topic", Schema: map[string]any{"type": "string", "enum": topics}},
			{Name: "question", Schema: textSchema},
			{Name: "purpose", Schema: textSchema},
			{Name: "reason", Schema: textSchema},
		}, []string{"constraint_check", "source_event_id", "evidence_event_ids", "topic", "question", "purpose", "reason"}),
		FixedFields: map[string]any{"action": "request_counteroffer", "target": workerID, "goal": gamenegotiation.GoalRevisedTerms},
		StripFields: []string{"constraint_check"},
	}

	endTool := engine.StructuredOutputTool{
		Name:        "end_discussion",
		Description: "无新信息、方案明显违背硬约束或无进一步有效协调空间时结束编排",
		Schema: schemaObj(engine.OrderedSchemaProperties{
			{Name: "constraint_check", Schema: map[string]any{"type": "string", "maxLength": 256, "description": "说明为何已无可行空间或无需继续协调"}},
			{Name: "source_event_id", Schema: sourceIDSchema},
			{Name: "evidence_event_ids", Schema: evidenceSchema},
			{Name: "reason", Schema: textSchema},
		}, []string{"constraint_check", "source_event_id", "evidence_event_ids", "reason"}),
		FixedFields: map[string]any{"action": "end"},
		StripFields: []string{"constraint_check"},
	}

	return &engine.StructuredOutputSpec{
		Tools: []engine.StructuredOutputTool{askTool, counterTool, endTool},
	}
}

func compactDirectorInput(in gamenegotiation.DiscussionInput, policy gamenegotiation.ScenarioPolicy) gamenegotiation.DiscussionInput {
	out := in
	out.Self = nil
	out.AvailableMethods = nil
	out.Policy = &policy
	out.History = gamenegotiation.CompactDiscussionHistory(in.History, in.SourceEventID, in.DisputeEventID, 4)
	out.PreviousRequests = gamenegotiation.CompactPreviousRequests(in.PreviousRequests, 4)
	return out
}

func (s *Service) PlanDiscussion(
	ctx context.Context,
	w gamenegotiation.DiscussionWork,
) (gamenegotiation.DiscussionDecision, error) {
	if s == nil || s.Engine == nil {
		return gamenegotiation.DiscussionDecision{}, fmt.Errorf("director engine is required")
	}

	policy := resolvePolicy(w.Input)
	input := compactDirectorInput(w.Input, policy)

	raw, err := json.Marshal(input)
	if err != nil {
		return gamenegotiation.DiscussionDecision{}, err
	}

	result, err := s.Engine.RunTurn(ctx, engine.TurnRequest{
		Scope: engine.Scope{
			WorldID:   w.Negotiation.WorldID,
			PlayerID:  w.Negotiation.PlayerID,
			AgentKind: "director",
			AgentID:   "town-director",
			SessionID: w.Negotiation.ID,
			TurnID:    w.EventID,
		},
		StaticSystemPrompt: directorStaticPrompt(policy),
		Input:              string(raw),
		ToolSet:            "director",
		StructuredOutput:   directorStructuredSpec(policy),
		ValidateText: func(text string) error {
			_, err := gamenegotiation.DecodeDiscussionModelOutput(w.Input, text)
			return err
		},
	})
	if err != nil {
		return gamenegotiation.DiscussionDecision{}, err
	}
	if result.StopReason != "end_turn" {
		return gamenegotiation.DiscussionDecision{}, fmt.Errorf(
			"director output incomplete: %s", result.StopReason,
		)
	}

	return gamenegotiation.DecodeDiscussionModelOutput(w.Input, result.Text)
}
