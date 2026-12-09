package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
)

func (e *Engine) RunTurn(ctx context.Context, req TurnRequest) (TurnResult, error) {

	runCtx := ctx

	cancel := func() {}

	if e.config.TurnTimeout > 0 {
		runCtx, cancel = context.WithTimeout(
			ctx,
			e.config.TurnTimeout,
		)
	}
	defer cancel()

	if req.StaticSystemPrompt == "" && req.SystemPrompt == "" {
		return TurnResult{}, fmt.Errorf("system prompt is required")
	}
	var systemBlocks []anthropic.TextBlockParam
	if req.StaticSystemPrompt != "" {
		systemBlocks = append(systemBlocks, anthropic.TextBlockParam{Text: req.StaticSystemPrompt})
	}
	if req.SystemPrompt != "" {
		systemBlocks = append(systemBlocks, anthropic.TextBlockParam{Text: req.SystemPrompt})
	}
	messages := make([]anthropic.MessageParam, 0)
	messages = append(messages, req.Messages...)

	if req.Input != "" {
		messages = append(messages, anthropic.NewUserMessage(
			anthropic.NewTextBlock(req.Input),
		))
	}

	round := 0
	budget := &turnBudget{}
	var metadata anthropic.MetadataParam
	if e.config.ArkSessionAffinity && req.Scope.SessionID != "" {
		// Share affinity across participants and retries within this meeting.
		// The ordinary chat session already identifies the world, player and NPC.
		key, _ := json.Marshal([]string{e.config.CacheSessionNamespace, req.Scope.WorldID, req.Scope.PlayerID, req.Scope.SessionID})
		metadata.UserID = anthropic.String(fmt.Sprintf(`{"session_id":"%x"}`, sha256.Sum256(key)))
	}

	for {
		round++
		if round > e.config.MaxRounds {
			return TurnResult{
				Messages: messages,
			}, &Failure{Code: "budget_exhausted", Partial: budget.exposed, Effects: budget.tools}
		}

		toolParams, ok := e.toolDefinitions[req.ToolSet]
		if !ok {
			return TurnResult{}, fmt.Errorf("no tools in set %v", req.ToolSet)
		}
		allowedSet, tools := filterAllowedTools(toolParams, req.AllowedTools)
		if req.StructuredOutput != nil && len(tools) > 0 {
			return TurnResult{}, fmt.Errorf("structured output cannot be combined with executable tools in set %v", req.ToolSet)
		}

		started := time.Now()

		params := anthropic.MessageNewParams{
			MaxTokens: e.config.MaxTokens,
			Model:     e.config.Model,
			System:    systemBlocks,
			Messages:  messages,
			Tools:     tools,
			Metadata:  metadata,
		}

		response, err := e.generate(runCtx, req, params, budget)

		if err != nil {
			return TurnResult{
				Messages: messages,
			}, fmt.Errorf("llm response: %w", err)
		}

		elapsed := time.Since(started)

		log.Printf(
			"NPC model turn=%s round=%d elapsed=%s stop=%s input_tokens=%d output_tokens=%d",
			req.Scope.TurnID, round, elapsed, response.StopReason,
			response.Usage.InputTokens, response.Usage.OutputTokens,
		)

		messages = append(messages,
			anthropic.NewAssistantMessage(response.ToParam().Content...),
		)

		if text, ok := extractStructuredToolText(response, req.StructuredOutput); ok {
			return TurnResult{
				Messages:   messages,
				StopReason: string(anthropic.StopReasonEndTurn),
				Text:       text,
			}, nil
		}

		if response.StopReason != anthropic.StopReasonToolUse {
			return TurnResult{
				Messages:   messages,
				StopReason: string(response.StopReason),
				Text:       responseText(response),
			}, nil
		}

		toolResults := []anthropic.ContentBlockParamUnion{}
		for _, block := range response.Content {
			switch block := block.AsAny().(type) {

			case anthropic.ToolUseBlock:

				var input map[string]any
				err := json.Unmarshal(block.Input, &input)
				if err != nil {
					toolResults = append(toolResults,
						anthropic.NewToolResultBlock(
							block.ID,
							fmt.Sprintf("invalid tool input: %v", err),
							true,
						),
					)
					continue
				}

				handers, ok := e.toolHandlers[req.ToolSet]
				if !ok {
					return TurnResult{
						Messages: messages,
					}, fmt.Errorf("tool handler not found: %v", req.ToolSet)
				}

				hander, ok := handers[block.Name]
				if ok && len(allowedSet) > 0 {
					_, ok = allowedSet[block.Name]
				}
				if !ok {
					toolResults = append(toolResults,
						anthropic.NewToolResultBlock(
							block.ID,
							fmt.Sprintf("tool is not authorized: %v", block.Name),
							true,
						),
					)
					continue
				}

				if runCtx.Err() != nil {
					return TurnResult{Messages: messages}, &Failure{Code: "timeout", Partial: budget.exposed, Effects: budget.tools, Cause: runCtx.Err()}
				}
				budget.tools = true
				output, err := hander(runCtx, req.Scope, input)
				if err != nil {
					toolResults = append(toolResults,
						anthropic.NewToolResultBlock(
							block.ID,
							fmt.Sprintf("tool execution failed: %v", err),
							true,
						),
					)
					continue
				}
				toolResults = append(toolResults,
					anthropic.NewToolResultBlock(
						block.ID,
						output,
						false,
					),
				)

			}

		}

		if len(toolResults) == 0 {
			return TurnResult{
					Messages:   messages,
					StopReason: string(response.StopReason),
				}, fmt.Errorf(
					"tool_use stop reason without tool call",
				)
		}

		toolResultMessages := anthropic.NewUserMessage(toolResults...)
		messages = append(messages, toolResultMessages)
	}

}

func filterAllowedTools(
	toolParams []anthropic.ToolUnionParam,
	allowed []string,
) (map[string]struct{}, []anthropic.ToolUnionParam) {
	if len(allowed) == 0 {
		return nil, toolParams
	}
	set := make(map[string]struct{}, len(allowed))
	for _, name := range allowed {
		set[name] = struct{}{}
	}
	filtered := make([]anthropic.ToolUnionParam, 0, len(allowed))
	for _, tool := range toolParams {
		if tool.OfTool == nil {
			continue
		}
		if _, ok := set[string(tool.OfTool.Name)]; ok {
			filtered = append(filtered, tool)
		}
	}
	return set, filtered
}
