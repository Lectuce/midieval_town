package negotiation

import (
	"context"
	"log"

	gamenegotiation "cybertown/internal/game/negotiation"
)

func (s *Service) processRepairExecutions(ctx context.Context) error {
	items, err := gamenegotiation.ListPendingRepairExecutions(ctx, s.DB)
	if err != nil {
		return err
	}
	for _, item := range items {
		changed, err := gamenegotiation.ProcessRepairExecution(ctx, s.DB, item.WorldID, item.NegotiationID)
		if err != nil {
			return err
		}
		if changed {
			var status, jobID, reason string
			if err := s.DB.QueryRowContext(ctx, `SELECT status,job_id,reason FROM negotiation_repair_executions
				WHERE world_id=? AND negotiation_id=?`, item.WorldID, item.NegotiationID).Scan(&status, &jobID, &reason); err != nil {
				return err
			}
			log.Printf("repair execution session=%s status=%s job=%s reason=%q", item.NegotiationID, status, jobID, reason)
		}
	}
	return nil
}
