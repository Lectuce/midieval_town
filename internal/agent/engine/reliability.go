package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
)

// Failure contains safe diagnostics; provider bodies and credentials never reach
// the player. Effects means tools were invoked, not that every tool succeeded.
type Failure struct {
	Code    string
	Partial bool
	Effects bool
	Cause   error
}

func (f *Failure) Error() string { return "model turn failed: " + f.Code }
func (f *Failure) Unwrap() error { return f.Cause }
func (f *Failure) PlayerMessage() string {
	if f.Effects {
		return "回复未完成；本轮已调用过游戏工具，请先刷新报价、任务或背包确认结果，勿直接重复提交。"
	}
	if f.Partial {
		return "回复中途断开，以上片段不作为完整答复。请稍后重新询问。"
	}
	switch f.Code {
	case "configuration":
		return "对话服务配置有误，暂时无法回复。其他游戏操作仍可使用。"
	case "invalid_output":
		return "尚未取得有效回复，本轮没有形成角色决定。请稍后再试。"
	default:
		return "对话服务暂时不可用，本轮没有取得完整回复。请稍后再试。"
	}
}

type breakerState struct {
	failures int
	until    time.Time
	probing  bool
}

func (e *Engine) capabilitiesForModel(task, modelName string, isPrimary bool) ProviderCapabilities {
	cap := e.config.DefaultCapabilities
	if e.config.EnablePromptCache {
		cap.SupportsExplicitCache = true
	}
	if r, ok := e.config.Routes[task]; ok {
		if isPrimary && r.Capabilities != nil {
			cap = *r.Capabilities
		} else if !isPrimary && r.FallbackCapabilities != nil {
			cap = *r.FallbackCapabilities
		}
	}
	e.breakerMu.Lock()
	rej := e.rejectedCaps[modelName]
	e.breakerMu.Unlock()
	if rej.explicitCache {
		cap.SupportsExplicitCache = false
	}
	if rej.forcedToolChoice {
		cap.SupportsForcedToolChoice = false
	}
	if rej.outputSchema {
		cap.SupportsOutputSchema = false
	}
	if rej.disableThinking {
		cap.DisableThinking = false
	}
	return cap
}

func (e *Engine) rejectCapability(modelName, capName string) bool {
	e.breakerMu.Lock()
	defer e.breakerMu.Unlock()
	rej := e.rejectedCaps[modelName]
	changed := false
	switch capName {
	case "cache_control":
		if !rej.explicitCache {
			rej.explicitCache = true
			changed = true
		}
	case "tool_choice":
		if !rej.forcedToolChoice {
			rej.forcedToolChoice = true
			changed = true
		}
	case "output_config":
		if !rej.outputSchema {
			rej.outputSchema = true
			changed = true
		}
	case "thinking":
		if !rej.disableThinking {
			rej.disableThinking = true
			changed = true
		}
	}
	e.rejectedCaps[modelName] = rej
	return changed
}

func buildStructuredTools(spec *StructuredOutputSpec) []StructuredOutputTool {
	if spec == nil {
		return nil
	}
	if len(spec.Tools) > 0 {
		return spec.Tools
	}
	if spec.ToolName != "" {
		return []StructuredOutputTool{{
			Name:        spec.ToolName,
			Description: spec.Description,
			Schema:      spec.Schema,
		}}
	}
	return nil
}

func buildStructuredTool(tool StructuredOutputTool) anthropic.ToolParam {
	var props any
	var reqFields []string
	var extras map[string]any
	if tool.Schema != nil {
		if p, ok := tool.Schema["properties"]; ok {
			props = p
		}
		if r, ok := tool.Schema["required"].([]string); ok {
			reqFields = r
		}
		if ap, ok := tool.Schema["additionalProperties"]; ok {
			extras = map[string]any{"additionalProperties": ap}
		}
	}
	return anthropic.ToolParam{
		Name:        tool.Name,
		Description: anthropic.String(tool.Description),
		InputSchema: anthropic.ToolInputSchemaParam{
			Properties:  props,
			Required:    reqFields,
			ExtraFields: extras,
		},
	}
}

