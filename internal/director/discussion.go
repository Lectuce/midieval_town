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
- 动作仅限 ask_clarification、request_counteroffer（仅面向 %s）或 end；topic 仅限 [%s]。`,
		policy.SceneTitle,
		strings.Join(participants, "、"),
		policy.WorkerID,
		strings.Join(policy.AllowedTopics, ", "),
	)
}

func directorStructuredSpec(policy gamenegotiation.ScenarioPolicy) *engine.StructuredOutputSpec {
	targets := append([]string{""}, sortedKeys(policy.Participants)...)
	topics := append([]string{""}, policy.AllowedTopics...)
	goals := []string{"", "deadline", "payment", "repair_options", "revised_terms"}
	if len(policy.GoalDescriptions) > 0 {
		goals = append([]string{""}, sortedKeys(policy.GoalDescriptions)...)
	}
	return &engine.StructuredOutputSpec{
		ToolName:    "submit_director_plan",
		Description: "提交跨角色协调或终止协商的结构化编排决策",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":             map[string]any{"type": "string", "enum": []string{"ask_clarification", "request_counteroffer", "end"}},
				"topic":              map[string]any{"type": "string", "enum": topics},
				"reason":             map[string]any{"type": "string", "maxLength": 256},
				"target":             map[string]any{"type": "string", "enum": targets},
				"source_event_id":    map[string]any{"type": "string"},
				"evidence_event_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"goal":               map[string]any{"type": "string", "enum": goals},
				"question":           map[string]any{"type": "string", "maxLength": 256},
				"purpose":            map[string]any{"type": "string", "maxLength": 256},
			},
			"required":             []string{"action", "reason", "source_event_id", "evidence_event_ids"},
			"additionalProperties": false,
		},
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
