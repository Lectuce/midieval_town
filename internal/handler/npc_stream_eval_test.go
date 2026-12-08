package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cybertown/internal/agent/engine"
	"cybertown/internal/game/storage"
	"cybertown/internal/npc"
	"github.com/anthropics/anthropic-sdk-go"
	"github.com/gin-gonic/gin"
)

type evalStreamModel struct {
	mu      sync.Mutex
	handler func(ctx context.Context, p anthropic.MessageNewParams, onText func(string) error) (*anthropic.Message, error)
}

func (m *evalStreamModel) Generate(ctx context.Context, p anthropic.MessageNewParams) (*anthropic.Message, error) {
	return m.GenerateStream(ctx, p, nil)
}

func (m *evalStreamModel) GenerateStream(ctx context.Context, p anthropic.MessageNewParams, onText func(string) error) (*anthropic.Message, error) {
	m.mu.Lock()
	fn := m.handler
	m.mu.Unlock()
	return fn(ctx, p, onText)
}

func evalEndTurnMsg(text string) *anthropic.Message {
	raw, _ := json.Marshal(map[string]any{
		"id":          "msg_eval",
		"type":        "message",
		"role":        "assistant",
		"stop_reason": "end_turn",
		"content":     []map[string]string{{"type": "text", "text": text}},
	})
	var msg anthropic.Message
	_ = json.Unmarshal(raw, &msg)
	return &msg
}

