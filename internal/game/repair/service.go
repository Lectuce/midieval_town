package repair

import (
	"context"
	constError "cybertown/internal/game/const_error"
	"cybertown/internal/game/inventory"
	"cybertown/internal/game/transport"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var ErrRepairExecutionUnauthorized = errors.New("双方尚未授权按这份报价执行维修")
var ErrRepairActorBusy = errors.New("维修参与者正在进行其他行动")

func StartCartRepair(
	ctx context.Context,
	db *sql.DB,
	worldID string,
	proposalID string,
	expectedRevision int64,
) (RepairJob, error) {
	if worldID == "" || proposalID == "" {
		return RepairJob{}, fmt.Errorf(
			"world id and proposal id are required",
		)
	}
	if expectedRevision < 1 {
		return RepairJob{}, fmt.Errorf(
			"expected revision must be positive",
		)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return RepairJob{}, fmt.Errorf(
			"begin cart repair: %w", err,
		)
	}
	defer tx.Rollback()
	job, err := StartCartRepairTx(ctx, tx, worldID, proposalID, expectedRevision)
	if err != nil {
		return RepairJob{}, err
	}
	if err := tx.Commit(); err != nil {
		return RepairJob{}, fmt.Errorf("commit cart repair: %w", err)
	}
	return job, nil
}

// The caller owns the transaction. Execution receipt and resource mutations can
// therefore commit together; callers must roll back on any error.
func StartCartRepairTx(ctx context.Context, tx *sql.Tx, worldID, proposalID string, expectedRevision int64) (RepairJob, error) {
	if worldID == "" || proposalID == "" || expectedRevision < 1 {
		return RepairJob{}, fmt.Errorf("invalid repair execution request")
	}

	// 1. 在事务中读取提议，包括修法和需求版本快照。
	proposal, err := GetRepairProposal(ctx, tx, worldID, proposalID)
	if err != nil {
		return RepairJob{}, fmt.Errorf(
			"load repair proposal: %w", err,
		)
	}

	// 2. 已执行的提议直接返回原维修记录。
	// 放在版本检查之前：第一次成功后提议版本会变化，
	// 重试仍应返回原结果，而不是再次扣款。
	if proposal.Status == RepairProposalStatusExecuted {
		var job RepairJob
		var startedAt, finishAt string

		err = tx.QueryRowContext(ctx, `
			SELECT
				world_id, id, cart_id, worker_npc_id,
				status, started_at, finish_at, revision
			FROM repair_jobs
			WHERE world_id = ? AND id = ?
		`, worldID, proposal.RepairJobID).Scan(
			&job.WorldID,
			&job.ID,
			&job.CartID,
			&job.WorkerNPCID,
			&job.Status,
			&startedAt,
			&finishAt,
			&job.Revision,
		)
		if err != nil {
			return RepairJob{}, fmt.Errorf(
				"load existing repair job: %w", err,
			)
		}

		job.StartedAt, err = time.Parse(
			time.RFC3339Nano, startedAt,
		)
		if err != nil {
			return RepairJob{}, fmt.Errorf(
				"parse existing repair start time: %w", err,
			)
		}

		job.FinishAt, err = time.Parse(
			time.RFC3339Nano, finishAt,
		)
		if err != nil {
			return RepairJob{}, fmt.Errorf(
				"parse existing repair finish time: %w", err,
			)
		}

		return job, nil
	}

	err = CheckRepairNegotiation(
		ctx, tx, worldID, proposal.CartID, "",
	)
	if err != nil {
		return RepairJob{}, err
	}

	// 3. 检查版本、确认状态和条款。
	if proposal.Revision != expectedRevision {
		return RepairJob{}, fmt.Errorf(
			"%w: expected %d, current %d",
			constError.ErrRepairProposalRevisionConflict,
			expectedRevision,
			proposal.Revision,
		)
	}

	if proposal.Status != RepairProposalStatusConfirmed ||
		!proposal.PayerConfirmed ||
		!proposal.WorkerConfirmed {
		return RepairJob{}, fmt.Errorf(
			"repair proposal is not confirmed by both participants",
		)
	}
	if !proposal.PayerExecutionAuthorized || !proposal.WorkerExecutionAuthorized {
		return RepairJob{}, ErrRepairExecutionUnauthorized
	}
	// Meeting completion releases its own activity first. Never overwrite another
	// action (including a newer meeting) merely because the quote was confirmed.
	var available int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM npcs
		WHERE world_id=? AND id IN (?,?) AND current_activity='idle'`,
		worldID, proposal.PayerNPCID, proposal.WorkerNPCID).Scan(&available); err != nil {
		return RepairJob{}, err
	}
	if available != 2 {
		return RepairJob{}, ErrRepairActorBusy
	}

	if _, err := ValidateRepairProposalMethod(proposal); err != nil {
		return RepairJob{}, err
	}
	if _, err := validateRepairProposalNeed(ctx, tx, proposal); err != nil {
		return RepairJob{}, err
	}
	if err := validateRepairWorkerResources(ctx, tx, proposal); err != nil {
		return RepairJob{}, err
	}
	if err := validateRepairPayerResources(ctx, tx, proposal); err != nil {
		return RepairJob{}, err
	}

	// 4. 当前规则：只有铁匠可以执行维修。
	var workerRole string

	err = tx.QueryRowContext(ctx, `
		SELECT role
		FROM npcs
		WHERE world_id = ? AND id = ?
	`, worldID, proposal.WorkerNPCID).Scan(&workerRole)
	if err != nil {
		return RepairJob{}, fmt.Errorf(
			"load repair worker: %w", err,
		)
	}

	if workerRole != "blacksmith" {
		return RepairJob{}, fmt.Errorf(
			"NPC %q cannot repair carts",
			proposal.WorkerNPCID,
		)
	}

	// 检查货车或维修者是否已有正在执行的维修。
	var busy bool

	err = tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM repair_jobs
			WHERE world_id = ?
				AND status = ?
				AND (cart_id = ? OR worker_npc_id = ?)
		)
	`,
		worldID,
		RepairJobStatusRunning,
		proposal.CartID,
		proposal.WorkerNPCID,
	).Scan(&busy)
	if err != nil {
		return RepairJob{}, fmt.Errorf(
			"check repair availability: %w", err,
		)
	}

	if busy {
		return RepairJob{}, fmt.Errorf(
			"cart or worker already has a running repair",
		)
	}

	// 5. 使用世界的游戏时间，不使用现实时间 time.Now()。
	var rawGameTime string

	err = tx.QueryRowContext(ctx, `
		SELECT game_time
		FROM worlds
		WHERE id = ?
	`, worldID).Scan(&rawGameTime)
	if err != nil {
		return RepairJob{}, fmt.Errorf(
			"load repair game time: %w", err,
		)
	}

	startedAt, err := time.Parse(
		time.RFC3339Nano, rawGameTime,
	)
	if err != nil {
		return RepairJob{}, fmt.Errorf(
			"parse repair game time: %w", err,
		)
	}

	startedAt = startedAt.UTC()
	finishAt, err := RepairMethodFinishAt(proposal.MethodID, startedAt)
	if err != nil {
		return RepairJob{}, err
	}

	job := RepairJob{
		WorldID:     worldID,
		ID:          "repair-" + proposal.ID,
		CartID:      proposal.CartID,
		WorkerNPCID: proposal.WorkerNPCID,
		Status:      RepairJobStatusRunning,
		StartedAt:   startedAt,
		FinishAt:    finishAt,
		Revision:    1,
	}

	// 6. 货车必须仍然损坏。
	// 此修改还未提交；后续任何失败都会一起回滚。
	result, err := tx.ExecContext(ctx, `
		UPDATE carts
		SET repair_status = ?,
			revision = revision + 1
		WHERE world_id = ?
			AND id = ?
			AND repair_status = ?
	`,
		transport.CartStatusRepairing,
		worldID,
		proposal.CartID,
		transport.CartStatusDamaged,
	)
	if err != nil {
		return RepairJob{}, fmt.Errorf(
			"set cart repairing: %w", err,
		)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return RepairJob{}, fmt.Errorf(
			"read cart repair update result: %w", err,
		)
	}
	if affected != 1 {
		return RepairJob{}, fmt.Errorf(
			"cart is missing or is not damaged",
		)
	}

	// 7. 消耗维修者提供的材料。
	err = inventory.ConsumeNPCItemTx(
		ctx,
		tx,
		worldID,
		proposal.WorkerNPCID,
		"repair_material",
		proposal.MaterialCount,
	)
	if err != nil {
		return RepairJob{}, fmt.Errorf(
			"consume repair materials: %w", err,
		)
	}

	// 8. 约定费用大于零时，完成付款和收款。
	if proposal.PriceCoins > 0 {
		err = inventory.TransferNPCItemTx(
			ctx,
			tx,
			worldID,
			proposal.PayerNPCID,
			proposal.WorkerNPCID,
			"coin",
			proposal.PriceCoins,
		)
		if err != nil {
			return RepairJob{}, fmt.Errorf(
				"transfer repair payment: %w", err,
			)
		}
	}

	// 9. 创建实际维修记录。
	_, err = tx.ExecContext(ctx, `
		INSERT INTO repair_jobs (
			world_id, id, cart_id, worker_npc_id,
			status, started_at, finish_at, revision
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`,
		job.WorldID,
		job.ID,
		job.CartID,
		job.WorkerNPCID,
		job.Status,
		job.StartedAt.Format(time.RFC3339Nano),
		job.FinishAt.Format(time.RFC3339Nano),
		job.Revision,
	)
	if err != nil {
		return RepairJob{}, fmt.Errorf(
			"create repair job: %w", err,
		)
	}

	// 10. 标记提议已经执行，并关联维修记录。
	result, err = tx.ExecContext(ctx, `
		UPDATE repair_proposals
		SET status = ?,
			repair_job_id = ?,
			revision = revision + 1
		WHERE world_id = ?
			AND id = ?
			AND revision = ?
			AND status = ?
			AND payer_confirmed = 1
			AND worker_confirmed = 1
	`,
		RepairProposalStatusExecuted,
		job.ID,
		worldID,
		proposalID,
		expectedRevision,
		RepairProposalStatusConfirmed,
	)
	if err != nil {
		return RepairJob{}, fmt.Errorf(
			"mark repair proposal executed: %w", err,
		)
	}

	affected, err = result.RowsAffected()
	if err != nil {
		return RepairJob{}, fmt.Errorf(
			"read proposal execution result: %w", err,
		)
	}
	if affected != 1 {
		return RepairJob{}, constError.ErrRepairProposalRevisionConflict
	}
	result, err = tx.ExecContext(ctx, `UPDATE npcs SET current_activity=?, revision=revision+1
		WHERE world_id=? AND id=? AND current_activity='idle'`,
		"repairing:"+job.ID, worldID, proposal.WorkerNPCID)
	if err != nil {
		return RepairJob{}, err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return RepairJob{}, ErrRepairActorBusy
	}

	// 11. 更新世界版本。
	_, err = tx.ExecContext(ctx, `
		UPDATE worlds
		SET revision = revision + 1
		WHERE id = ?
	`, worldID)
	if err != nil {
		return RepairJob{}, fmt.Errorf(
			"update repair world revision: %w", err,
		)
	}

	return job, nil
}