func applyCapabilities(base anthropic.MessageNewParams, req TurnRequest, cap ProviderCapabilities) anthropic.MessageNewParams {
	p := base
	if len(base.System) > 0 {
		sys := make([]anthropic.TextBlockParam, len(base.System))
		copy(sys, base.System)
		if cap.SupportsExplicitCache && req.StaticSystemPrompt != "" {
			sys[0].CacheControl = anthropic.NewCacheControlEphemeralParam()
		} else {
			sys[0].CacheControl = anthropic.CacheControlEphemeralParam{}
		}
		p.System = sys
	}
	if len(base.Tools) > 0 {
		tools := make([]anthropic.ToolUnionParam, len(base.Tools))
		copy(tools, base.Tools)
		if cap.SupportsExplicitCache {
			if last := tools[len(tools)-1].OfTool; last != nil {
				copied := *last
				copied.CacheControl = anthropic.NewCacheControlEphemeralParam()
				tools[len(tools)-1].OfTool = &copied
			}
		}
		p.Tools = tools
	}
	if req.StructuredOutput != nil && len(p.Tools) == 0 {
		specTools := buildStructuredTools(req.StructuredOutput)
		if cap.SupportsForcedToolChoice && len(specTools) > 0 {
			tools := make([]anthropic.ToolUnionParam, 0, len(specTools))
			for _, specTool := range specTools {
				tool := buildStructuredTool(specTool)
				tools = append(tools, anthropic.ToolUnionParam{OfTool: &tool})
			}
			if cap.SupportsExplicitCache && len(tools) > 0 {
				last := *tools[len(tools)-1].OfTool
				last.CacheControl = anthropic.NewCacheControlEphemeralParam()
				tools[len(tools)-1].OfTool = &last
			}
			p.Tools = tools
			if len(specTools) == 1 {
				p.ToolChoice = anthropic.ToolChoiceUnionParam{
					OfTool: &anthropic.ToolChoiceToolParam{
						Name:                   specTools[0].Name,
						DisableParallelToolUse: anthropic.Bool(true),
					},
				}
			} else {
				p.ToolChoice = anthropic.ToolChoiceUnionParam{
					OfAny: &anthropic.ToolChoiceAnyParam{
						DisableParallelToolUse: anthropic.Bool(true),
					},
				}
			}
		} else if cap.SupportsOutputSchema && len(req.StructuredOutput.Schema) > 0 {
			p.OutputConfig = anthropic.OutputConfigParam{
				Format: anthropic.JSONOutputFormatParam{
					Schema: req.StructuredOutput.Schema,
				},
			}
		}
	}
	if cap.DisableThinking {
		disabled := anthropic.NewThinkingConfigDisabledParam()
		p.Thinking = anthropic.ThinkingConfigParamUnion{OfDisabled: &disabled}
	}
	return p
}

func normalizeStructuredToolInput(raw string, tool StructuredOutputTool) string {
	if len(tool.FixedFields) == 0 && len(tool.CopyFields) == 0 && len(tool.StripFields) == 0 {
		return raw
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return raw
	}
	if obj == nil {
		obj = make(map[string]any)
	}
	for _, k := range tool.StripFields {
		delete(obj, k)
	}
	for dst, src := range tool.CopyFields {
		if v, ok := obj[src]; ok {
			obj[dst] = v
		}
	}
	for k, v := range tool.FixedFields {
		obj[k] = v
	}
	encoded, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return string(encoded)
}

func extractStructuredToolText(r *anthropic.Message, spec *StructuredOutputSpec) (string, bool) {
	if r == nil || spec == nil || r.StopReason != anthropic.StopReasonToolUse {
		return "", false
	}
	specTools := buildStructuredTools(spec)
	if len(specTools) == 0 {
		return "", false
	}
	byName := make(map[string]StructuredOutputTool, len(specTools))
	for _, t := range specTools {
		byName[t.Name] = t
	}
	for _, b := range r.Content {
		if b.Type == "tool_use" {
			if tool, ok := byName[b.Name]; ok {
				return normalizeStructuredToolInput(strings.TrimSpace(string(b.Input)), tool), true
			}
		}
	}
	return "", false
}

func hasCacheControl(p anthropic.MessageNewParams) bool {
	for _, s := range p.System {
		if s.CacheControl.Type != "" {
			return true
		}
	}
	for _, t := range p.Tools {
		if t.OfTool != nil && t.OfTool.CacheControl.Type != "" {
			return true
		}
	}
	return false
}

func classifyUnsupportedCapability(err error, p anthropic.MessageNewParams) string {
	var api *anthropic.Error
	if !errors.As(err, &api) || api.StatusCode != 400 {
		return ""
	}
	body := strings.ToLower(api.RawJSON())
	if api.Request != nil && api.Response != nil {
		body += " " + strings.ToLower(api.Error())
	}
	if hasCacheControl(p) && strings.Contains(body, "cache_control") {
		return "cache_control"
	}
	if (p.ToolChoice.OfTool != nil || p.ToolChoice.OfAny != nil) && strings.Contains(body, "tool_choice") {
		return "tool_choice"
	}
	if len(p.OutputConfig.Format.Schema) > 0 && (strings.Contains(body, "output_config") || strings.Contains(body, "json_schema") || strings.Contains(body, "response_format")) {
		return "output_config"
	}
	if p.Thinking.OfDisabled != nil && strings.Contains(body, "thinking") {
		return "thinking"
	}
	return ""
}

