package director

import (
	"context"
	"encoding/json"
	"testing"

	"cybertown/internal/agent/engine"
	"cybertown/internal/game/transport"
	"github.com/anthropics/anthropic-sdk-go"
)

type followupRetryModel struct {
	calls int
}

func (m *followupRetryModel) Generate(_ context.Context, _ anthropic.MessageNewParams) (*anthropic.Message, error) {
	m.calls++
	text := `{"action":"contact","candidate":"奥托","reason":"首次误填中文名"}`
	if m.calls > 1 {
		text = `{"action":"contact","candidate":"porter","reason":"使用允许的英文候选ID"}`
	}
	raw, _ := json.Marshal(map[string]any{
		"id": "test", "type": "message", "role": "assistant", "stop_reason": "end_turn",
		"content": []map[string]string{{"type": "text", "text": text}},
	})
	var msg anthropic.Message
	err := json.Unmarshal(raw, &msg)
	return &msg, err
}

func TestDecodeFollowupRejectsDisplayNamesAndRelaySpeech(t *testing.T) {
	options := []transport.TransportOffer{{NPC: "porter", Name: "奥托"}, {NPC: "innkeeper", Name: "玛莎"}}
	for _, bad := range []string{
		`{"action":"contact","candidate":"奥托","reason":"选择奥托"}`,
		`{"action":"contact","candidate":"porter_奥托","reason":"选择奥托"}`,
		`{"action":"contact","candidate":"porter","speech":"奥托你好，请帮忙运矿","reason":"选择奥托"}`,
		`{"action":"stop","candidate":"porter","reason":"停止"}`,
	} {
		if _, err := decodeFollowup(bad, "director", options); err == nil {
			t.Fatalf("expected invalid director output to be rejected: %s", bad)
		}
	}
	d, err := decodeFollowup(`{"action":"contact","candidate":"porter","reason":"费用与耗时满足条件"}`, "director", options)
	if err != nil || d.Candidate != "porter" || d.Speech != "" {
		t.Fatalf("unexpected valid decode result: %+v err=%v", d, err)
	}
}

func TestRespondToFollowupRetriesInvalidCandidateInValidateText(t *testing.T) {
	t.Setenv("MODEL", "test-model")
	m := &followupRetryModel{}
	e, err := engine.New(m, engine.Config{Model: "test-model", FallbackModel: "backup-model", MaxTokens: 256, MaxRounds: 1, MaxModelRetries: 1},
		map[string][]anthropic.ToolUnionParam{"director": {}},
		map[string]map[string]engine.ToolHandler{"director": {}})
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{Engine: e}
	d, err := s.RespondToFollowup(context.Background(), transport.FollowupWork{
		State:             transport.Followup{World: "w", Meeting: "n", Phase: "director", Revision: 1},
		Actor:             "town-director",
		Options:           []transport.TransportOffer{{NPC: "porter", Name: "奥托"}},
		AllowedCandidates: []string{"porter"},
	})
	if err != nil {
		t.Fatalf("expected retry after ValidateText rejection to succeed: %v", err)
	}
	if d.Candidate != "porter" || m.calls != 2 {
		t.Fatalf("expected candidate=porter after 2 calls, got %+v calls=%d", d, m.calls)
	}
}
