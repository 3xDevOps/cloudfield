package reason

// Why an action, question or permission request is in its class
// (internal/class).
const (
	Method          Reason = "method"
	NoRow           Reason = "no_row"
	Backfill        Reason = "backfill"
	FactsUnreadable Reason = "facts_unreadable"
	UnknownActor    Reason = "unknown_actor"

	InPerson     Reason = "in_person"
	Pictures     Reason = "pictures"
	Group        Reason = "group"
	LaterVersion Reason = "later_version"
	NoOptions    Reason = "no_options"

	TouchesUsers        Reason = "touches_users"
	TouchesIrreversible Reason = "touches_irreversible"
	TouchesSpend        Reason = "touches_spend"
	TouchesTeammate     Reason = "touches_teammate"

	TeammateSession  Reason = "teammate_session"
	TeammateControl  Reason = "teammate_control"
	TeammateQuestion Reason = "teammate_question"
	NotAdopted       Reason = "not_adopted"
	AssistantBring   Reason = "assistant_bring"

	LastingPermission  Reason = "lasting_permission"
	ElevatedPermission Reason = "elevated_permission"
	LinkRequest        Reason = "link_request"
	FormRequest        Reason = "form_request"
	ToolDelete         Reason = "tool_delete"
	CarryRequest       Reason = "carry_request"

	CloseWarning   Reason = "close_warning"
	BudgetExceeded Reason = "budget_exceeded"

	NotCarried      Reason = "not_carried"
	FallbackDefault Reason = "fallback_default"
	AskFirst        Reason = "ask_first"
	TakenOver       Reason = "taken_over"
)
