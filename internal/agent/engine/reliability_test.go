package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

type policyModel struct {
	calls []string
	fn    func(context.Context, anthropic.MessageNewParams, func(string) error) (*anthropic.Message, error)
}

func (m *policyModel) Generate(ctx context.Context, p anthropic.MessageNewParams) (*anthropic.Message, error) {
	m.calls = append(m.calls, string(p.Model))
	return m.fn(ctx, p, nil)
}
func (m *policyModel) GenerateStream(ctx context.Context, p anthropic.MessageNewParams, f func(string) error) (*anthropic.Message, error) {
	m.calls = append(m.calls, string(p.Model))
	return m.fn(ctx, p, f)
}
func policyEngine(t *testing.T, m *policyModel, modify func(*Config)) *Engine {
	t.Helper()
	c := Config{Model: "small", FallbackModel: "backup", MaxTokens: 100, MaxRounds: 3, MaxModelRetries: 1, MaxModelCalls: 5, RetryBaseDelay: time.Millisecond, AttemptTimeout: 20 * time.Millisecond, TurnTimeout: time.Second}
	if modify != nil {
		modify(&c)
	}
	e, err := New(m, c, map[string][]anthropic.ToolUnionParam{"npc": {}}, map[string]map[string]ToolHandler{"npc": {}})
	if err != nil {
		t.Fatal(err)
	}
	return e
}
func policyRequest() TurnRequest {
	return TurnRequest{SystemPrompt: "角色规则", Input: "你好", ToolSet: "npc"}
}
func good(t *testing.T) *anthropic.Message {
	return mustMessage(t, `{"type":"message","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"你好。"}]}`)
}

