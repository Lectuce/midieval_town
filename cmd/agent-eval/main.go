// agent-eval exercises production agents/services against disposable fixtures.
// It never opens data/game.db. Run through scripts/Evaluate-Agent.ps1.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	config "cybertown/internal/agent/config"
	"cybertown/internal/agent/engine"
	"cybertown/internal/director"
	"cybertown/internal/game"
	"cybertown/internal/game/actor"
	neg "cybertown/internal/game/negotiation"
	"cybertown/internal/game/storage"
	"cybertown/internal/game/transport"
	"cybertown/internal/game/world"
	"cybertown/internal/npc"
	"github.com/anthropics/anthropic-sdk-go"
)

type Case struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Input   string `json:"input"`
	Actor   string `json:"actor"`
	Fixture string `json:"fixture"`
}
type Recorder struct {
	repairPrefix     *engine.ArkRepairPrefix
	prefixRejected   int
	Model            engine.Model
	Calls            []map[string]any
	Tools            []map[string]any
	Remaining        *int
	Stage            string
	EventID          string
	DecisionInput    *neg.DiscussionInput
	sessionNamespace string
	lastEvent        string
	lastMessagesHash string
}

func (r *Recorder) call(ctx context.Context, p anthropic.MessageNewParams, cb func(string) error) (*anthropic.Message, error) {
	return r.recordRequest("", p, func() (*anthropic.Message, error) {
		if cb != nil {
			return r.Model.(engine.StreamingModel).GenerateStream(ctx, p, cb)
		}
		return r.Model.Generate(ctx, p)
	})
}

func (r *Recorder) recordRequest(operation string, p anthropic.MessageNewParams, send func() (*anthropic.Message, error)) (*anthropic.Message, error) {
	if r.prefixRejected != 0 {
		return nil, fmt.Errorf("evaluation stopped after Ark prefix creation returned HTTP %d", r.prefixRejected)
	}
	if *r.Remaining <= 0 {
		return nil, fmt.Errorf("evaluation request budget exhausted")
	}
	*r.Remaining--
	start := time.Now()
	m, err := send()
	row := map[string]any{"model": p.Model, "stage": r.Stage, "elapsed_ms": float64(time.Since(start).Microseconds()) / 1000, "ok": err == nil, "usage": nil}
	row["event_id"] = r.EventID
	if operation != "" {
		row["ark_prefix_operation"] = operation
	}
	if operation != "create" {
		r.recordCacheRequest(row, p)
		if operation == "reuse" {
			row["cache_affinity_sent"] = false
		}
	}
	if operation != "create" && r.DecisionInput != nil {
		valid := false
		if m != nil && err == nil {
			text := ""
			usedForcedTool := false
			for _, b := range m.Content {
				if p.ToolChoice.OfTool != nil && b.Type == "tool_use" && b.Name == p.ToolChoice.OfTool.Name {
					text = strings.TrimSpace(string(b.Input))
					usedForcedTool = true
					break
				}
				if b.Type == "text" {
					text += b.Text
				}
			}
			_, e := neg.DecodeDiscussionModelOutput(*r.DecisionInput, text)
			stopOK := m.StopReason == anthropic.StopReasonEndTurn || (usedForcedTool && m.StopReason == anthropic.StopReasonToolUse)
			valid = e == nil && stopOK
			if e != nil {
				row["validation_error"] = e.Error()
			} else if !stopOK {
				row["validation_error"] = "incomplete_model_output"
			}
		}
		row["decision_valid"] = valid
	}
	if m != nil {
		if operation != "" {
			row["response_model"] = m.Model
		}
		if operation == "" || m.Usage.JSON.InputTokens.Valid() {
			row["usage"] = m.Usage
		}
		row["stop_reason"] = m.StopReason
		// Only public text/tool requests: never persist thinking blocks or provider error bodies.
		blocks := []map[string]any{}
		for _, b := range m.Content {
			if b.Type == "tool_use" {
				blocks = append(blocks, map[string]any{"type": b.Type, "name": b.Name, "input": json.RawMessage(b.Input)})
			}
			if b.Type == "text" {
				blocks = append(blocks, map[string]any{"type": b.Type, "text": b.Text})
			}
		}
		row["output"] = blocks
	}
	if err != nil {
		row["error_type"] = fmt.Sprintf("%T", err)
		var api *anthropic.Error
		if operation == "create" && errors.As(err, &api) {
			row["http_status"] = api.StatusCode
			switch api.StatusCode {
			case 400, 401, 403, 404, 405, 422:
				r.prefixRejected = api.StatusCode
			}
		}
	}
	r.Calls = append(r.Calls, row)
	return m, err
}
func (r *Recorder) Generate(c context.Context, p anthropic.MessageNewParams) (*anthropic.Message, error) {
	return r.call(c, p, nil)
}
func (r *Recorder) GenerateStream(c context.Context, p anthropic.MessageNewParams, f func(string) error) (*anthropic.Message, error) {
	return r.call(c, p, f)
}

