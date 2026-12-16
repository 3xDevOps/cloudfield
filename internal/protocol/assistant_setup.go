package protocol

// FeatureCarryAnswers marks a server with assistant-carry-answers on: the
// setup questions replace the approval card and assistant.setup.* answer.
const FeatureCarryAnswers = "assistant-carry-answers"

// CarryAnswersNoRules is what the server says, at start and in
// server.info, while assistant-carry-answers is set but checks no Ask me
// first rules: assistant-memory is off and its store was never used.
const CarryAnswersNoRules = "assistant-carry-answers is on but does not take effect. assistant-memory is off and no rule or memory was ever saved on this server, so no Ask me first rule would be checked; turn assistant-memory on to use it."

const (
	// MethodAssistantSetupGet returns the setup form and what the panel
	// offers the member: the form, the existing-member card or nothing.
	MethodAssistantSetupGet = "assistant.setup.get"
	// MethodAssistantSetupSave stores the member's setup answers, their
	// level and the rules of question 3 in one step.
	MethodAssistantSetupSave = "assistant.setup.save"
)

// What assistant.setup.get offers the panel.
const (
	SetupOfferForm = "form"
	SetupOfferCard = "card"
	SetupOfferNone = "none"
)

// Setup outcomes a save records.
const (
	SetupShown     = "shown"
	SetupDefaults  = "defaults"
	SetupAnswered  = "answered"
	SetupCardShown = "card_shown"
	SetupKept      = "kept"
)

// Results of assistant.setup.save.
const (
	SetupStateSaved       = "saved"
	SetupStateConflict    = "conflict"
	SetupStateFormChanged = "form_changed"
)

// SetupForm is the setup screen as the server writes it. The client
// renders it and computes only the example lines.
type SetupForm struct {
	FormVersion  int             `json:"form_version"`
	Digest       string          `json:"digest"`
	Offer        string          `json:"offer"`
	Opening      []string        `json:"opening"`
	Questions    []SetupQuestion `json:"questions"`
	Summary      []SetupLine     `json:"summary"`
	Prefill      SetupAnswers    `json:"prefill"`
	Steps        []int           `json:"steps"`
	LevelVersion int             `json:"level_version"`
	Record       *SetupRecord    `json:"record,omitempty"`
	// AssistantOff is set while the member's Assistant is off: a save is
	// stored and waits until they turn it on.
	AssistantOff bool `json:"assistant_off"`
	// Ordinary names each agent of the member's whose sessions start as
	// ordinary sessions rather than carried ones, read when the form was;
	// it is outside the digest, since no answer depends on it.
	Ordinary []SetupAgentLine `json:"ordinary"`
	// Locked holds each answer, a chip or "typed", whose rule only
	// Settings > Rules changes; a save leaves it as it is.
	Locked map[string]SetupLock `json:"locked"`
	// RulesDigest is the digest of the rules the form shows; a save
	// against another one is a conflict.
	RulesDigest string `json:"rules_digest"`
}

// Why an answer is locked.
const (
	SetupLockKept   = "kept"
	SetupLockEdited = "edited"
)

// SetupLock is a locked answer: its rule and why only Settings > Rules
// changes it, a restriction the member kept or a rule they edited there.
type SetupLock struct {
	Rule string `json:"rule"`
	Why  string `json:"why"`
}

// SetupAgentLine says why one agent's sessions start as ordinary sessions:
// Reason is the code, empty when the check itself failed, Line the
// sentence a person reads and Detail what it names, such as a file.
type SetupAgentLine struct {
	Agent  string `json:"agent"`
	Reason string `json:"reason,omitempty"`
	Line   string `json:"line"`
	Detail string `json:"detail,omitempty"`
}

// SetupQuestion is one question of the form; Kind picks its renderer.
type SetupQuestion struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	Tag  string `json:"tag,omitempty"`
	Note string `json:"note,omitempty"`
	// Placeholder is the typed line's hint, on a question with Typed.
	Placeholder string `json:"placeholder,omitempty"`
	Optional    bool   `json:"optional,omitempty"`
	Typed       bool   `json:"typed,omitempty"`
	// ReadOnly shows the answers as they are: the server takes no new
	// rules.
	ReadOnly bool          `json:"read_only,omitempty"`
	Options  []SetupOption `json:"options"`
}

// SetupOption is one answer to a question, with its one line.
type SetupOption struct {
	ID    string    `json:"id"`
	Label string    `json:"label"`
	Line  string    `json:"line,omitempty"`
	Tag   string    `json:"tag,omitempty"`
	Cap   *SetupCap `json:"cap,omitempty"`
}

// SetupCap is a workspace cap below an option.
type SetupCap struct {
	// Disabled is set when the cap is below the option in every workspace
	// the member works in.
	Disabled   bool     `json:"disabled"`
	Reason     string   `json:"reason"`
	Workspaces []string `json:"workspaces"`
	Admins     []string `json:"admins"`
	// Request is the one line Ask an admin copies.
	Request string `json:"request,omitempty"`
}

// SetupLine is one summary line under the questions.
type SetupLine struct {
	ID     string       `json:"id"`
	Text   string       `json:"text"`
	Action *SetupAction `json:"action,omitempty"`
}

// SetupAction is the button of a summary line.
type SetupAction struct {
	Label  string `json:"label"`
	Target string `json:"target"`
}

// Targets of a summary line's action.
const (
	SetupTargetLimits     = "settings:how-i-work#limits"
	SetupTargetCarryThese = "carry-these"
)

// SetupAnswers are the member's answers.
type SetupAnswers struct {
	Level string   `json:"level"`
	Chips []string `json:"chips"`
	Typed string   `json:"typed,omitempty"`
}

// SetupRecord is what the member's setup holds now.
type SetupRecord struct {
	Version     int      `json:"version"`
	FormVersion int      `json:"form_version"`
	Path        string   `json:"path"`
	Outcome     string   `json:"outcome"`
	Level       string   `json:"level,omitempty"`
	Chips       []string `json:"chips"`
	Offers      int      `json:"offers"`
	Via         string   `json:"via"`
	Device      string   `json:"device,omitempty"`
	ShownAt     string   `json:"shown_at"`
	AnsweredAt  string   `json:"answered_at,omitempty"`
	ChangedAt   string   `json:"changed_at"`
	// SetUpAt is the first save with outcome defaults, answered or kept;
	// a level is saved only after it.
	SetUpAt string `json:"set_up_at,omitempty"`
}

// SetupSaveParams saves the setup against the versions the client read.
// Unknown fields are refused.
type SetupSaveParams struct {
	FormVersion  int           `json:"form_version"`
	Digest       string        `json:"digest"`
	BaseVersion  int           `json:"base_version"`
	LevelVersion int           `json:"level_version"`
	Outcome      string        `json:"outcome"`
	Answers      *SetupAnswers `json:"answers,omitempty"`
	RulesDigest  string        `json:"rules_digest,omitempty"`
}

// SetupSaveResult is a save's result: saved, or why nothing was written.
type SetupSaveResult struct {
	State  string      `json:"state"`
	Record SetupRecord `json:"record"`
	Form   *SetupForm  `json:"form,omitempty"`
}