func (e *Engine) canTryModel(name string) bool {
	e.breakerMu.Lock()
	defer e.breakerMu.Unlock()
	b := e.breakers[name]
	if b.until.IsZero() {
		return true
	}
	return !time.Now().Before(b.until) && !b.probing
}

func (e *Engine) allowModel(name string) bool {
	e.breakerMu.Lock()
	defer e.breakerMu.Unlock()
	b := e.breakers[name]
	if b.until.IsZero() {
		return true
	}
	if time.Now().Before(b.until) || b.probing {
		return false
	}
	b.probing = true
	e.breakers[name] = b
	return true
}
func (e *Engine) recordModel(name string, failed bool) {
	e.breakerMu.Lock()
	defer e.breakerMu.Unlock()
	if !failed {
		delete(e.breakers, name)
		return
	}
	b := e.breakers[name]
	b.failures++
	b.probing = false
	if b.failures >= e.config.CircuitFailures {
		b.until = time.Now().Add(e.config.CircuitCooldown)
	}
	e.breakers[name] = b
}

func (e *Engine) releaseProbe(name string) {
	e.breakerMu.Lock()
	defer e.breakerMu.Unlock()
	if b, ok := e.breakers[name]; ok {
		b.probing = false
		e.breakers[name] = b
	}
}

type turnBudget struct {
	calls    int
	exposed  bool
	tools    bool
	fallback bool
}
type invalidOutput struct{ cause error }

func (invalidOutput) Error() string   { return "invalid or incomplete model output" }
func (e invalidOutput) Unwrap() error { return e.cause }

func classify(err error) (code string, retry bool, switchModel bool) {
	if errors.Is(err, errPrefixBudget) {
		return "budget_exhausted", false, false
	}
	var invalid invalidOutput
	if errors.As(err, &invalid) {
		return "invalid_output", false, true
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled", false, false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout", true, true
	}
	var api *anthropic.Error
	if errors.As(err, &api) {
		if api.StatusCode == 400 || api.StatusCode == 401 || api.StatusCode == 403 {
			return "configuration", false, false
		}
		switch string(api.Type()) {
		case "overloaded_error", "api_error":
			return "unavailable", true, true
		case "rate_limit_error":
			return "rate_limited", true, true
		}
		switch {
		case api.StatusCode == 429:
			return "rate_limited", true, true
		case api.StatusCode == 408 || api.StatusCode >= 500:
			return "unavailable", true, true
		case api.StatusCode == 404:
			return "model_unavailable", false, true
		default:
			return "configuration", false, false
		}
	}
	var ne net.Error
	if errors.As(err, &ne) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "unavailable", true, true
	}
	// Unknown/local errors do not trigger speculative retries.
	return "configuration", false, false
}

func responseText(r *anthropic.Message) string {
	var parts []string
	for _, b := range r.Content {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, strings.TrimSpace(b.Text))
		}
	}
	return strings.Join(parts, "\n")
}