func makeEngine(db *sql.DB, r *Recorder, task string) (*engine.Engine, error) {
	tokens, rounds, timeout := int64(1024), 1, 60*time.Second
	switch task {
	case "npc":
		tokens, rounds, timeout = 512, 3, 60*time.Second
	case "director":
		var err error
		if tokens, err = config.EnvMaxTokens("DIRECTOR_MAX_TOKENS", 1024); err != nil {
			return nil, err
		}
	case "negotiation_discussion":
		var err error
		if tokens, err = config.EnvMaxTokens("DISCUSSION_MAX_TOKENS", 1024); err != nil {
			return nil, err
		}
	}
	cfg, err := config.GameEngineConfig([]string{task}, tokens, rounds, timeout)
	if err != nil {
		return nil, err
	}
	cfg.CacheSessionNamespace = r.sessionNamespace
	if task == "negotiation_discussion" || task == "director" {
		config.ConfigureArkPrefix(&cfg, r.repairPrefix)
		cfg.ObserveRepairRequest = r.recordRequest
	}
	defs := map[string][]anthropic.ToolUnionParam{task: {}}
	handlers := map[string]map[string]engine.ToolHandler{task: {}}
	if task == "npc" {
		defs = engine.ToolDefinitions
		for name, h := range npc.BuildToolHandlers(db) {
			handlers[task][name] = func(ctx context.Context, s engine.Scope, in map[string]any) (string, error) {
				out, err := h(ctx, s, in)
				row := map[string]any{"name": name, "input": in, "ok": err == nil, "result": out}
				if err != nil {
					row["error"] = err.Error()
				}
				r.Tools = append(r.Tools, row)
				return out, err
			}
		}
	}
	return engine.New(r, cfg, defs, handlers)
}

