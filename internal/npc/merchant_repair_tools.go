package npc

import (
	"bytes"
	"context"
	"cybertown/internal/agent/engine"
	"cybertown/internal/game/inventory"
	"cybertown/internal/game/repair"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
)

func getReceivedRepairProposals(
	ctx context.Context,
	db *sql.DB,
	scope engine.Scope,
	input map[string]any,
) (string, error) {
	if scope.AgentKind != "npc" || scope.AgentID != "merchant" {
		return "", fmt.Errorf("only the merchant can use this tool")
	}

	proposals, err := repair.GetReceivedRepairProposals(
		ctx, db, scope.WorldID, scope.AgentID,
	)
	if err != nil {
		return "", err
	}

	items, err := inventory.GetNPCInventory(
		ctx, db, scope.WorldID, scope.AgentID,
	)
	if err != nil {
		return "", err
	}

	var coins int64
	for _, item := range items {
		if item.ItemID == "coin" {
			coins = item.Quantity
			break
		}
	}

	// 同一次查询返回本人资金，减少额外模型轮次。
	// 不提供铁匠或玩家的库存。
	need, err := repair.GetRepairNeed(ctx, db, scope.WorldID, "abandoned_cart", scope.AgentID)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(struct {
		OwnNeed   repair.RepairNeed       `json:"own_repair_need"`
		Source    string                  `json:"source"`
		OwnCoins  int64                   `json:"own_coins"`
		Proposals []repair.RepairProposal `json:"proposals"`
	}{
		OwnNeed:   need,
		Source:    "经玩家转交或当面出示并已记录送达的报价",
		OwnCoins:  coins,
		Proposals: proposals,
	})
	if err != nil {
		return "", err
	}

	return string(raw), nil
}

func acceptRepairProposal(
	ctx context.Context,
	db *sql.DB,
	scope engine.Scope,
	input map[string]any,
) (string, error) {
	if scope.AgentKind != "npc" || scope.AgentID != "merchant" {
		return "", fmt.Errorf("only the merchant can accept payment terms")
	}

	var args struct {
		ProposalID       string `json:"proposal_id"`
		ExpectedRevision int64  `json:"expected_revision"`
	}

	raw, err := json.Marshal(input)
	if err != nil {
		return "", err
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&args); err != nil {
		return "", fmt.Errorf("invalid repair acceptance input: %w", err)
	}
	if args.ProposalID == "" || args.ExpectedRevision < 1 {
		return "", fmt.Errorf("proposal id and revision are required")
	}

	proposal, err := repair.ConfirmRepairProposal(
		ctx,
		db,
		scope.WorldID,
		args.ProposalID,
		scope.AgentID, // 身份来自服务端，不来自模型参数。
		args.ExpectedRevision,
	)
	if err != nil {
		return "", err
	}

	log.Printf(
		"NPC repair acceptance turn=%s npc=%s proposal=%s "+
			"payer_confirmed=%t worker_confirmed=%t status=%s",
		scope.TurnID,
		scope.AgentID,
		proposal.ID,
		proposal.PayerConfirmed,
		proposal.WorkerConfirmed,
		proposal.Status,
	)

	raw, err = json.Marshal(proposal)
	if err != nil {
		return "", err
	}

	return string(raw), nil
}

func respondToRepairProposal(
	ctx context.Context,
	db *sql.DB,
	scope engine.Scope,
	input map[string]any,
) (string, error) {
	if scope.AgentKind != "npc" || scope.AgentID != "merchant" {
		return "", fmt.Errorf("only the merchant can use this tool")
	}

	var args struct {
		ProposalID       string `json:"proposal_id"`
		ExpectedRevision int64  `json:"expected_revision"`
		Decision         string `json:"decision"`
		Reason           string `json:"reason"`
	}

	raw, err := json.Marshal(input)
	if err != nil {
		return "", err
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&args); err != nil {
		return "", err
	}

	event, err := repair.RecordRepairResponse(
		ctx,
		db,
		scope.WorldID,
		scope.PlayerID,
		scope.AgentID,
		scope.TurnID,
		args.ProposalID,
		args.ExpectedRevision,
		args.Decision,
		args.Reason,
	)
	if err != nil {
		return "", err
	}

	log.Printf(
		"NPC repair response turn=%s event=%s decision=%s status=%s",
		scope.TurnID,
		event.ID,
		event.Decision,
		event.Status,
	)

	raw, err = json.Marshal(event)
	if err != nil {
		return "", err
	}

	return string(raw), nil
}