func TestArkAffinityOnlyChangesSessionMetadata(t *testing.T) {
	var body map[string]json.RawMessage
	m := &policyModel{fn: func(_ context.Context, p anthropic.MessageNewParams, _ func(string) error) (*anthropic.Message, error) {
		raw, err := json.Marshal(p)
		body = nil
		if err != nil || json.Unmarshal(raw, &body) != nil {
			t.Fatal("could not inspect serialized request")
		}
		return good(t), nil
	}}
	req := policyRequest()
	req.Scope = Scope{WorldID: "town", PlayerID: "player", SessionID: "meeting", TurnID: "turn1"}
	req.OnText = func(string) error { return nil }
	send := func(enabled bool, namespace string) string {
		t.Helper()
		e := policyEngine(t, m, func(c *Config) { c.ArkSessionAffinity, c.CacheSessionNamespace = enabled, namespace })
		if _, err := e.RunTurn(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		raw, ok := body["metadata"]
		if !ok {
			return ""
		}
		var metadata struct {
			UserID string `json:"user_id"`
		}
		var routing struct {
			Session string `json:"session_id"`
		}
		if json.Unmarshal(raw, &metadata) != nil || json.Unmarshal([]byte(metadata.UserID), &routing) != nil || len(routing.Session) != 64 {
			t.Fatal("invalid routing metadata")
		}
		delete(body, "metadata")
		return routing.Session
	}
	if send(false, "sample1") != "" {
		t.Fatal("control sent metadata")
	}
	control := body
	session := send(true, "sample1")
	if session == "" || !reflect.DeepEqual(control, body) {
		t.Fatal("experiment should change only metadata")
	}
	req.Scope.AgentID, req.Scope.TurnID, req.OnText = "another-npc", "turn2", nil
	if send(true, "sample1") != session || send(true, "sample2") == session {
		t.Fatal("meeting routing or independent fixture isolation failed")
	}
	req.Scope.PlayerID = "another-player"
	if send(true, "sample1") == session {
		t.Fatal("players shared routing metadata")
	}
	req.Scope.PlayerID, req.Scope.SessionID = "player", "another-meeting"
	if send(true, "sample1") == session {
		t.Fatal("independent meetings shared routing metadata")
	}
	req.Scope.SessionID = ""
	if send(true, "sample1") != "" {
		t.Fatal("empty session sent metadata")
	}
}

func TestModelRetryFallbackAndTaskRoute(t *testing.T) {
	m := &policyModel{}
	m.fn = func(_ context.Context, p anthropic.MessageNewParams, _ func(string) error) (*anthropic.Message, error) {
		if string(p.Model) != "backup" {
			return nil, &anthropic.Error{StatusCode: 503}
		}
		return good(t), nil
	}
	e := policyEngine(t, m, func(c *Config) { c.Routes = map[string]ModelRoute{"npc": {Model: "chat-tier", Fallback: "backup"}} })
	r, err := e.RunTurn(context.Background(), policyRequest())
	if err != nil || r.Text != "你好。" || strings.Join(m.calls, ",") != "chat-tier,chat-tier,backup" {
		t.Fatal(r, err, m.calls)
	}
}

func TestPermanentErrorsAndCancellationNeverRetry(t *testing.T) {
	for _, status := range []int{400, 401, 403} {
		t.Run(string(rune(status)), func(t *testing.T) {
			m := &policyModel{fn: func(context.Context, anthropic.MessageNewParams, func(string) error) (*anthropic.Message, error) {
				return nil, &anthropic.Error{StatusCode: status}
			}}
			e := policyEngine(t, m, nil)
			_, err := e.RunTurn(context.Background(), policyRequest())
			var f *Failure
			if !errors.As(err, &f) || f.Code != "configuration" || len(m.calls) != 1 {
				t.Fatal(err, m.calls)
			}
		})
	}
	m := &policyModel{fn: func(context.Context, anthropic.MessageNewParams, func(string) error) (*anthropic.Message, error) {
		t.Fatal("called after cancellation")
		return nil, nil
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := policyEngine(t, m, nil).RunTurn(ctx, policyRequest())
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestStreamingNeverSplicesFallbackAfterVisibleText(t *testing.T) {
	m := &policyModel{fn: func(_ context.Context, _ anthropic.MessageNewParams, onText func(string) error) (*anthropic.Message, error) {
		if err := onText("半句话"); err != nil {
			return nil, err
		}
		return nil, io.ErrUnexpectedEOF
	}}
	e := policyEngine(t, m, nil)
	req := policyRequest()
	var text string
	req.OnText = func(s string) error { text += s; return nil }
	_, err := e.RunTurn(context.Background(), req)
	var f *Failure
	if !errors.As(err, &f) || !f.Partial || len(m.calls) != 1 || text != "半句话" {
		t.Fatal(err, m.calls, text)
	}
}

func TestStreamingMayFallbackBeforeFirstText(t *testing.T) {
	m := &policyModel{fn: func(_ context.Context, p anthropic.MessageNewParams, onText func(string) error) (*anthropic.Message, error) {
		if p.Model != "backup" {
			return nil, io.ErrUnexpectedEOF
		}
		onText("你好。")
		return good(t), nil
	}}
	req := policyRequest()
	var text string
	req.OnText = func(s string) error { text += s; return nil }
	_, err := policyEngine(t, m, nil).RunTurn(context.Background(), req)
	if err != nil || text != "你好。" || len(m.calls) != 3 {
		t.Fatal(err, text, m.calls)
	}
}

func TestAttemptTimeoutAndInvalidOutputHaveBoundedFallback(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		m := &policyModel{fn: func(ctx context.Context, p anthropic.MessageNewParams, _ func(string) error) (*anthropic.Message, error) {
			if p.Model == "backup" {
				return good(t), nil
			}
			if invalid {
				return nil, nil
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		_, err := policyEngine(t, m, nil).RunTurn(context.Background(), policyRequest())
		if err != nil || len(m.calls) > 3 || m.calls[len(m.calls)-1] != "backup" {
			t.Fatal(err, m.calls)
		}
	}
	m := &policyModel{fn: func(context.Context, anthropic.MessageNewParams, func(string) error) (*anthropic.Message, error) {
		return good(t), nil
	}}
	req := policyRequest()
	validationErr := errors.New("illegal decision")
	req.ValidateText = func(string) error { return validationErr }
	_, err := policyEngine(t, m, nil).RunTurn(context.Background(), req)
	var f *Failure
	if !errors.As(err, &f) || f.Code != "invalid_output" || len(m.calls) != 2 {
		t.Fatal(err, m.calls)
	}
	if !errors.Is(err, validationErr) || strings.Contains(f.Error(), validationErr.Error()) || strings.Contains(f.PlayerMessage(), validationErr.Error()) {
		t.Fatal("validation cause must be retained internally without reaching player messages", err)
	}
}

func TestModelBudgetAndCircuit(t *testing.T) {
	m := &policyModel{fn: func(_ context.Context, p anthropic.MessageNewParams, _ func(string) error) (*anthropic.Message, error) {
		if p.Model == "backup" {
			return good(t), nil
		}
		return nil, &anthropic.Error{StatusCode: 429}
	}}
	e := policyEngine(t, m, func(c *Config) { c.MaxModelCalls = 1 })
	_, err := e.RunTurn(context.Background(), policyRequest())
	var f *Failure
	if !errors.As(err, &f) || f.Code != "budget_exhausted" || len(m.calls) != 1 {
		t.Fatal(err, m.calls)
	}
	m.calls = nil
	e = policyEngine(t, m, func(c *Config) { c.CircuitFailures = 2 })
	for i := 0; i < 2; i++ {
		if _, err = e.RunTurn(context.Background(), policyRequest()); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(m.calls, ",") != "small,small,backup,backup" {
		t.Fatal("circuit did not skip failing primary", m.calls)
	}
	e.breakerMu.Lock()
	b := e.breakers["small"]
	b.until = time.Now().Add(-time.Second)
	e.breakers["small"] = b
	e.breakerMu.Unlock()
	if !e.allowModel("small") || e.allowModel("small") {
		t.Fatal("half-open allowed more than one probe")
	}
	e.recordModel("small", false)
	if !e.allowModel("small") {
		t.Fatal("successful probe did not close circuit")
	}
}

func TestFallbackKeepsToolResultWithoutReexecutingTool(t *testing.T) {
	m := &policyModel{}
	executions := 0
	m.fn = func(_ context.Context, p anthropic.MessageNewParams, _ func(string) error) (*anthropic.Message, error) {
		if len(m.calls) == 1 {
			return mustMessage(t, `{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tool-1","name":"act","input":{}}]}`), nil
		}
		if p.Model == "small" {
			return nil, &anthropic.Error{StatusCode: 503}
		}
		if len(p.Messages) != 3 {
			t.Fatal("lost tool transcript", len(p.Messages))
		}
		return good(t), nil
	}
	e := policyEngine(t, m, nil)
	e.toolDefinitions["npc"] = BuildTools([]anthropic.ToolParam{{Name: "act", InputSchema: anthropic.ToolInputSchemaParam{Type: "object"}}})
	e.toolHandlers["npc"]["act"] = func(context.Context, Scope, map[string]any) (string, error) {
		executions++
		return "action committed", nil
	}
	_, err := e.RunTurn(context.Background(), policyRequest())
	if err != nil || executions != 1 {
		t.Fatal(err, executions, m.calls)
	}
}

func TestSDKRetriesDisabledAndSSEOverloadClassified(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(503)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`)
	}))
	defer server.Close()
	client := anthropic.NewClient(option.WithAPIKey("test"), option.WithBaseURL(server.URL))
	llm := &LLM{Client: &client}
	_, err := llm.Generate(context.Background(), anthropic.MessageNewParams{Model: "test", MaxTokens: 10, Messages: []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("hello"))}})
	if err == nil || calls != 1 {
		t.Fatal("SDK multiplied attempts", calls, err)
	}
	var streamErr anthropic.Error
	if err := json.Unmarshal([]byte(`{"error":{"type":"overloaded_error"}}`), &streamErr); err != nil {
		t.Fatal(err)
	}
	streamErr.StatusCode = 200
	code, retry, fallback := classify(&streamErr)
	if code != "unavailable" || !retry || !fallback {
		t.Fatal("SSE overload not retryable", code)
	}
}

func TestAuthenticationFailureDoesNotEventuallyTriggerFallback(t *testing.T) {
	m := &policyModel{fn: func(context.Context, anthropic.MessageNewParams, func(string) error) (*anthropic.Message, error) {
		return nil, &anthropic.Error{StatusCode: 401}
	}}
	e := policyEngine(t, m, nil)
	for i := 0; i < 5; i++ {
		_, _ = e.RunTurn(context.Background(), policyRequest())
	}
	if strings.Join(m.calls, ",") != "small,small,small,small,small" {
		t.Fatal("auth failures caused fallback", m.calls)
	}
}

func TestStaticPrefixOrderingAndPromptCacheControl(t *testing.T) {
	var captured anthropic.MessageNewParams
	m := &policyModel{fn: func(_ context.Context, p anthropic.MessageNewParams, _ func(string) error) (*anthropic.Message, error) {
		captured = p
		return good(t), nil
	}}
	req := TurnRequest{StaticSystemPrompt: "STATIC_RULES", SystemPrompt: "DYNAMIC_CTX", Input: "你好", ToolSet: "npc"}

	eDefault := policyEngine(t, m, nil)
	if _, err := eDefault.RunTurn(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if len(captured.System) != 2 || captured.System[0].Text != "STATIC_RULES" || captured.System[1].Text != "DYNAMIC_CTX" {
		t.Fatalf("unexpected system block order: %+v", captured.System)
	}
	if string(captured.System[0].CacheControl.Type) != "" {
		t.Fatalf("unexpected cache_control when disabled: %+v", captured.System[0].CacheControl)
	}

	eCached := policyEngine(t, m, func(c *Config) { c.EnablePromptCache = true })
	if _, err := eCached.RunTurn(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if string(captured.System[0].CacheControl.Type) != "ephemeral" || string(captured.System[1].CacheControl.Type) != "" {
		t.Fatalf("cache_control mismatch: %+v", captured.System)
	}
}

func TestTimeoutSwitchesDirectlyToFallbackWhenRemainingTurnTimeIsTight(t *testing.T) {
	m := &policyModel{fn: func(ctx context.Context, p anthropic.MessageNewParams, _ func(string) error) (*anthropic.Message, error) {
		if string(p.Model) == "backup" {
			return good(t), nil
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	e := policyEngine(t, m, func(c *Config) {
		c.AttemptTimeout = 28 * time.Millisecond
		c.TurnTimeout = 60 * time.Millisecond
	})
	res, err := e.RunTurn(context.Background(), policyRequest())
	if err != nil || res.Text != "你好。" {
		t.Fatalf("expected immediate fallback recovery, got res=%+v err=%v", res, err)
	}
	if strings.Join(m.calls, ",") != "small,backup" {
		t.Fatalf("expected direct switch after tight timeout, got calls=%v", m.calls)
	}
}

func TestCacheControlOnToolsAndAutoFallbackOn400(t *testing.T) {
	toolA := anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{Name: "tool_a"}}
	toolB := anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{Name: "tool_b"}}

	var seen []anthropic.MessageNewParams
	rejectNextCache := true
	m := &policyModel{fn: func(_ context.Context, p anthropic.MessageNewParams, _ func(string) error) (*anthropic.Message, error) {
		seen = append(seen, p)
		if rejectNextCache && len(p.System) > 0 && string(p.System[0].CacheControl.Type) == "ephemeral" {
			var cacheErr anthropic.Error
			if err := json.Unmarshal([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"unknown field cache_control"}}`), &cacheErr); err != nil {
				t.Fatal(err)
			}
			cacheErr.StatusCode = 400
			return nil, &cacheErr
		}
		return good(t), nil
	}}
	noopHandler := func(context.Context, Scope, map[string]any) (string, error) { return "{}", nil }
	e, err := New(m, Config{Model: "small", FallbackModel: "backup", MaxTokens: 100, MaxRounds: 3, MaxModelRetries: 1, MaxModelCalls: 5, RetryBaseDelay: time.Millisecond, AttemptTimeout: time.Second, TurnTimeout: time.Second, EnablePromptCache: true},
		map[string][]anthropic.ToolUnionParam{"npc": {toolA, toolB}},
		map[string]map[string]ToolHandler{"npc": {"tool_a": noopHandler, "tool_b": noopHandler}})
	if err != nil {
		t.Fatal(err)
	}

	req := TurnRequest{StaticSystemPrompt: "STATIC_RULES", SystemPrompt: "DYNAMIC_CTX", Input: "你好", ToolSet: "npc"}
	res, err := e.RunTurn(context.Background(), req)
	if err != nil || res.Text != "你好。" {
		t.Fatalf("expected cache_control 400 to strip and recover, got res=%+v err=%v", res, err)
	}
	if len(seen) != 2 {
		t.Fatalf("expected initial cached attempt + stripped retry, got %d calls", len(seen))
	}
	if string(seen[0].System[0].CacheControl.Type) != "ephemeral" || len(seen[0].Tools) != 2 || string(seen[0].Tools[0].OfTool.CacheControl.Type) != "" || string(seen[0].Tools[1].OfTool.CacheControl.Type) != "ephemeral" {
		t.Fatalf("expected ephemeral cache_control on system[0] and last tool only, got sys=%+v tools=%+v", seen[0].System, seen[0].Tools)
	}
	if string(seen[1].System[0].CacheControl.Type) != "" || string(seen[1].Tools[1].OfTool.CacheControl.Type) != "" {
		t.Fatalf("expected stripped cache_control on retry, got sys=%+v tools=%+v", seen[1].System, seen[1].Tools)
	}

	rejectNextCache = false
	if _, err := e.RunTurn(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 3 || string(seen[2].System[0].CacheControl.Type) != "" || string(seen[2].Tools[1].OfTool.CacheControl.Type) != "" {
		t.Fatalf("expected cache_control to stay disabled after rejection, got calls=%d sys=%+v", len(seen), seen[2].System)
	}

	mBad := &policyModel{fn: func(context.Context, anthropic.MessageNewParams, func(string) error) (*anthropic.Message, error) {
		var badErr anthropic.Error
		if err := json.Unmarshal([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"invalid model"}}`), &badErr); err != nil {
			t.Fatal(err)
		}
		badErr.StatusCode = 400
		return nil, &badErr
	}}
	eBad := policyEngine(t, mBad, func(c *Config) { c.EnablePromptCache = true })
	_, err = eBad.RunTurn(context.Background(), req)
	var fail *Failure
	if !errors.As(err, &fail) || fail.Code != "configuration" || len(mBad.calls) != 1 {
		t.Fatalf("expected normal 400 to fail immediately as configuration, got err=%v calls=%v", err, mBad.calls)
	}
}

func TestStructuredOutputForcedToolChoiceAnd400Fallback(t *testing.T) {
	spec := &StructuredOutputSpec{
		ToolName:    "submit_decision",
		Description: "submit structured JSON",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{"type": "string", "enum": []string{"ok", "stop"}},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
	}

	var seen []anthropic.MessageNewParams
	rejectToolChoice := false
	m := &policyModel{fn: func(_ context.Context, p anthropic.MessageNewParams, _ func(string) error) (*anthropic.Message, error) {
		seen = append(seen, p)
		if rejectToolChoice && p.ToolChoice.OfTool != nil {
			var tcErr anthropic.Error
			if err := json.Unmarshal([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"unsupported field tool_choice"}}`), &tcErr); err != nil {
				t.Fatal(err)
			}
			tcErr.StatusCode = 400
			return nil, &tcErr
		}
		if p.ToolChoice.OfTool != nil {
			var msg anthropic.Message
			if err := json.Unmarshal([]byte(`{"id":"m1","type":"message","role":"assistant","model":"small","stop_reason":"tool_use","content":[{"type":"tool_use","id":"t1","name":"submit_decision","input":{"action":"ok"}}],"usage":{"input_tokens":1,"output_tokens":1}}`), &msg); err != nil {
				t.Fatal(err)
			}
			return &msg, nil
		}
		var msg anthropic.Message
		if err := json.Unmarshal([]byte(`{"id":"m2","type":"message","role":"assistant","model":"small","stop_reason":"end_turn","content":[{"type":"text","text":"{\"action\":\"ok\"}"}],"usage":{"input_tokens":1,"output_tokens":1}}`), &msg); err != nil {
			t.Fatal(err)
		}
		return &msg, nil
	}}

	e, err := New(m, Config{
		Model:               "small",
		FallbackModel:       "backup",
		MaxTokens:           100,
		MaxRounds:           1,
		MaxModelRetries:     1,
		MaxModelCalls:       5,
		RetryBaseDelay:      time.Millisecond,
		AttemptTimeout:      time.Second,
		TurnTimeout:         time.Second,
		DefaultCapabilities: ProviderCapabilities{SupportsForcedToolChoice: true},
	},
		map[string][]anthropic.ToolUnionParam{"director": {}},
		map[string]map[string]ToolHandler{"director": {}})
	if err != nil {
		t.Fatal(err)
	}

	req := TurnRequest{
		StaticSystemPrompt: "DECISION_RULES",
		Input:              "{}",
		ToolSet:            "director",
		StructuredOutput:   spec,
		ValidateText: func(text string) error {
			if !strings.Contains(text, `"ok"`) {
				return errors.New("bad action")
			}
			return nil
		},
	}

	res, err := e.RunTurn(context.Background(), req)
	if err != nil || res.StopReason != "end_turn" || !strings.Contains(res.Text, `"ok"`) {
		t.Fatalf("expected direct structured tool return, got res=%+v err=%v", res, err)
	}
	if len(seen) != 1 || seen[0].ToolChoice.OfTool == nil || seen[0].ToolChoice.OfTool.Name != "submit_decision" {
		t.Fatalf("expected forced tool_choice on call 0, got %+v", seen)
	}

	rejectToolChoice = true
	res, err = e.RunTurn(context.Background(), req)
	if err != nil || !strings.Contains(res.Text, `"ok"`) {
		t.Fatalf("expected automatic fallback to plain JSON after tool_choice 400, got res=%+v err=%v", res, err)
	}
	if len(seen) != 3 || seen[2].ToolChoice.OfTool != nil {
		t.Fatalf("expected stripped tool_choice retry on call 2, got len=%d", len(seen))
	}
}

