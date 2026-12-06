package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
)

type fakeModel struct {
	responses []*anthropic.Message
	requests  []anthropic.MessageNewParams
	next      int
}

func (m *fakeModel) Generate(
	ctx context.Context,
	params anthropic.MessageNewParams,
) (*anthropic.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	copied := params
	copied.Messages = append(
		[]anthropic.MessageParam(nil),
		params.Messages...,
	)
	m.requests = append(m.requests, copied)

	if m.next >= len(m.responses) {
		return nil, errors.New(
			"no fake response configured",
		)
	}

	response := m.responses[m.next]
	m.next++

	return response, nil
}

func mustMessage(
	t *testing.T,
	source string,
) *anthropic.Message {
	t.Helper()

	var message anthropic.Message
	if err := json.Unmarshal(
		[]byte(source),
		&message,
	); err != nil {
		t.Fatal(err)
	}

	return &message
}

func newTestEngine(
	t *testing.T,
	model Model,
) *Engine {
	t.Helper()

	value, err := New(
		model,
		Config{
			Model:       "test-model",
			MaxTokens:   100,
			MaxRounds:   3,
			TurnTimeout: time.Second,
		},
		map[string][]anthropic.ToolUnionParam{
			"npc": BuildTools(NPCTools[:1]), // This fixture only implements get_agent_id.
		},
		map[string]map[string]ToolHandler{
			"npc": NPCToolHandlers,
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	return value
}

func TestRunTurnReturnsText(t *testing.T) {
	model := &fakeModel{
		responses: []*anthropic.Message{
			mustMessage(t, `{
				"id": "msg-1",
				"type": "message",
				"role": "assistant",
				"model": "test-model",
				"stop_reason": "end_turn",
				"content": [
					{
						"type": "text",
						"text": "欢迎来到铁匠铺。"
					}
				],
				"usage": {
					"input_tokens": 1,
					"output_tokens": 1
				}
			}`),
		},
	}

	value := newTestEngine(t, model)

	history := []anthropic.MessageParam{
		anthropic.NewUserMessage(
			anthropic.NewTextBlock("你是谁？"),
		),
		anthropic.NewAssistantMessage(
			anthropic.NewTextBlock("我是镇上的铁匠。"),
		),
	}

	result, err := value.RunTurn(
		context.Background(),
		TurnRequest{
			Scope: Scope{
				WorldID:   "world-1",
				AgentKind: "npc",
				AgentID:   "blacksmith",
				PlayerID:  "player-1",
				SessionID: "conversation-1",
				TurnID:    "turn-1",
			},
			SystemPrompt: "你是镇上的铁匠。",
			Messages:     history,
			Input:        "你好。",
			ToolSet:      "npc",
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	if result.Text != "欢迎来到铁匠铺。" {
		t.Fatalf(
			"unexpected text: %q",
			result.Text,
		)
	}

	if result.StopReason != "end_turn" {
		t.Fatalf(
			"unexpected stop reason: %s",
			result.StopReason,
		)
	}

	if len(result.Messages) != 4 {
		t.Fatalf(
			"expected 4 messages, got %d",
			len(result.Messages),
		)
	}

	if len(history) != 2 {
		t.Fatal("input history was modified")
	}

	if len(model.requests) != 1 {
		t.Fatalf(
			"expected 1 request, got %d",
			len(model.requests),
		)
	}
}

func TestRunTurnExecutesToolThenReturnsText(
	t *testing.T,
) {
	model := &fakeModel{
		responses: []*anthropic.Message{
			mustMessage(t, `{
				"id": "msg-1",
				"type": "message",
				"role": "assistant",
				"model": "test-model",
				"stop_reason": "tool_use",
				"content": [
					{
						"type": "tool_use",
						"id": "tool-1",
						"name": "get_agent_id",
						"input": {}
					}
				],
				"usage": {
					"input_tokens": 1,
					"output_tokens": 1
				}
			}`),
			mustMessage(t, `{
				"id": "msg-2",
				"type": "message",
				"role": "assistant",
				"model": "test-model",
				"stop_reason": "end_turn",
				"content": [
					{
						"type": "text",
						"text": "我是 blacksmith。"
					}
				],
				"usage": {
					"input_tokens": 1,
					"output_tokens": 1
				}
			}`),
		},
	}

	value := newTestEngine(t, model)

	result, err := value.RunTurn(
		context.Background(),
		TurnRequest{
			Scope: Scope{
				WorldID:   "world-1",
				AgentKind: "npc",
				AgentID:   "blacksmith",
				PlayerID:  "player-1",
				SessionID: "conversation-1",
				TurnID:    "turn-1",
			},
			SystemPrompt: "你是镇上的铁匠。",
			Input:        "你是谁？",
			ToolSet:      "npc",
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	if result.Text != "我是 blacksmith。" {
		t.Fatalf(
			"unexpected text: %q",
			result.Text,
		)
	}

	if len(model.requests) != 2 {
		t.Fatalf(
			"expected 2 requests, got %d",
			len(model.requests),
		)
	}

	secondRequest, err := json.Marshal(
		model.requests[1].Messages,
	)
	if err != nil {
		t.Fatal(err)
	}

	payload := string(secondRequest)

	if !strings.Contains(payload, `"tool_result"`) {
		t.Fatal(
			"second request does not contain tool_result",
		)
	}

	if !strings.Contains(payload, "blacksmith") {
		t.Fatal(
			"second request does not contain tool output",
		)
	}
}

func TestRunTurnRespectsAllowedToolsFilter(t *testing.T) {
	model := &fakeModel{
		responses: []*anthropic.Message{
			mustMessage(t, `{
				"id": "msg-1",
				"type": "message",
				"role": "assistant",
				"stop_reason": "tool_use",
				"content": [
					{
						"type": "tool_use",
						"id": "call-blocked",
						"name": "get_my_quest_status",
						"input": {}
					}
				],
				"usage": {"input_tokens": 1, "output_tokens": 1}
			}`),
			mustMessage(t, `{
				"id": "msg-2",
				"type": "message",
				"role": "assistant",
				"stop_reason": "end_turn",
				"content": [{"type": "text", "text": "无权查询。"}],
				"usage": {"input_tokens": 1, "output_tokens": 1}
			}`),
		},
	}

	e, err := New(
		model,
		Config{Model: "test-model", MaxTokens: 512, MaxRounds: 2},
		map[string][]anthropic.ToolUnionParam{
			"npc": BuildTools([]anthropic.ToolParam{
				{Name: "get_agent_id", InputSchema: anthropic.ToolInputSchemaParam{Type: "object"}},
				{Name: "get_my_quest_status", InputSchema: anthropic.ToolInputSchemaParam{Type: "object"}},
			}),
		},
		map[string]map[string]ToolHandler{
			"npc": {
				"get_agent_id":        func(context.Context, Scope, map[string]any) (string, error) { return "blacksmith", nil },
				"get_my_quest_status": func(context.Context, Scope, map[string]any) (string, error) { t.Fatal("disallowed tool should never execute"); return "", nil },
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	res, err := e.RunTurn(context.Background(), TurnRequest{
		Scope:        Scope{AgentKind: "npc", AgentID: "blacksmith", TurnID: "t1"},
		SystemPrompt: "你是铁匠。",
		Input:        "给我奖励。",
		ToolSet:      "npc",
		AllowedTools: []string{"get_agent_id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "无权查询。" {
		t.Fatalf("unexpected text: %q", res.Text)
	}
	if len(model.requests) == 0 || len(model.requests[0].Tools) != 1 || string(model.requests[0].Tools[0].OfTool.Name) != "get_agent_id" {
		t.Fatalf("expected only get_agent_id in model tool schemas, got %+v", model.requests[0].Tools)
	}
	payloadBytes, _ := json.Marshal(model.requests[1].Messages)
	if !strings.Contains(string(payloadBytes), "tool is not authorized: get_my_quest_status") {
		t.Fatalf("expected unauthorized tool rejection message, got %s", string(payloadBytes))
	}
}