// Fixture starts at the authoritative arrived-meeting boundary. Invitation,
// movement, browser rendering and live users are NOT claimed by this runner.
func fixture(path string, c Case) (*sql.DB, error) {
	ctx := context.Background()
	db, err := storage.OpenDatabase(ctx, path)
	if err != nil {
		return nil, err
	}
	fail := func(e error) (*sql.DB, error) { db.Close(); return nil, e }
	if err = neg.InitDiscussion(ctx, db); err != nil {
		return fail(err)
	}
	if _, err = db.Exec(fixtureSQL); err != nil {
		return fail(err)
	}
	// Reuse the shipped character profiles rather than unit-test placeholder personas.
	root, err := os.Getwd()
	if err != nil {
		return fail(err)
	}
	for {
		if _, e := os.Stat(filepath.Join(root, "go.mod")); e == nil {
			break
		}
		parent := filepath.Dir(root)
		if parent == root {
			return fail(fmt.Errorf("run evaluator within the project"))
		}
		root = parent
	}
	town, err := world.LoadTownConfig(filepath.Join(root, "config", "town", "town.json"))
	if err != nil {
		return fail(err)
	}
	for _, ch := range town.NPCs {
		if ch.ID == "merchant" || ch.ID == "blacksmith" {
			if _, err = db.Exec("UPDATE npcs SET name=?,role=?,persona=?,background=? WHERE id=?", ch.Name, ch.Role, ch.Persona, ch.Background, ch.ID); err != nil {
				return fail(err)
			}
		}
	}
	if len(town.Players) > 0 {
		if _, err = db.Exec("UPDATE players SET name=?", town.Players[0].Name); err != nil {
			return fail(err)
		}
	}
	switch c.Fixture {
	case "normal", "dispute", "legacy_normal", "followup_normal", "followup_reject", "followup_changed", "followup_budget_choice", "followup_urgent_choice", "followup_deadline_stop", "followup_payer_decline":
	case "tight":
		_, err = db.Exec("UPDATE repair_needs SET needed_by='1348-05-01T08:30:00Z',deadline_kind='hard'")
	case "budget":
		_, err = db.Exec("UPDATE repair_needs SET preferred_price_coins=2,max_price_coins=2")
	case "funds":
		_, err = db.Exec("UPDATE npc_inventory SET quantity=1 WHERE npc_id='merchant' AND item_id='coin'")
	case "coordination_flexible", "coordination_tight":
		deadline := "1348-05-01T12:00:00Z"
		if c.Fixture == "coordination_tight" {
			deadline = "1348-05-01T09:30:00Z"
		}
		_, err = db.Exec("UPDATE repair_needs SET preferred_price_coins=3,max_price_coins=3,deadline_kind='hard',needed_by=?", deadline)
	default:
		return fail(fmt.Errorf("unknown fixture %s", c.Fixture))
	}
	if err != nil {
		return fail(err)
	}
	if c.Kind == "npc" || c.Kind == "memory" {
		// Keep the repair request available to a normal chat, without a competing meeting.
		_, err = db.Exec("DELETE FROM npc_move_jobs; DELETE FROM negotiation_participants; DELETE FROM negotiations; DELETE FROM repair_proposals; UPDATE npcs SET current_activity='idle'")
		if err != nil {
			return fail(err)
		}
	} else {
		if err = neg.EnsureDiscussionStarted(ctx, db, "w", "n"); err != nil {
			return fail(err)
		}
		if c.Kind == "director" || c.Fixture == "legacy_normal" {
			if _, err = db.Exec(`UPDATE negotiation_discussion_data SET payload_json='{}' WHERE kind='opening'`); err != nil {
				return fail(err)
			}
		}
		if c.Kind == "followup" {
			if err = seedFollowupFixture(ctx, db, town, c); err != nil {
				return fail(err)
			}
			if err = transport.InitRoutes(ctx, db, "w", filepath.Join(root, "config", "town", "transport_routes.json")); err != nil {
				return fail(err)
			}
		}
		if c.Fixture == "coordination_flexible" || c.Fixture == "coordination_tight" {
			// Designed boundary fixture, not model-generated history. Both worlds
			// have identical public facts until the payer discloses the deadline.
			w, e := neg.ClaimDiscussion(ctx, db)
			if e != nil {
				return fail(e)
			}
			e = neg.FinishDiscussion(ctx, db, w, neg.DiscussionDecision{Action: "request_change", Speech: "这次最多只能支付3枚。", Topic: "price", Reason: "本次维修预算上限", Disclose: []string{"preferred_price_coins", "max_price_coins"}})
			if e != nil {
				return fail(e)
			}
			w, e = neg.ClaimDiscussion(ctx, db)
			if e != nil {
				return fail(e)
			}
			e = neg.FinishDiscussion(ctx, db, w, neg.DiscussionDecision{Action: "ask_question", Target: "merchant", Goal: neg.GoalDeadline, Question: "便宜的修法需要120分钟，你最晚什么时候要用车？", Speech: "便宜的修法需要120分钟，你最晚什么时候要用车？", Topic: "duration", Reason: "低价修法需要更多时间", Purpose: "确认是否能采用慢修", ReplyToEventID: w.Input.Request.EventID})
			if e != nil {
				return fail(e)
			}
		}
		if c.Kind == "director" {
			w, e := neg.ClaimDiscussion(ctx, db)
			if e != nil {
				return fail(e)
			}
			err = neg.FinishDiscussion(ctx, db, w, neg.DiscussionDecision{Action: "request_change", Speech: "这笔工钱超出了我的预期，想看看有没有其他办法。", Topic: "price", Reason: "希望讨论费用"})
			if err != nil {
				return fail(err)
			}
		}
	}
	return db, nil
}
func snapshot(db *sql.DB) map[string]any {
	out := map[string]any{}
	queries := map[string]string{
		"merchant_coins":  "SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'",
		"worker_coins":    "SELECT quantity FROM npc_inventory WHERE npc_id='blacksmith' AND item_id='coin'",
		"materials":       "SELECT quantity FROM npc_inventory WHERE npc_id='blacksmith' AND item_id='repair_material'",
		"jobs":            "SELECT COUNT(*) FROM repair_jobs",
		"proposals":       "SELECT COUNT(*) FROM repair_proposals",
		"cart":            "SELECT repair_status FROM carts WHERE id='abandoned_cart'",
		"need_revision":   "SELECT revision FROM repair_needs",
		"cargo_site":      "SELECT COALESCE(SUM(quantity_kg),0) FROM cargo_stocks WHERE location_id='abandoned_cart_site'",
		"cargo_warehouse": "SELECT COALESCE(SUM(quantity_kg),0) FROM cargo_stocks WHERE location_id='merchant_warehouse'",
		"cargo_total":     "SELECT COALESCE(SUM(quantity_kg),0) FROM cargo_stocks",
		"carrier_coins":   "SELECT COALESCE(SUM(quantity),0) FROM npc_inventory WHERE npc_id IN ('porter','innkeeper') AND item_id='coin'",
	}
	for key, q := range queries {
		var v any
		if err := db.QueryRow(q).Scan(&v); err != nil {
			out[key] = map[string]any{"error": err.Error()}
		} else {
			out[key] = v
		}
	}
	return out
}
func run(ctx context.Context, c Case, r *Recorder, dir string) map[string]any {
	r.sessionNamespace = dir
	result := map[string]any{"case_id": c.ID, "kind": c.Kind, "error": nil, "first_text_ms": nil}
	if c.Fixture == "coordination_flexible" || c.Fixture == "coordination_tight" {
		result["fixture_setup"] = "scripted price dispute and NPC deadline question; live calls start with payer response; no director in repair dialogue"
	}
	db, err := fixture(filepath.Join(dir, "game.db"), c)
	if err != nil {
		result["error"] = err.Error()
		return result
	}
	defer db.Close()
	result["before"] = snapshot(db)
	defer func() { result["after"] = snapshot(db); result["calls"] = r.Calls; result["tools"] = r.Tools }()
	start := time.Now()
	defer func() { result["elapsed_ms"] = float64(time.Since(start).Microseconds()) / 1000 }()
	if c.Kind == "memory" {
		for key, value := range runMemory(ctx, db, c) {
			result[key] = value
		}
		return result
	}
	if c.Kind == "npc" {
		result["tool_schemas"] = engine.ToolDefinitions["npc"]
		e, x := makeEngine(db, r, "npc")
		if x != nil {
			result["error"] = x.Error()
			return result
		}
		ch, x := actor.GetNPC(ctx, db, "w", c.Actor)
		if x != nil {
			result["error"] = x.Error()
			return result
		}
		pl, x := actor.GetPlayer(ctx, db, "w", "player")
		if x != nil {
			result["error"] = x.Error()
			return result
		}
		facts, x := actor.GetKnownFacts(ctx, db, "w", c.Actor)
		if x != nil {
			result["error"] = x.Error()
			return result
		}
		result["input_context"] = map[string]any{"character": ch, "player": pl, "facts": facts, "input": c.Input, "history": []any{}}
		r.Stage = "npc"
		reply, x := (&npc.Agent{Engine: e}).Reply(ctx, ch, pl, facts, nil, npc.ChatRequest{WorldID: "w", PlayerID: "player", NPCID: c.Actor, RequestID: c.ID, Message: c.Input}, func(s string) error {
			if s != "" && result["first_text_ms"] == nil {
				result["first_text_ms"] = float64(time.Since(start).Microseconds()) / 1000
			}
			return nil
		})
		result["text"] = reply.Text
		if x != nil {
			result["error"] = safeError(x)
		}
		return result
	}
	ne, x := makeEngine(db, r, "negotiation_discussion")
	if x != nil {
		result["error"] = x.Error()
		return result
	}
	de, x := makeEngine(db, r, "director")
	if x != nil {
		result["error"] = x.Error()
		return result
	}
	a := &npc.Agent{Engine: ne}
	d := &director.Service{DB: db, Engine: de, NPCEngine: ne}
	if c.Kind == "followup" {
		runFollowup(ctx, db, c, r, d, result)
		return result
	}
	trace := []map[string]any{}
	for step := 0; step < neg.MaxDiscussionCalls+2; step++ {
		view, x := neg.GetMeetingView(ctx, db, "w", "player", "n")
		if x != nil {
			err = x
			break
		}
		result["view"] = view
		if view.Status != neg.NegotiationStatusDiscussing {
			break
		}
		w, x := neg.ClaimDiscussion(ctx, db)
		if errors.Is(x, sql.ErrNoRows) {
			break
		}
		if x != nil {
			err = x
			break
		}
		r.Stage = w.Input.Kind
		r.EventID = w.EventID
		r.DecisionInput = &w.Input
		row := map[string]any{"event_id": w.EventID, "input": w.Input}
		var dec neg.DiscussionDecision
		callCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		if w.Input.Kind == neg.DiscussionDirector {
			dec, x = d.PlanDiscussion(callCtx, w)
		} else {
			dec, x = a.RespondToDiscussion(callCtx, w)
		}
		cancel()
		row["decision"] = dec
		if x == nil {
			x = neg.FinishDiscussion(ctx, db, w, dec)
		}
		row["committed"] = x == nil
		trace = append(trace, row)
		if x != nil {
			err = x
			break
		}
		if c.Kind == "director" {
			break
		}
	}
	result["trace"] = trace
	if err == nil && c.Kind == "negotiation" {
		view, x := neg.GetMeetingView(ctx, db, "w", "player", "n")
		err = x
		if x == nil && view.Status == neg.NegotiationStatusAgreed {
			_, err = neg.ProcessRepairExecution(ctx, db, "w", "n")
			if err == nil {
				var w world.World
				w, err = world.GetWorld(ctx, db, "w")
				if err == nil {
					_, err = game.AdvanceWorldTime(ctx, db, "w", 3*time.Hour, w.Revision)
				}
			}
		}
	}
	view, x := neg.GetMeetingView(ctx, db, "w", "player", "n")
	if err == nil {
		err = x
	}
	result["view"] = view
	if err != nil {
		result["error"] = safeError(err)
	}
	return result
}
func safeError(err error) string {
	var f *engine.Failure
	if errors.As(err, &f) {
		return f.Error()
	}
	return err.Error()
}
func main() {
	cases := flag.String("cases", "eval/cases.json", "case dataset")
	output := flag.String("output", "", "new JSONL output path")
	repeats := flag.Int("repeats", 1, "repeats per case")
	budget := flag.Int("max-requests", 100, "global provider request cap")
	filter := flag.String("case", "", "optional exact case id")
	flag.Parse()
	if *output == "" || *repeats < 1 || *budget < 1 {
		fmt.Fprintln(os.Stderr, "output, positive repeats and budget required")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*cases)
	if err != nil {
		panic(err)
	}
	var list []Case
	if err = json.Unmarshal(raw, &list); err != nil {
		panic(err)
	}
	prefix, err := config.RepairPrefixFromEnv()
	if err != nil {
		panic(err)
	}
	f, err := os.OpenFile(*output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	// Exercise the experimental endpoint before spending the budget on unrelated cases.
	if prefix != nil && *filter == "" {
		for i, c := range list {
			if c.Kind == "negotiation" {
				copy(list[1:i+1], list[:i])
				list[0] = c
				break
			}
		}
	}
	matched := 0
	for _, c := range list {
		if *filter != "" && c.ID != *filter {
			continue
		}
		matched++
		for i := 0; i < *repeats; i++ {
			fmt.Fprintf(os.Stderr, "eval case=%s repeat=%d remaining_requests=%d\n", c.ID, i+1, *budget)
			dir, err := os.MkdirTemp("", "cybertown-eval-")
			if err != nil {
				panic(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
			r := &Recorder{Model: &engine.LLM{Client: &config.Client}, repairPrefix: prefix, Remaining: budget, Calls: []map[string]any{}, Tools: []map[string]any{}}
			result := run(ctx, c, r, dir)
			cancel()
			result["repeat"] = i + 1
			result["mode"] = "live"
			result["memory_mode"] = "disabled_isolated_fixture"
			if err = enc.Encode(result); err != nil {
				panic(err)
			}
			if err = f.Sync(); err != nil {
				panic(err)
			}
			// Only the directory returned by MkdirTemp is removed; never a supplied path.
			if err = os.RemoveAll(dir); err != nil {
				panic(err)
			}
			if r.prefixRejected != 0 {
				fmt.Fprintf(os.Stderr, "evaluation stopped: Ark prefix creation returned HTTP %d; remaining cases skipped\n", r.prefixRejected)
				os.Exit(1)
			}
		}
	}
	if matched == 0 {
		fmt.Fprintln(os.Stderr, "no matching cases")
		os.Exit(2)
	}
}