func (e *Engine) generate(ctx context.Context, req TurnRequest, baseParams anthropic.MessageNewParams, b *turnBudget) (*anthropic.Message, error) {
	route := ModelRoute{Model: e.config.Model, Fallback: e.config.FallbackModel}
	task := req.ToolSet
	if _, ok := e.config.Routes[req.ModelRoute]; req.ModelRoute != "" && ok {
		task = req.ModelRoute
	}
	if r, ok := e.config.Routes[task]; ok {
		route = r
	}
	names := []string{route.Model}
	if route.Fallback != "" && route.Fallback != route.Model {
		names = append(names, route.Fallback)
	}
	if b.fallback && len(names) > 1 {
		names = names[1:]
	}
	var last error
	code := "unavailable"
	fail := func() *Failure { return &Failure{Code: code, Partial: b.exposed, Effects: b.tools, Cause: last} }
	for index, name := range names {
		if !e.allowModel(name) {
			continue
		}
		for attempt := 0; attempt <= e.config.MaxModelRetries; attempt++ {
			if ctx.Err() != nil {
				last = ctx.Err()
				code, _, _ = classify(last)
				e.releaseProbe(name)
				return nil, fail()
			}
			if b.calls >= e.config.MaxModelCalls {
				code = "budget_exhausted"
				e.releaseProbe(name)
				return nil, fail()
			}
			b.calls++
			callCtx, cancel := context.WithCancel(ctx)
			if e.config.AttemptTimeout > 0 {
				cancel()
				callCtx, cancel = context.WithTimeout(ctx, e.config.AttemptTimeout)
			}
			p := applyCapabilities(baseParams, req, e.capabilitiesForModel(task, name, name == route.Model))
			p.Model = name
			started := time.Now()
			var result *anthropic.Message
			var err error
			var callbackErr error
			plainPrefix := e.config.RepairPrefix != nil && req.OnText == nil && req.StaticSystemPrompt != "" &&
				len(req.Messages) == 0 && req.Input != "" && len(p.Tools) == 0 && len(p.OutputConfig.Format.Schema) == 0
			if route.UseArkPrefix && name == route.Model && !plainPrefix {
				err = errors.New("Ark prefix route requires a configured cache and a single non-streaming plain-text request")
			} else if req.OnText != nil {
				stream, ok := e.model.(StreamingModel)
				if !ok {
					err = fmt.Errorf("model does not support streaming")
				} else {
					result, err = stream.GenerateStream(callCtx, p, func(text string) error {
						if text != "" {
							b.exposed = true
						}
						callbackErr = req.OnText(text)
						return callbackErr
					})
				}
			} else if (req.CacheRepairRules || route.UseArkPrefix) && name == route.Model && plainPrefix {
				result, err = e.generateWithRepairPrefix(callCtx, req, p, b)
			} else {
				result, err = e.model.Generate(callCtx, p)
			}
			if err == nil && callCtx.Err() != nil {
				err = callCtx.Err()
			}
			cancel()
			if err != nil {
				if capName := classifyUnsupportedCapability(err, p); capName != "" && e.rejectCapability(name, capName) {
					if b.calls > 0 {
						b.calls--
					}
					attempt--
					continue
				}
			}
			if err == nil {
				if result == nil {
					err = invalidOutput{}
				} else if req.StructuredOutput != nil {
					if text, ok := extractStructuredToolText(result, req.StructuredOutput); ok {
						if req.ValidateText != nil {
							if validationErr := req.ValidateText(text); validationErr != nil {
								err = invalidOutput{cause: validationErr}
							}
						}
					} else if result.StopReason == anthropic.StopReasonEndTurn {
						text := responseText(result)
						if text == "" {
							err = invalidOutput{}
						} else if req.ValidateText != nil {
							if validationErr := req.ValidateText(text); validationErr != nil {
								err = invalidOutput{cause: validationErr}
							}
						}
					} else {
						err = invalidOutput{}
					}
				} else if result.StopReason != anthropic.StopReasonToolUse {
					text := responseText(result)
					if result.StopReason != anthropic.StopReasonEndTurn || text == "" {
						err = invalidOutput{}
					}
					if err == nil && req.ValidateText != nil {
						if validationErr := req.ValidateText(text); validationErr != nil {
							err = invalidOutput{cause: validationErr}
						}
					}
				} else {
					// Validate shape before any tool handler can execute.
					found := false
					for _, block := range result.Content {
						if block.Type == "tool_use" {
							found = true
						}
					}
					if !found || len(p.Tools) == 0 {
						err = invalidOutput{}
					}
				}
			}
			if err == nil {
				e.recordModel(name, false)
				if index > 0 {
					b.fallback = true
				}
				log.Printf("model call task=%s turn=%s model=%s attempt=%d elapsed=%s outcome=ok", task, req.Scope.TurnID, name, b.calls, time.Since(started))
				return result, nil
			}
			last = err
			var retry, switchable bool
			code, retry, switchable = classify(err)
			if callbackErr != nil {
				code = "client_disconnected"
				retry = false
				switchable = false
			}
			if ctx.Err() != nil {
				last = ctx.Err()
				code, _, _ = classify(last)
				retry = false
				switchable = false
			}
			if callbackErr != nil || ctx.Err() != nil {
				e.releaseProbe(name)
			} else {
				e.recordModel(name, retry || switchable)
			}
			log.Printf("model call task=%s turn=%s model=%s attempt=%d elapsed=%s outcome=%s partial=%t tools=%t", task, req.Scope.TurnID, name, b.calls, time.Since(started), code, b.exposed, b.tools)
			var validation interface{ ValidationCode() string }
			if errors.As(err, &validation) {
				log.Printf("model validation task=%s turn=%s reason=%s", task, req.Scope.TurnID, validation.ValidationCode())
			}
			if b.exposed || !switchable {
				return nil, fail()
			}
			if !retry || attempt == e.config.MaxModelRetries {
				break
			}
			// Avoid burning the rest of a bounded turn retrying a timed-out primary when
			// a healthy fallback still has time to run.
			if code == "timeout" && index+1 < len(names) && e.config.AttemptTimeout > 0 && e.canTryModel(names[index+1]) {
				if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 2*e.config.AttemptTimeout {
					break
				}
			}
			timer := time.NewTimer(e.config.RetryBaseDelay * time.Duration(1<<attempt))
			select {
			case <-ctx.Done():
				timer.Stop()
				last = ctx.Err()
				code, _, _ = classify(last)
				return nil, fail()
			case <-timer.C:
			}
		}
	}
	return nil, fail()
}
