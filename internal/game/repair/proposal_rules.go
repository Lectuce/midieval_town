package repair

import (
	"context"
	"fmt"
	"time"

	constError "cybertown/internal/game/const_error"
	"cybertown/internal/game/storage"
)

// ValidateRepairProposalMethod validates facts owned by the repair worker.
// It deliberately does not compare the price with the payer's private need.
func ValidateRepairProposalMethod(p RepairProposal) (RepairMethod, error) {
	if p.MethodID == "" || p.MethodRevision < 1 || p.NeedRevision < 1 {
		return RepairMethod{}, constError.ErrRepairProposalLegacy
	}

	method, err := GetRepairMethod(p.MethodID)
	if err != nil {
		return RepairMethod{}, err
	}
	if p.MethodRevision != method.Revision {
		return RepairMethod{}, constError.ErrRepairMethodRevisionConflict
	}
	if p.WorkerNPCID != method.WorkerNPCID || p.PayerNPCID == p.WorkerNPCID {
		return RepairMethod{}, fmt.Errorf("repair proposal participants do not match method")
	}
	if err := ValidateRepairMethodTerms(
		p.MethodID,
		p.MethodRevision,
		p.PriceCoins,
		p.MaterialCount,
		p.DurationMinutes,
	); err != nil {
		return RepairMethod{}, err
	}
	return method, nil
}

func validateRepairProposalNeed(
	ctx context.Context,
	q storage.DBTX,
	p RepairProposal,
) (RepairNeed, error) {
	need, err := validateRepairNeedRevision(ctx, q, p)
	if err != nil {
		return RepairNeed{}, err
	}
	if p.PriceCoins > need.MaxPriceCoins {
		return RepairNeed{}, constError.ErrRepairNeedRejected
	}

	if need.DeadlineKind == DeadlineHard {
		var rawGameTime string
		if err := q.QueryRowContext(ctx, `
			SELECT game_time FROM worlds WHERE id = ?
		`, p.WorldID).Scan(&rawGameTime); err != nil {
			return RepairNeed{}, fmt.Errorf("load repair game time: %w", err)
		}
		startedAt, err := time.Parse(time.RFC3339Nano, rawGameTime)
		if err != nil {
			return RepairNeed{}, fmt.Errorf("parse repair game time: %w", err)
		}
		finishAt, err := RepairMethodFinishAt(p.MethodID, startedAt.UTC())
		if err != nil {
			return RepairNeed{}, err
		}
		if need.NeededBy == nil || finishAt.After(need.NeededBy.UTC()) {
			return RepairNeed{}, constError.ErrRepairNeedRejected
		}
	}
	return need, nil
}

func validateRepairNeedRevision(
	ctx context.Context,
	q storage.DBTX,
	p RepairProposal,
) (RepairNeed, error) {
	need, err := GetRepairNeed(
		ctx, q, p.WorldID, p.CartID, p.PayerNPCID,
	)
	if err != nil {
		return RepairNeed{}, err
	}
	if p.NeedRevision != need.Revision {
		return RepairNeed{}, constError.ErrRepairNeedRevisionConflict
	}
	return need, nil
}

// ValidateRepairProposalBinding is the shared precondition for negotiation.
// It checks the worker-owned method and the opaque need version, but not the
// payer's private budget or deadline.
func ValidateRepairProposalBinding(
	ctx context.Context,
	q storage.DBTX,
	p RepairProposal,
) error {
	if _, err := ValidateRepairProposalMethod(p); err != nil {
		return err
	}
	_, err := validateRepairNeedRevision(ctx, q, p)
	return err
}

func getNPCItemQuantity(
	ctx context.Context,
	q storage.DBTX,
	worldID, npcID, itemID string,
) (int64, error) {
	var quantity int64
	err := q.QueryRowContext(ctx, `
		SELECT COALESCE((
			SELECT quantity FROM npc_inventory
			WHERE world_id = ? AND npc_id = ? AND item_id = ?
		), 0)
	`, worldID, npcID, itemID).Scan(&quantity)
	return quantity, err
}

func validateRepairWorkerResources(
	ctx context.Context,
	q storage.DBTX,
	p RepairProposal,
) error {
	quantity, err := getNPCItemQuantity(
		ctx, q, p.WorldID, p.WorkerNPCID, "repair_material",
	)
	if err != nil {
		return err
	}
	if quantity < p.MaterialCount {
		return constError.ErrInsufficientQuantity
	}
	return nil
}

func validateRepairPayerResources(
	ctx context.Context,
	q storage.DBTX,
	p RepairProposal,
) error {
	quantity, err := getNPCItemQuantity(
		ctx, q, p.WorldID, p.PayerNPCID, "coin",
	)
	if err != nil {
		return err
	}
	if quantity < p.PriceCoins {
		return constError.ErrInsufficientQuantity
	}
	return nil
}
