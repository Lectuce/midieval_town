package repair

import (
	"context"
	"cybertown/internal/game/storage"
	"fmt"
)

func GetRepairProposal(
	ctx context.Context,
	db storage.DBTX,
	worldID string,
	proposalID string,
) (RepairProposal, error) {
	if worldID == "" || proposalID == "" {
		return RepairProposal{}, fmt.Errorf(
			"world id and proposal id are required",
		)
	}

	var proposal RepairProposal

	err := db.QueryRowContext(ctx, `
		SELECT
			world_id, id, cart_id,
			payer_npc_id, worker_npc_id,
			COALESCE(method_id, ''), COALESCE(method_revision, 0),
			COALESCE(need_revision, 0),
			price_coins, material_count, duration_minutes,
			payer_confirmed, worker_confirmed,
			payer_execution_authorized, worker_execution_authorized,
			status, COALESCE(repair_job_id, ''), revision
		FROM repair_proposals
		WHERE world_id = ? AND id = ?
	`, worldID, proposalID).Scan(
		&proposal.WorldID,
		&proposal.ID,
		&proposal.CartID,
		&proposal.PayerNPCID,
		&proposal.WorkerNPCID,
		&proposal.MethodID,
		&proposal.MethodRevision,
		&proposal.NeedRevision,
		&proposal.PriceCoins,
		&proposal.MaterialCount,
		&proposal.DurationMinutes,
		&proposal.PayerConfirmed,
		&proposal.WorkerConfirmed,
		&proposal.PayerExecutionAuthorized,
		&proposal.WorkerExecutionAuthorized,
		&proposal.Status,
		&proposal.RepairJobID,
		&proposal.Revision,
	)
	if err != nil {
		return RepairProposal{}, fmt.Errorf(
			"get repair proposal %q: %w",
			proposalID,
			err,
		)
	}

	return proposal, nil
}
