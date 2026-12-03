package repair

import "time"

// 创建时只传入条款，不允许调用者传入“双方已经同意”。
type CreateRepairProposalRequest struct {
	ID              string
	MethodID        string
	MethodRevision  int64
	NeedRevision    int64
	PriceCoins      int64
	MaterialCount   int64
	DurationMinutes int64
}

type RepairProposal struct {
	WorldID string `json:"world_id"`
	ID      string `json:"id"`
	CartID  string `json:"cart_id"`

	PayerNPCID  string `json:"payer_npc_id"`
	WorkerNPCID string `json:"worker_npc_id"`
	MethodID    string `json:"method_id,omitempty"`

	MethodRevision int64 `json:"method_revision,omitempty"`
	NeedRevision   int64 `json:"need_revision,omitempty"`

	PriceCoins      int64 `json:"price_coins"`
	MaterialCount   int64 `json:"material_count"`
	DurationMinutes int64 `json:"duration_minutes"`

	PayerConfirmed            bool `json:"payer_confirmed"`
	WorkerConfirmed           bool `json:"worker_confirmed"`
	PayerExecutionAuthorized  bool `json:"payer_execution_authorized"`
	WorkerExecutionAuthorized bool `json:"worker_execution_authorized"`

	Status      string `json:"status"`
	RepairJobID string `json:"repair_job_id,omitempty"`
	Revision    int64  `json:"revision"`
}

type RepairJob struct {
	WorldID     string `json:"world_id"`
	ID          string `json:"id"`
	CartID      string `json:"cart_id"`
	WorkerNPCID string `json:"worker_npc_id"`

	Status string `json:"status"`

	// 两个时间都是游戏时间。
	StartedAt time.Time `json:"started_at"`
	FinishAt  time.Time `json:"finish_at"`

	Revision int64 `json:"revision"`
}
