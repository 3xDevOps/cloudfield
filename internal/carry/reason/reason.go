package reason

import "errors"

// ErrShownChanged is the merge error when the pull request no longer
// matches what the person was shown; the merger has raised a new request.
var ErrShownChanged = errors.New("the pull request changed since it was shown")

// Reason is the typed cause of a carry outcome. Each part adds its codes in
// its own group below.
type Reason string

const (
	Machine         Reason = "machine"
	NoProxy         Reason = "no_proxy"
	LFS             Reason = "lfs"
	DefaultBranch   Reason = "default_branch"
	AccountDirLogin Reason = "account_dir_login"
	Running         Reason = "running"
	HomeLinks       Reason = "home_links"
	// A kept checkout whose own git configuration holds a credential.
	CheckoutCredential Reason = "checkout_credential"
	// An agent whose login is or holds a forge token.
	AgentForgeLogin Reason = "agent_forge_login"
	// An agent that is not a shipped profile with its shipped login paths.
	AgentNotShipped Reason = "agent_not_shipped"
	// A sign-in the agent keeps in its settings, which a carried home does
	// not hold.
	LoginSettings Reason = "login_settings"
	// An agent install the start cannot link into the home view.
	InstallLink Reason = "install_link"
)

// A repository whose GitHub Actions can write.
const (
	CIWrite    Reason = "ci_write"
	CIUnparsed Reason = "ci_unparsed"
	CIUnknown  Reason = "ci_unknown"
)

// Why an answer the Assistant would give alone does not pass (the carry
// Judge, C-06 and C-10). AssistantBring is the class leaf's.
const (
	OptionOff       Reason = "option_off"
	Withheld        Reason = "withheld"
	Level           Reason = "level"
	LevelNotApplied Reason = "level_not_applied"
	WorkspaceCap    Reason = "workspace_cap"
	Paused          Reason = "paused"
	WorkspacePaused Reason = "workspace_paused"
	ServerPaused    Reason = "server_paused"
	Held            Reason = "held"
	NotOwn          Reason = "not_own"
	Controlled      Reason = "controlled"
	PersonOnly      Reason = "person_only"
	Floor           Reason = "floor"
	Fallback        Reason = "fallback"
	FreeText        Reason = "free_text"
	NoListedOption  Reason = "no_listed_option"
	BringClass      Reason = "bring_class"
	ContextLevel    Reason = "context_level"
	Repeat          Reason = "repeat"
	OverBudget      Reason = "over_budget"
	Narrowed        Reason = "narrowed"
	Uncertain       Reason = "uncertain"
	ReadError       Reason = "read_error"
)

// Info is what a code of the Judge says: Person to the person on Needs you
// and Handled for you, with <...> filled from the facts; Next to the model
// in every refusal; Widenable when a widening rule may lift it.
type Info struct {
	Widenable bool
	Person    string
	Next      string
}

// leaveIt is the model's next step for a code only the person can clear.
const leaveIt = "leave it; the person answers it in Needs you"

// Infos holds every code of the Judge.
var Infos = map[Reason]Info{
	OptionOff:       {Person: "Your Assistant does not answer alone on this server yet.", Next: leaveIt},
	Withheld:        {Person: "I can do this alone once you say so.", Next: leaveIt},
	Level:           {Person: "Your level is <level>, so this one is yours.", Next: leaveIt},
	LevelNotApplied: {Person: "Your level is not applied in this workspace yet; it applies from the next session you start here.", Next: leaveIt},
	WorkspaceCap:    {Person: "<workspace>'s admin capped Assistants at <level>.", Next: leaveIt},
	Paused:          {Person: "Your Assistant is paused.", Next: leaveIt},
	WorkspacePaused: {Person: "Assistants are paused in <workspace>.", Next: leaveIt},
	ServerPaused:    {Person: "Assistants are paused on this server.", Next: leaveIt},
	Held:            {Person: "<hold>", Next: leaveIt},
	NotOwn:          {Person: "This session is not yours, so I never answer for it.", Next: leaveIt},
	Controlled:      {Person: "<name> controls this session, so it is theirs to answer.", Next: leaveIt},
	PersonOnly:      {Person: "<floor>", Next: leaveIt},
	Floor:           {Person: "<floor>", Next: leaveIt},
	Fallback:        {Person: "On this session your Assistant can only pick the session's own default answer.", Next: "answer with the option the question names as its default, or leave it to the person"},
	FreeText:        {Person: "This needs an answer in words.", Next: "pick a listed option, or leave it to the person"},
	NoListedOption:  {Person: "None of its options fits.", Next: "answer with one of the option ids the question lists now"},
	BringClass:      {Widenable: true, Person: "<class>, so it's yours.", Next: leaveIt},
	ContextLevel:    {Person: "I read text from outside your team before this, so I ask.", Next: leaveIt},
	AssistantBring:  {Person: "I'm not sure: <reason>", Next: leaveIt},
	Repeat:          {Person: "The session asked this again after my answer, so it's yours now.", Next: leaveIt},
	OverBudget:      {Person: "I've answered <n> of this session's needs today; this one is yours. Frees at <time>.", Next: "leave it; the budget frees at <time>"},
	Narrowed:        {Person: "Asked because of your rule: <words>", Next: leaveIt},
	Uncertain:       {Person: "My earlier answer was cut off by a restart; I don't send it again.", Next: leaveIt},
	ReadError:       {Person: "I couldn't check this: <error>", Next: leaveIt},
}

// ErrTargetGone is the merge error when the workspace's GitHub repository
// is no longer the one the request named; nothing new waits.
var ErrTargetGone = errors.New("the pull request's repository is no longer this workspace's")

// ErrAlreadyMerged is the merge error when GitHub merged the pull request
// before the person's tap; the request ends and nothing waits.
var ErrAlreadyMerged = errors.New("the pull request is merged already")

// Words says, for a person, what keeps a sandbox from starting confined.
func (r Reason) Words() string {
	switch r {
	case Machine:
		return "its VM is on another machine"
	case NoProxy:
		return "the server has no egress proxy"
	case LFS:
		return "a repository uses Git LFS"
	case DefaultBranch:
		return "it works on the default branch"
	case AccountDirLogin:
		return "its agent's login is a directory"
	case HomeLinks:
		return "a login file of its agent is a link"
	case AgentForgeLogin:
		return "its agent's login holds a GitHub, GitLab or Bitbucket token"
	case AgentNotShipped:
		return "its agent is not one Cloudfield ships"
	case LoginSettings:
		return "its agent signs in through its settings file"
	case InstallLink:
		return "its agent's install cannot be linked into its home"
	case CheckoutCredential:
		return "a checkout holds its own credential"
	case CIWrite:
		return "GitHub Actions can write to the repository"
	case CIUnparsed:
		return "the workflow files cannot be read"
	case CIUnknown:
		return "GitHub did not say whether Actions can write"
	}
	return string(r)
}
