package constError

import "errors"

var ErrPlayerRevisionConflict = errors.New("player revision conflict")
var ErrPlayerInactive = errors.New("player is not active")

var (
	ErrNegotiationInvalidRequest = errors.New(
		"invalid negotiation request",
	)
	ErrNegotiationRequestConflict = errors.New(
		"negotiation request conflicts with previous request",
	)
	ErrNegotiationUnavailable = errors.New(
		"proposal unavailable for negotiation",
	)
	ErrNegotiationBusy = errors.New(
		"cart or participant is already occupied",
	)

	ErrMeetingNotReady = errors.New("negotiation is not ready for meeting")
)

var (
	ErrQuestNotActive            = errors.New("quest is not active")
	ErrOutsideInvestigationRange = errors.New("player is outside investigation range")
	ErrTransportStateMissing     = errors.New("transport state is missing")
)

var (
	ErrQuestItemsRequired      = errors.New("required quest items are missing")
	ErrOutsideQuestRange       = errors.New("player is outside quest giver range")
	ErrQuestCompletionConflict = errors.New("quest completion conflict")
)

var (
	ErrEvidenceRequired = errors.New(
		"required evidence not found",
	)

	ErrRepairProposalRevisionConflict = errors.New(
		"repair proposal revision conflict",
	)

	ErrRepairProposalNotConfirmable = errors.New(
		"repair proposal cannot be confirmed",
	)

	ErrRepairProposalParticipant = errors.New(
		"NPC is not a participant in this repair proposal",
	)

	ErrRepairProposalDeliveryDenied = errors.New(
		"repair proposal delivery denied",
	)

	ErrRepairProposalLegacy = errors.New(
		"legacy repair proposal requires a new formal offer",
	)

	ErrRepairMethodRevisionConflict = errors.New(
		"repair method revision conflict",
	)

	ErrRepairNeedRevisionConflict = errors.New(
		"repair need revision conflict",
	)

	ErrRepairNeedRejected = errors.New(
		"repair proposal violates payer hard constraints",
	)
)

var ErrWorldRevisionConflict = errors.New(
	"world revision conflict",
)

var (
	ErrInsufficientQuantity = errors.New(
		"insufficient inventory quantity",
	)
	ErrQuantityOverflow = errors.New(
		"inventory quantity would overflow",
	)
	ErrCreditRejected = errors.New(
		"recipient inventory is missing or would overflow",
	)
)