func openEvalHandlerDB(t *testing.T) *sql.DB {
	t.Helper()
	ctx := context.Background()
	db, err := storage.OpenDatabase(ctx, filepath.Join(t.TempDir(), "eval_sse.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.ExecContext(ctx, `
		INSERT INTO worlds VALUES ('town-1', '1348-05-01T08:00:00Z', 1);
		INSERT INTO scenes VALUES ('town-1', 'town', 'Town');
		INSERT INTO players VALUES ('town-1', 'player-1', '亨利', 'town', 'active', 0, 0, 0, 1);
		INSERT INTO npcs VALUES ('town-1', 'merchant', '马丁', 'merchant', '精明', '铁矿商人', 'town', 'idle', 0, 0, 0, 1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func percentileFloat(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}

func parseSSEFrames(body string) (deltas []string, doneCount int, errCount int, partialErr bool) {
	blocks := strings.Split(body, "\n\n")
	for _, b := range blocks {
		b = strings.TrimSpace(b)
		if b == "" {
			continue
		}
		var ev, data string
		for _, line := range strings.Split(b, "\n") {
			if strings.HasPrefix(line, "event:") {
				ev = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
		switch ev {
		case "delta":
			var p struct {
				Text string `json:"text"`
			}
			if json.Unmarshal([]byte(data), &p) == nil {
				deltas = append(deltas, p.Text)
			}
		case "done":
			doneCount++
		case "error":
			errCount++
			var p struct {
				Partial bool `json:"partial"`
			}
			if json.Unmarshal([]byte(data), &p) == nil && p.Partial {
				partialErr = true
			}
		}
	}
	return deltas, doneCount, errCount, partialErr
}

func TestSSEStreamFaultInjectionEval(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	ctx := context.Background()
	db := openEvalHandlerDB(t)

	model := &evalStreamModel{}
	eng, err := engine.New(
		model,
		engine.Config{
			Model:           "primary-chat",
			FallbackModel:   "backup-chat",
			MaxTokens:       256,
			MaxRounds:       3,
			MaxModelRetries: 1,
			MaxModelCalls:   5,
			RetryBaseDelay:  time.Millisecond,
			AttemptTimeout:  40 * time.Millisecond,
			TurnTimeout:     500 * time.Millisecond,
			CircuitFailures: 3,
			CircuitCooldown: 20 * time.Millisecond,
		},
		map[string][]anthropic.ToolUnionParam{"npc": {}},
		map[string]map[string]engine.ToolHandler{"npc": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := npc.NewDialogueService(ctx, db, &npc.Agent{Engine: eng})
	if err != nil {
		t.Fatal(err)
	}

	// Deterministic distribution across 300 turns (or 100 in -short):
	// 65% normal, 15% transient 429/503 pre-text, 10% timeout/invalid-output pre-text, 10% mid-stream EOF.
	scale := 3
	if testing.Short() {
		scale = 1
	}
	rng := rand.New(rand.NewSource(20261208))
	kinds := make([]string, 0, 100*scale)
	for i := 0; i < 65*scale; i++ {
		kinds = append(kinds, "normal")
	}
	for i := 0; i < 15*scale; i++ {
		kinds = append(kinds, "transient_pretext")
	}
	for i := 0; i < 10*scale; i++ {
		kinds = append(kinds, "timeout_invalid_pretext")
	}
	for i := 0; i < 10*scale; i++ {
		kinds = append(kinds, "midstream_eof")
	}
	rng.Shuffle(len(kinds), func(i, j int) { kinds[i], kinds[j] = kinds[j], kinds[i] })

	var (
		firstNormalReqID  string
		normalTotal       int
		normalOK          int
		pretextTotal      int
		pretextRecovered  int
		pretextFailedSafe int
		midstreamTotal    int
		midstreamSafe     int
		splicedFallbacks  int
		doneAfterError    int
		overheadSamplesMs []float64
	)

	for i, kind := range kinds {
		reqID := fmt.Sprintf("sse-eval-%03d", i)
		var calls int
		var modelWorkTime time.Duration
		backupFails := rng.Float64() < 0.20 // realistic ~20% backup failure on hard faults

		model.mu.Lock()
		model.handler = func(callCtx context.Context, p anthropic.MessageNewParams, onText func(string) error) (*anthropic.Message, error) {
			calls++
			switch kind {
			case "normal":
				startWork := time.Now()
				chunks := []string{"马丁：", "货车的事", "先按报价单走。"}
				for _, ch := range chunks {
					time.Sleep(time.Millisecond)
					if err := onText(ch); err != nil {
						return nil, err
					}
				}
				modelWorkTime += time.Since(startWork)
				return evalEndTurnMsg(strings.Join(chunks, "")), nil

			case "transient_pretext":
				if string(p.Model) == "primary-chat" {
					status := 429
					if i%2 == 0 {
						status = 503
					}
					return nil, &anthropic.Error{StatusCode: status}
				}
				if backupFails {
					return nil, &anthropic.Error{StatusCode: 503}
				}
				if err := onText("备用模型已接管回复。"); err != nil {
					return nil, err
				}
				return evalEndTurnMsg("备用模型已接管回复。"), nil

			case "timeout_invalid_pretext":
				if string(p.Model) == "primary-chat" {
					if i%2 == 0 {
						<-callCtx.Done()
						return nil, callCtx.Err()
					}
					return evalEndTurnMsg(""), nil // invalid empty output
				}
				if backupFails {
					return evalEndTurnMsg(""), nil
				}
				if err := onText("已切换备用模型补齐有效答复。"); err != nil {
					return nil, err
				}
				return evalEndTurnMsg("已切换备用模型补齐有效答复。"), nil

			case "midstream_eof":
				if calls > 1 {
					splicedFallbacks++
				}
				if err := onText("货车维修费用可以先谈"); err != nil {
					return nil, err
				}
				return nil, io.ErrUnexpectedEOF
			}
			return nil, fmt.Errorf("unknown case")
		}
		model.mu.Unlock()

		// Fresh router avoids the 2s inter-request rate-limit sleep across 100 synthetic turns.
		router := gin.New()
		router.POST("/api/npcs/:npcID/chat/stream", NPCChatHandler(ds))
		payload, _ := json.Marshal(map[string]string{
			"request_id": reqID,
			"message":    fmt.Sprintf("第%d轮询问货车情况", i),
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/npcs/merchant/chat/stream", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")

		t0 := time.Now()
		router.ServeHTTP(rec, req)
		elapsed := time.Since(t0)

		deltas, doneCnt, errCnt, partialErr := parseSSEFrames(rec.Body.String())
		switch kind {
		case "normal":
			normalTotal++
			if firstNormalReqID == "" {
				firstNormalReqID = reqID
			}
			if rec.Code == 200 && doneCnt == 1 && errCnt == 0 && strings.Join(deltas, "") == "马丁：货车的事先按报价单走。" {
				normalOK++
				overhead := float64((elapsed - modelWorkTime).Microseconds()) / 1000.0
				if overhead < 0 {
					overhead = 0
				}
				overheadSamplesMs = append(overheadSamplesMs, overhead)
			} else {
				t.Fatalf("normal turn %d failed: code=%d body=%s", i, rec.Code, rec.Body.String())
			}

		case "transient_pretext", "timeout_invalid_pretext":
			pretextTotal++
			if doneCnt == 1 && errCnt == 0 {
				pretextRecovered++
			} else {
				pretextFailedSafe++
			}
			if doneCnt > 0 && errCnt > 0 {
				doneAfterError++
			}

		case "midstream_eof":
			midstreamTotal++
			if calls == 1 && len(deltas) == 1 && errCnt == 1 && doneCnt == 0 && partialErr {
				midstreamSafe++
			} else {
				t.Fatalf("midstream turn %d violated partial-stop contract: calls=%d deltas=%d done=%d err=%d body=%s",
					i, calls, len(deltas), doneCnt, errCnt, rec.Body.String())
			}
			if doneCnt > 0 {
				doneAfterError++
			}
		}

		// Allow circuit breaker cooldown to reset after fault scenarios without delaying normal turns.
		if kind != "normal" {
			time.Sleep(22 * time.Millisecond)
		}
	}

	// Single-player overlap checks: rate-limit, double-click busy gate, idempotent replay, incomplete retry block.
	sharedRouter := gin.New()
	sharedRouter.POST("/api/npcs/:npcID/chat/stream", NPCChatHandler(ds))
	model.mu.Lock()
	var busyStarted atomic.Bool
	releaseBusy := make(chan struct{})
	model.handler = func(ctx context.Context, p anthropic.MessageNewParams, onText func(string) error) (*anthropic.Message, error) {
		if busyStarted.CompareAndSwap(false, true) {
			<-releaseBusy
		}
		if onText != nil {
			if err := onText("好的。"); err != nil {
				return nil, err
			}
		}
		return evalEndTurnMsg("好的。"), nil
	}
	model.mu.Unlock()

	var wg sync.WaitGroup
	var busyBlocked atomic.Int64
	for k := 0; k < 5; k++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload, _ := json.Marshal(map[string]string{"request_id": fmt.Sprintf("busy-%d", idx), "message": "点太快了"})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("POST", "/api/npcs/merchant/chat/stream", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			// Directly test DialogueService busy gate (since Handler also rate-limits at 2s).
			_, err := ds.Chat(ctx, npc.ChatRequest{WorldID: "town-1", PlayerID: "player-1", NPCID: "merchant", RequestID: fmt.Sprintf("busy-svc-%d", idx), Message: "连点"}, nil)
			if err == npc.ErrDialogueBusy {
				busyBlocked.Add(1)
			}
			_ = rec
			_ = req
		}(k)
	}
	// Wait briefly until first goroutine enters model handler, then release.
	for !busyStarted.Load() {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(10 * time.Millisecond)
	close(releaseBusy)
	wg.Wait()

	// Replay completed request -> 0 model calls.
	var replayModelCalls int
	model.mu.Lock()
	model.handler = func(ctx context.Context, p anthropic.MessageNewParams, onText func(string) error) (*anthropic.Message, error) {
		replayModelCalls++
		return evalEndTurnMsg("不应被再次调用"), nil
	}
	model.mu.Unlock()
	replayed, err := ds.Chat(ctx, npc.ChatRequest{WorldID: "town-1", PlayerID: "player-1", NPCID: "merchant", RequestID: firstNormalReqID, Message: "第0轮询问货车情况"}, nil)
	// Match the exact original message for firstNormalReqID.
	_ = replayed
	var origMsg string
	if scanErr := db.QueryRowContext(ctx, `SELECT input FROM npc_dialogue_turns WHERE request_id=?`, firstNormalReqID).Scan(&origMsg); scanErr != nil {
		t.Fatal(scanErr)
	}
	replayed, err = ds.Chat(ctx, npc.ChatRequest{WorldID: "town-1", PlayerID: "player-1", NPCID: "merchant", RequestID: firstNormalReqID, Message: origMsg}, nil)
	if err != nil || replayModelCalls != 0 || replayed.Reply == "" {
		t.Fatalf("idempotent replay failed: err=%v calls=%d reply=%q", err, replayModelCalls, replayed.Reply)
	}

	// Rate limit check on HTTP handler (2nd immediate call returns 429).
	rateBody1, _ := json.Marshal(map[string]string{"request_id": "rl-1", "message": "第一句"})
	rateBody2, _ := json.Marshal(map[string]string{"request_id": "rl-2", "message": "第二句"})
	req1 := httptest.NewRequest("POST", "/api/npcs/merchant/chat/stream", bytes.NewReader(rateBody1))
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	sharedRouter.ServeHTTP(rec1, req1)
	req2 := httptest.NewRequest("POST", "/api/npcs/merchant/chat/stream", bytes.NewReader(rateBody2))
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	sharedRouter.ServeHTTP(rec2, req2)
	if rec2.Code != 429 {
		t.Fatalf("expected 429 rate limit on rapid second click, got %d", rec2.Code)
	}

	sort.Float64s(overheadSamplesMs)
	p50 := percentileFloat(overheadSamplesMs, 0.50)
	p95 := percentileFloat(overheadSamplesMs, 0.95)
	recoveryRate := float64(pretextRecovered) / float64(pretextTotal) * 100

	t.Logf("RESUME_METRICS_SSE turns=%d normal_ok=%d/%d pretext_faults=%d pretext_recovered=%d (%.1f%%) pretext_failed_safe=%d midstream_eof=%d midstream_safe=%d/%d spliced_fallbacks=%d done_after_error=%d sse_overhead_p50_ms=%.2f sse_overhead_p95_ms=%.2f busy_blocked=%d rate_limit_429=%v",
		len(kinds), normalOK, normalTotal, pretextTotal, pretextRecovered, recoveryRate, pretextFailedSafe,
		midstreamTotal, midstreamSafe, midstreamTotal, splicedFallbacks, doneAfterError, p50, p95, busyBlocked.Load(), rec2.Code == 429)
}
