package negotiation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"

	constError "cybertown/internal/game/const_error"
	"cybertown/internal/game/repair"
)

type RepairExecutionView struct {
	Status     string `json:"status"`
	Message    string `json:"message"`
	ProposalID string `json:"proposal_id"`
	JobID      string `json:"job_id,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishAt   string `json:"finish_at,omitempty"`
	CartStatus string `json:"cart_status,omitempty"`
	Attempts   int    `json:"attempts"`
}

func enqueueRepairExecutionTx(ctx context.Context, tx *sql.Tx, n Negotiation) error {
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO negotiation_repair_executions
		(world_id,negotiation_id,proposal_id,proposal_revision)
		SELECT world_id,id,current_proposal_id,current_proposal_revision FROM negotiations
		WHERE world_id=? AND id=? AND status='agreed'`, n.WorldID, n.ID)
	return err
}

// Old agreed rows are audited once, not silently granted new authorization.
func RecoverRepairExecutions(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO negotiation_repair_executions
		(world_id,negotiation_id,proposal_id,proposal_revision)
		SELECT world_id,id,current_proposal_id,current_proposal_revision FROM negotiations WHERE status='agreed'`)
	return err
}

type PendingRepairExecution struct{ WorldID, NegotiationID string }

func ListPendingRepairExecutions(ctx context.Context, db *sql.DB) ([]PendingRepairExecution, error) {
	rows, err := db.QueryContext(ctx, `SELECT world_id,negotiation_id FROM negotiation_repair_executions
		WHERE status IN ('pending','repairing') ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []PendingRepairExecution
	for rows.Next() {
		var r PendingRepairExecution
		if err := rows.Scan(&r.WorldID, &r.NegotiationID); err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

func repairExecutionViewTx(ctx context.Context, tx *sql.Tx, worldID, negotiationID string) (*RepairExecutionView, error) {
	var v RepairExecutionView
	var jobStatus string
	err := tx.QueryRowContext(ctx, `SELECT e.status,e.reason,e.proposal_id,e.job_id,e.attempts,
		COALESCE(j.started_at,''),COALESCE(j.finish_at,''),COALESCE(j.status,''),c.repair_status
		FROM negotiation_repair_executions e LEFT JOIN repair_jobs j ON j.world_id=e.world_id AND j.id=e.job_id
		JOIN repair_proposals p ON p.world_id=e.world_id AND p.id=e.proposal_id
		JOIN carts c ON c.world_id=p.world_id AND c.id=p.cart_id
		WHERE e.world_id=? AND e.negotiation_id=?`, worldID, negotiationID).Scan(
		&v.Status, &v.Message, &v.ProposalID, &v.JobID, &v.Attempts, &v.StartedAt, &v.FinishAt, &jobStatus, &v.CartStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if v.Status == "pending" {
		v.Message = "双方已同意，等待检查开工条件。"
	}
	// Show committed job state even between settlement and the next background poll.
	if v.Status == "repairing" && jobStatus == repair.RepairJobStatusCompleted {
		v.Status, v.Message = "completed", "货车维修已完成。"
	}
	if v.Status == "repairing" && jobStatus == repair.RepairJobStatusCancelled {
		v.Status, v.Message = "blocked", "维修任务已停止，货车尚未修好；已发生的付款和耗材保留记录。"
	}
	return &v, nil
}

func repairExecutionFailure(err error) string {
	switch {
	case errors.Is(err, repair.ErrRepairExecutionUnauthorized):
		return "双方已同意，但缺少执行授权；尚未开工，请重新确认正式报价。"
	case errors.Is(err, constError.ErrRepairProposalLegacy), errors.Is(err, constError.ErrRepairMethodRevisionConflict), errors.Is(err, constError.ErrRepairNeedRevisionConflict), errors.Is(err, constError.ErrRepairProposalRevisionConflict):
		return "报价或需求版本已经变化，尚未开工，需要重新协商确认。"
	case errors.Is(err, constError.ErrRepairNeedRejected):
		return "当前报价已不满足用车期限或付款限制，尚未开工，需要重新协商。"
	case errors.Is(err, constError.ErrInsufficientQuantity), errors.Is(err, constError.ErrCreditRejected):
		return "付款或材料条件不足，尚未扣款或开工。"
	case errors.Is(err, repair.ErrRepairActorBusy), errors.Is(err, repair.ErrRepairInNegotiation):
		return "角色或货车正在进行其他行动，尚未开工。"
	default:
		return "当前维修条件未通过检查，尚未开工；请检查货车和参与者状态。"
	}
}

// A single transaction commits the job, payment, materials and outcome receipt.
// SAVEPOINT rolls back all partial execution on failure while preserving a
// terminal blocked receipt. There is no model call or recurring failed retry.
func ProcessRepairExecution(ctx context.Context, db *sql.DB, worldID, negotiationID string) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	n, err := getNegotiationTx(ctx, tx, worldID, negotiationID)
	if err != nil {
		return false, err
	}
	var status, proposalID, jobID string
	var revision int64
	if err := tx.QueryRowContext(ctx, `SELECT status,proposal_id,proposal_revision,job_id
		FROM negotiation_repair_executions WHERE world_id=? AND negotiation_id=?`, worldID, n.ID).
		Scan(&status, &proposalID, &revision, &jobID); err != nil {
		return false, err
	}
	if status == "blocked" || status == "completed" {
		return false, nil
	}
	message := ""
	var executionErr error
	if status == "repairing" {
		var jobStatus string
		if err := tx.QueryRowContext(ctx, "SELECT status FROM repair_jobs WHERE world_id=? AND id=?", worldID, jobID).Scan(&jobStatus); err != nil {
			return false, err
		}
		if jobStatus == repair.RepairJobStatusRunning {
			return false, nil
		}
		if jobStatus == repair.RepairJobStatusCompleted {
			status, message = "completed", "货车维修已完成。"
		} else {
			status, message = "blocked", "维修任务已停止，货车尚未修好；已发生的付款和耗材保留记录。"
		}
	} else {
		if _, err := tx.ExecContext(ctx, "SAVEPOINT repair_execution"); err != nil {
			return false, err
		}
		var job repair.RepairJob
		if n.Status != "agreed" || n.CurrentProposalID != proposalID || n.CurrentProposalRevision != revision {
			err = constError.ErrRepairProposalRevisionConflict
		} else {
			job, err = repair.StartCartRepairTx(ctx, tx, worldID, proposalID, revision)
		}
		if err != nil {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			if _, rollbackErr := tx.ExecContext(ctx, "ROLLBACK TO repair_execution"); rollbackErr != nil {
				return false, rollbackErr
			}
			executionErr = err
			status, message = "blocked", repairExecutionFailure(err)
		} else {
			jobID = job.ID
			status, message = "repairing", "罗兰已开始修车，马丁已付款，维修材料已扣除。"
			if job.Status == repair.RepairJobStatusCompleted {
				status, message = "completed", "货车维修已完成。"
			} else if job.Status == repair.RepairJobStatusCancelled {
				status, message = "blocked", "维修任务已停止，货车尚未修好；已发生的付款和耗材保留记录。"
			}
			if _, err := tx.ExecContext(ctx, `UPDATE negotiations SET current_proposal_revision=(
				SELECT revision FROM repair_proposals WHERE world_id=? AND id=?) WHERE world_id=? AND id=?`, worldID, proposalID, worldID, n.ID); err != nil {
				return false, err
			}
		}
		if _, err := tx.ExecContext(ctx, "RELEASE repair_execution"); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE negotiation_repair_executions SET status=?,reason=?,job_id=?,attempts=1
		WHERE world_id=? AND negotiation_id=?`, status, message, jobID, worldID, n.ID); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE negotiations SET revision=revision+1,end_reason=? WHERE world_id=? AND id=?`, message, worldID, n.ID); err != nil {
		return false, err
	}
	// Use the latest proposal revision for the public receipt.
	n, err = getNegotiationTx(ctx, tx, worldID, n.ID)
	if err != nil {
		return false, err
	}
	if err := insertDiscussionEventTx(ctx, tx, n, discussionID(n.ID, "repair-"+status), "game_service", "", "proposal_response",
		discussionID(n.ID, "ended"), message, "done", "execution", "", true, discussionPayload{}); err != nil {
		return false, fmt.Errorf("record repair outcome: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if executionErr != nil {
		// Keep diagnostics on the server; the public receipt contains a safe,
		// concrete explanation and is committed only after all resource writes roll back.
		log.Printf("repair execution blocked session=%s proposal=%s expected_revision=%d error=%v", n.ID, proposalID, revision, executionErr)
	}
	return true, nil
}
