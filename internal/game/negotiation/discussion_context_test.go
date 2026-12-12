package negotiation

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"cybertown/internal/game/repair"
	"cybertown/internal/game/storage"
)

func TestCounterOptionsUseOnlyCurrentPublishedRepairLimits(t *testing.T) {
	methods := repair.RepairMethods()
	in := DiscussionInput{ActorID: "blacksmith", Kind: DiscussionCounter, GameTime: "1348-05-01T08:00:00Z",
		Self: &DiscussionSelf{Materials: 3}, AvailableMethods: methods,
		Proposal: repair.RepairProposal{CartID: "cart", PayerNPCID: "merchant", NeedRevision: 2, MethodID: methods[0].ID, MethodRevision: 1, MaterialCount: 3, DurationMinutes: 60, PriceCoins: 5}}
	limit := func(field, value string, revision int64) DisclosedCondition {
		return DisclosedCondition{OwnerID: "merchant", SourceID: "repair_need/cart/merchant", Revision: revision, Field: field, Value: json.RawMessage(value)}
	}
	in.History = []DiscussionLine{
		{Actor: "merchant", SourceKind: "npc", Conditions: []DisclosedCondition{limit("max_price_coins", "1", 1), limit("transport_max_price_coins", "1", 2), limit("max_price_coins", "5", 2), limit("deadline", `{"kind":"hard","needed_by":"1348-05-01T09:00:00Z"}`, 2)}},
		{Actor: "player", SourceKind: "player", Conditions: []DisclosedCondition{limit("max_price_coins", "0", 2)}},
	}
	if got := in.CounterOptions(); !reflect.DeepEqual(got, []CounterOption{{Method: methods[0].ID, Prices: []int64{4}}}) {
		t.Fatalf("boundary-time option and new price: %+v", got)
	}
	in.Self.Materials = 2
	if got := in.CounterOptions(); len(got) != 0 {
		t.Fatalf("inventory and deadline leave no valid quote: %+v", got)
	}
	in.History = nil
	if got := in.CounterOptions(); !reflect.DeepEqual(got, []CounterOption{{Method: methods[1].ID, Prices: []int64{3, 4, 5, 6}}}) {
		t.Fatalf("unknown payer limits: %+v", got)
	}
}

func TestDisclosureAuthority(t *testing.T) {
	input := DiscussionInput{ActorID: "merchant", Self: &DiscussionSelf{
		RepairNeed: &repair.RepairNeed{CartID: "cart", PayerNPCID: "merchant", Purpose: "恢复运输", MaxPriceCoins: 10, Revision: 3},
	}}
	got, err := resolveDisclosures(input, []string{"purpose"})
	if err != nil || len(got) != 1 || got[0].Revision != 3 || string(got[0].Value) != "\"恢复运输\"" {
		t.Fatalf("invalid authoritative disclosure: %+v %v", got, err)
	}
	for _, fields := range [][]string{{"coins"}, {"method:replace_parts"}, {"purpose", "purpose"}} {
		if _, err := resolveDisclosures(input, fields); err == nil {
			t.Fatalf("accepted unauthorized disclosure %v", fields)
		}
	}
	input.ActorID = "blacksmith"
	if _, err := resolveDisclosures(input, []string{"max_price_coins"}); err == nil {
		t.Fatal("worker disclosed payer budget")
	}
}

func TestDiscussionPrivateContextAndRequestPersistence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "game.db")
	db, err := storage.OpenDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	if err := InitDiscussion(ctx, db); err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `
	INSERT INTO worlds VALUES ('w','1348-05-01T08:00:00Z',1);
	INSERT INTO scenes VALUES ('w','town','Town');
	INSERT INTO players VALUES ('w','player','Henry','town','active',0,0,0,1);
	INSERT INTO npcs VALUES ('w','merchant','Martin','merchant','p','b','town','attending_meeting',0,0,0,1);
	INSERT INTO npcs VALUES ('w','blacksmith','Roland','blacksmith','p','b','town','attending_meeting',0,0,0,1);
	INSERT INTO carts VALUES ('w','abandoned_cart','town',0,0,0,'damaged',100,1);
	INSERT INTO repair_needs VALUES ('w','abandoned_cart','merchant','运输铁矿',NULL,'none',5,10,'cost','initial',1);
	INSERT INTO repair_proposals (world_id,id,cart_id,payer_npc_id,worker_npc_id,price_coins,material_count,duration_minutes)
	VALUES ('w','p','abandoned_cart','merchant','blacksmith',5,3,60);
	INSERT INTO negotiations (world_id,id,player_id,cart_id,request_id,initial_proposal_id,initial_proposal_revision,current_proposal_id,current_proposal_revision,status)
	VALUES ('w','n','player','abandoned_cart','r','p',1,'p',1,'discussing');
	INSERT INTO negotiation_participants VALUES ('w','n','merchant','accepted','arrived'),('w','n','blacksmith','accepted','arrived');
	`)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	m, err := discussionSelfTx(ctx, tx, "w", "merchant")
	if err != nil {
		t.Fatal(err)
	}
	b, err := discussionSelfTx(ctx, tx, "w", "blacksmith")
	if err != nil {
		t.Fatal(err)
	}
	if m.RepairNeed == nil || b.RepairNeed != nil {
		t.Fatal("private need not isolated")
	}
	n := Negotiation{WorldID: "w", ID: "n", PlayerID: "player", CurrentProposalID: "p", CurrentProposalRevision: 1, Revision: 1}
	if err := insertDiscussionEventTx(ctx, tx, n, "source", "merchant", "", "proposal_response", "", "工钱贵了", "done", "speech", "price", true, discussionPayload{}); err != nil {
		t.Fatal(err)
	}
	req := &DiscussionRequest{EventID: "question", SourceEventID: "source", Target: "merchant", Question: "什么时候用车？", Purpose: "了解时间余地"}
	if err := insertDiscussionEventTx(ctx, tx, n, "question", "game_service", "merchant", "proposal_response", "source", req.Question, "done", "arrangement", "duration", true, discussionPayload{Request: req}); err != nil {
		t.Fatal(err)
	}
	if err := queueDiscussionTx(ctx, tx, n, "question", "merchant", DiscussionClarify, "duration"); err != nil {
		t.Fatal(err)
	}
	if _, err := loadDiscussionRequestTx(ctx, tx, n, "question", "blacksmith"); err == nil {
		t.Fatal("wrong recipient accepted")
	}
	if err := insertDiscussionEventTx(ctx, tx, n, "private", "town-director", "", "director_plan", "source", "", "done", "plan", "price", false, discussionPayload{Decision: &DiscussionDecision{Reason: "private-plan"}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = storage.OpenDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var raw string
	if err := tx.QueryRowContext(ctx, "SELECT payload_json FROM negotiation_discussion_data WHERE event_id=?", discussionID("question", "work")).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var payload discussionPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Request == nil || *payload.Request != *req {
		t.Fatalf("request lost on restart: %s", raw)
	}
	lines, err := discussionHistoryTx(ctx, tx, "w", "n", "blacksmith")
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(lines)
	if len(lines) != 2 || strings.Contains(string(encoded), "private-plan") || strings.Contains(string(encoded), "max_price_coins") {
		t.Fatalf("private information leaked: %s", encoded)
	}
}