func TestStructuredOutputMultiToolOrderTransformAndFallback(t *testing.T) {
	spec := &StructuredOutputSpec{
		Tools: []StructuredOutputTool{
			{
				Name:        "ask_question",
				Description: "ask counterpart",
				Schema: map[string]any{
					"type": "object",
					"properties": OrderedSchemaProperties{
						{Name: "constraint_check", Schema: map[string]any{"type": "string"}},
						{Name: "question", Schema: map[string]any{"type": "string"}},
					},
					"required":             []string{"constraint_check", "question"},
					"additionalProperties": false,
				},
				FixedFields: map[string]any{"action": "ask_question", "target": "merchant"},
				CopyFields:  map[string]string{"speech": "question"},
				StripFields: []string{"constraint_check"},
			},
			{
				Name:        "stop",
				Description: "stop",
				Schema: map[string]any{
					"type": "object",
					"properties": OrderedSchemaProperties{
						{Name: "constraint_check", Schema: map[string]any{"type": "string"}},
						{Name: "reason", Schema: map[string]any{"type": "string"}},
					},
					"required":             []string{"constraint_check", "reason"},
					"additionalProperties": false,
				},
				FixedFields: map[string]any{"action": "stop"},
				StripFields: []string{"constraint_check"},
			},
		},
	}

	var seen []anthropic.MessageNewParams
	rejectToolChoice := false
	m := &policyModel{fn: func(_ context.Context, p anthropic.MessageNewParams, _ func(string) error) (*anthropic.Message, error) {
		seen = append(seen, p)
		if rejectToolChoice && p.ToolChoice.OfAny != nil {
			var tcErr anthropic.Error
			if err := json.Unmarshal([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"unsupported tool_choice"}}`), &tcErr); err != nil {
				t.Fatal(err)
			}
			tcErr.StatusCode = 400
			return nil, &tcErr
		}
		if p.ToolChoice.OfAny != nil {
			var msg anthropic.Message
			if err := json.Unmarshal([]byte(`{"id":"m1","type":"message","role":"assistant","model":"small","stop_reason":"tool_use","content":[{"type":"tool_use","id":"t1","name":"ask_question","input":{"constraint_check":"missing deadline","question":"什么时候要用车？"}}],"usage":{"input_tokens":1,"output_tokens":1}}`), &msg); err != nil {
				t.Fatal(err)
			}
			return &msg, nil
		}
		var msg anthropic.Message
		if err := json.Unmarshal([]byte(`{"id":"m2","type":"message","role":"assistant","model":"small","stop_reason":"end_turn","content":[{"type":"text","text":"{\"action\":\"stop\",\"reason\":\"ok\"}"}],"usage":{"input_tokens":1,"output_tokens":1}}`), &msg); err != nil {
			t.Fatal(err)
		}
		return &msg, nil
	}}

	e, err := New(m, Config{
		Model:               "small",
		MaxTokens:           100,
		MaxRounds:           1,
		MaxModelRetries:     1,
		MaxModelCalls:       5,
		RetryBaseDelay:      time.Millisecond,
		AttemptTimeout:      time.Second,
		TurnTimeout:         time.Second,
		DefaultCapabilities: ProviderCapabilities{SupportsForcedToolChoice: true, SupportsExplicitCache: true},
	},
		map[string][]anthropic.ToolUnionParam{"director": {}},
		map[string]map[string]ToolHandler{"director": {}})
	if err != nil {
		t.Fatal(err)
	}

	req := TurnRequest{
		StaticSystemPrompt: "RULES",
		Input:              "{}",
		ToolSet:            "director",
		StructuredOutput:   spec,
		ValidateText: func(text string) error {
			var obj map[string]any
			if err := json.Unmarshal([]byte(text), &obj); err != nil {
				return err
			}
			if _, hasCheck := obj["constraint_check"]; hasCheck {
				return errors.New("constraint_check should have been stripped")
			}
			return nil
		},
	}

	res, err := e.RunTurn(context.Background(), req)
	if err != nil {
		t.Fatalf("expected multi-tool run to succeed, got %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(res.Text), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["action"] != "ask_question" || decoded["target"] != "merchant" || decoded["speech"] != "什么时候要用车？" {
		t.Fatalf("unexpected transformed output: %+v", decoded)
	}
	if len(seen) != 1 || seen[0].ToolChoice.OfAny == nil || len(seen[0].Tools) != 2 {
		t.Fatalf("expected OfAny with 2 tools, got %+v", seen)
	}
	if seen[0].Tools[0].OfTool.CacheControl.Type != "" || seen[0].Tools[1].OfTool.CacheControl.Type == "" {
		t.Fatalf("expected explicit cache anchor only on last tool, got %+v", seen[0].Tools)
	}
	rawParams, err := json.Marshal(seen[0])
	if err != nil {
		t.Fatal(err)
	}
	idxCheck := strings.Index(string(rawParams), `"constraint_check"`)
	idxQuestion := strings.Index(string(rawParams), `"question"`)
	if idxCheck < 0 || idxQuestion < 0 || idxCheck >= idxQuestion {
		t.Fatalf("expected constraint_check before question in JSON schema, got %s", rawParams)
	}

	rejectToolChoice = true
	res, err = e.RunTurn(context.Background(), req)
	if err != nil || !strings.Contains(res.Text, `"stop"`) {
		t.Fatalf("expected automatic fallback after OfAny tool_choice 400, got res=%+v err=%v", res, err)
	}
	if len(seen) != 3 || seen[2].ToolChoice.OfAny != nil || len(seen[2].Tools) != 0 {
		t.Fatalf("expected stripped OfAny retry on call 2, got %+v", seen[2])
	}
}

func TestDisableThinkingAndUnsupportedFallback(t *testing.T) {
	var seen []anthropic.MessageNewParams
	rejectThinking := false
	m := &policyModel{fn: func(_ context.Context, p anthropic.MessageNewParams, _ func(string) error) (*anthropic.Message, error) {
		seen = append(seen, p)
		if rejectThinking && p.Thinking.OfDisabled != nil {
			var apiErr anthropic.Error
			if err := json.Unmarshal([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"unsupported parameter: thinking"}}`), &apiErr); err != nil {
				t.Fatal(err)
			}
			apiErr.StatusCode = 400
			return nil, &apiErr
		}
		var msg anthropic.Message
		if err := json.Unmarshal([]byte(`{"id":"m1","type":"message","role":"assistant","model":"small","stop_reason":"end_turn","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"output_tokens":1}}`), &msg); err != nil {
			t.Fatal(err)
		}
		return &msg, nil
	}}

	e, err := New(m, Config{
		Model:               "small",
		MaxTokens:           100,
		MaxRounds:           1,
		MaxModelRetries:     1,
		MaxModelCalls:       5,
		RetryBaseDelay:      time.Millisecond,
		AttemptTimeout:      time.Second,
		TurnTimeout:         time.Second,
		DefaultCapabilities: ProviderCapabilities{DisableThinking: true},
	},
		map[string][]anthropic.ToolUnionParam{"director": {}},
		map[string]map[string]ToolHandler{"director": {}})
	if err != nil {
		t.Fatal(err)
	}

	req := TurnRequest{StaticSystemPrompt: "RULES", Input: "{}", ToolSet: "director"}
	res, err := e.RunTurn(context.Background(), req)
	if err != nil || res.Text != "ok" || len(seen) != 1 {
		t.Fatalf("expected thinking disabled turn to succeed, res=%+v seen=%d err=%v", res, len(seen), err)
	}
	rawParams, err := json.Marshal(seen[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawParams), `"thinking":{"type":"disabled"}`) {
		t.Fatalf("expected serialized thinking disabled param, got %s", rawParams)
	}

	rejectThinking = true
	res, err = e.RunTurn(context.Background(), req)
	if err != nil || res.Text != "ok" {
		t.Fatalf("expected 400 thinking fallback to succeed, res=%+v err=%v", res, err)
	}
	if len(seen) != 3 || seen[2].Thinking.OfDisabled != nil {
		t.Fatalf("expected retry without thinking on call 3, got %+v", seen)
	}
}
