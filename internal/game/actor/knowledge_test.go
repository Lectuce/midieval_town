package actor

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"cybertown/internal/game/storage"
)

func TestGetKnownFactsIncludesScopedTransportKnowledge(t *testing.T) {
	ctx := context.Background()
	db, err := storage.OpenDatabase(ctx, filepath.Join(t.TempDir(), "game.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, err = db.Exec(`
		INSERT INTO worlds VALUES('w','1348-05-01T08:00:00Z',1);
		INSERT INTO scenes VALUES('w','town','Town');
		INSERT INTO players VALUES('w','player','Henry','town','active',0,0,0,1);
		INSERT INTO npcs VALUES
			('w','merchant','马丁','merchant','p','b','town','idle',0,0,0,1),
			('w','blacksmith','罗兰','blacksmith','p','b','town','idle',0,0,0,1),
			('w','porter','奥托','porter','p','b','town','idle',0,0,0,1),
			('w','innkeeper','玛莎','innkeeper','p','b','town','serving_guests',0,0,0,1);
		INSERT INTO carts VALUES('w','abandoned_cart','town',0,0,0,'damaged',100,1);
		INSERT INTO repair_proposals(world_id,id,cart_id,payer_npc_id,worker_npc_id,price_coins,material_count,duration_minutes,worker_confirmed,revision,method_id,method_revision,need_revision)
		VALUES('w','p','abandoned_cart','merchant','blacksmith',5,3,60,1,1,'replace_parts',1,1);
		INSERT INTO negotiations(world_id,id,player_id,cart_id,request_id,initial_proposal_id,initial_proposal_revision,current_proposal_id,current_proposal_revision,status)
		VALUES('w','n','player','abandoned_cart','r','p',1,'p',1,'blocked');
		INSERT INTO transport_capabilities VALUES('w','porter',40,30,2,1),('w','innkeeper',20,30,1,1);
		INSERT INTO transport_followups(world_id,meeting_id,phase,candidate,rejected_json,offer_json,messages_json)
		VALUES('w','n','payer','innkeeper','["porter"]','{"npc":"innkeeper","name":"玛莎","quantity_kg":100,"batches":5,"total_fee":5,"total_minutes":150}','[]');
	`)
	if err != nil {
		t.Fatal(err)
	}

	porterFacts, err := GetKnownFacts(ctx, db, "w", "porter")
	if err != nil {
		t.Fatal(err)
	}
	var porterText strings.Builder
	for _, f := range porterFacts {
		porterText.WriteString(f.Content)
	}
	if !strings.Contains(porterText.String(), "每批40千克") || !strings.Contains(porterText.String(), "回绝") || strings.Contains(porterText.String(), "玛莎") {
		t.Fatalf("porter facts incorrect or leaked innkeeper: %q", porterText.String())
	}

	innFacts, err := GetKnownFacts(ctx, db, "w", "innkeeper")
	if err != nil {
		t.Fatal(err)
	}
	var innText strings.Builder
	for _, f := range innFacts {
		innText.WriteString(f.Content)
	}
	if !strings.Contains(innText.String(), "等马丁确认付款") || strings.Contains(innText.String(), "奥托") {
		t.Fatalf("innkeeper facts incorrect or leaked porter: %q", innText.String())
	}

	merchantFacts, err := GetKnownFacts(ctx, db, "w", "merchant")
	if err != nil {
		t.Fatal(err)
	}
	var merchantText strings.Builder
	for _, f := range merchantFacts {
		merchantText.WriteString(f.Content)
	}
	if !strings.Contains(merchantText.String(), "玛莎") || !strings.Contains(merchantText.String(), "总运费5枚") {
		t.Fatalf("merchant facts missing pending transport offer: %q", merchantText.String())
	}
}
