package engine

import "github.com/anthropics/anthropic-sdk-go"

// 一次agent执行的边界
type Scope struct {
	WorldID   string
	AgentKind string
	AgentID   string
	PlayerID  string
	SessionID string
	TurnID    string
}

// StructuredOutputSpec describes a single-turn JSON schema constraint.
// When supported by the active model route, Engine enforces it via forced tool
// choice or output_config and automatically falls back to JSON text mode on 400.
type StructuredOutputSpec struct {
	ToolName    string
	Description string
	Schema      map[string]any
}

// 一轮agent需要的输入
type TurnRequest struct {
	Scope Scope
	// StaticSystemPrompt holds invariant instructions placed first to maximize prefix cache hits.
	StaticSystemPrompt string
	SystemPrompt       string
	Messages           []anthropic.MessageParam
	Input              string
	ToolSet            string
	AllowedTools       []string
	StructuredOutput   *StructuredOutputSpec `json:"-"`
	OnText             func(string) error `json:"-"`
	// Pure validation only. Never execute tools or mutate game state here.
	ValidateText func(string) error `json:"-"`
}

// 这一轮agent执行完成后的返回的结果
type TurnResult struct {
	Text       string
	Messages   []anthropic.MessageParam
	StopReason string
}
