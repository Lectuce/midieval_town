package engine

import (
	"bytes"
	"encoding/json"

	"github.com/anthropics/anthropic-sdk-go"
)

// 一次agent执行的边界
type Scope struct {
	WorldID   string
	AgentKind string
	AgentID   string
	PlayerID  string
	SessionID string
	TurnID    string
}

// SchemaProperty represents one named JSON Schema property in deterministic order.
type SchemaProperty struct {
	Name   string
	Schema map[string]any
}

// OrderedSchemaProperties serializes JSON object properties in slice order so
// verification fields (e.g. constraint_check) appear before action fields.
type OrderedSchemaProperties []SchemaProperty

func (o OrderedSchemaProperties) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, prop := range o {
		if i > 0 {
			buf.WriteByte(',')
		}
		k, err := json.Marshal(prop.Name)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(prop.Schema)
		if err != nil {
			return nil, err
		}
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(v)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// StructuredOutputTool defines a single action-scoped schema tool.
// StripFields removes internal reasoning/check fields before JSON validation so
// strict decoders stay untouched; FixedFields and CopyFields fill implied fields.
type StructuredOutputTool struct {
	Name        string
	Description string
	Schema      map[string]any
	FixedFields map[string]any
	CopyFields  map[string]string
	StripFields []string
}

// StructuredOutputSpec describes a single-turn JSON schema constraint.
// When supported by the active model route, Engine enforces it via forced tool
// choice (single or multi-tool) or output_config and falls back on 400.
type StructuredOutputSpec struct {
	ToolName    string
	Description string
	Schema      map[string]any
	Tools       []StructuredOutputTool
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
	// ModelRoute optionally selects a configured model without changing tool permissions.
	ModelRoute       string
	AllowedTools     []string
	StructuredOutput *StructuredOutputSpec `json:"-"`
	OnText           func(string) error    `json:"-"`
	// Pure validation only. Never execute tools or mutate game state here.
	ValidateText func(string) error `json:"-"`
	// CacheRepairRules opts the repair discussion into the configured native transport.
	CacheRepairRules bool
}

// 这一轮agent执行完成后的返回的结果
type TurnResult struct {
	Text       string
	Messages   []anthropic.MessageParam
	StopReason string
}
