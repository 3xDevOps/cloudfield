// Package vmkind is the one table of the kinds of VM Cloudfield runs and
// what each has. Code that treats kinds differently asks the table: a VM
// has an agent, a home, a login or the coordination socket only where its
// kind's row says so, and a kind the table does not list has none.
package vmkind

import (
	"regexp"
	"strings"
	"time"
)

// Kind names a row of the table. A VM's record keeps it.
type Kind string

const (
	// Session is one agent on one task, the only kind with a checkout.
	Session Kind = "session"
	// Terminal is a member's environment.
	Terminal Kind = "terminal"
	// Assistant is a member's Assistant, and AssistantNext the second VM it
	// takes turns with.
	Assistant     Kind = "assistant"
	AssistantNext Kind = "assistant-next"
	// AssistantInstall installs the Assistant's agent.
	AssistantInstall Kind = "assistant-install"
	// AgentUpdate installs or updates an agent in a member's home.
	AgentUpdate Kind = "agent-update"
	// SignIn signs a member in to an agent.
	SignIn Kind = "sign-in"
	// ImageCheck boots an image once to see that a shell starts in it.
	ImageCheck Kind = "image-check"
	// Dictation is the speech-to-text engine of one installation.
	Dictation Kind = "dictation"
	// Bare is an image and the processes its caller starts, nothing more.
	Bare Kind = "bare"
	// Rescue serves copies of a stopped session VM's checkout disks to the
	// server, and nothing of the session.
	Rescue Kind = "rescue"
)

// Ladder is what ends a VM of a kind, or puts it to sleep.
type Ladder string

const (
	// LadderSession pauses, stops and releases the VM as its session goes
	// quiet, and brings it back on use.
	LadderSession Ladder = "session"
	// LadderOwner keeps the VM until what it belongs to is removed.
	LadderOwner Ladder = "owner"
	// LadderLifetime ends the VM when its lifetime has passed.
	LadderLifetime Ladder = "lifetime"
)

// Entry is one kind's row.
type Entry struct {
	Kind Kind
	// NamePrefix starts the name of the kind's VMs. CreationPrefix starts
	// the creation key the scheduler gives one, whose rest is the rest of
	// the name; it is empty for a kind the scheduler does not make by key.
	// A session has neither: its run ID is its key and its name.
	CreationPrefix, NamePrefix string
	// Agent: an agent runs in the VM and holds a conversation.
	Agent bool
	// Home: the VM mounts a home that outlives it.
	Home bool
	// Login: the VM can read an agent login.
	Login bool
	// CoordSocket: the VM reaches the server's coordination socket.
	CoordSocket bool
	Ladder      Ladder
	// Lifetime is the fixed lifetime of a LadderLifetime kind; 0 is a
	// lifetime each VM is given when it is made.
	Lifetime time.Duration
}

var table = []Entry{
	{Kind: Session, Agent: true, Home: true, Login: true, CoordSocket: true, Ladder: LadderSession},
	{Kind: Terminal, CreationPrefix: "terminal:", NamePrefix: "terminal-", Home: true, Login: true, CoordSocket: true, Ladder: LadderOwner},
	{Kind: Assistant, CreationPrefix: "assistant:", NamePrefix: "assistant-", Agent: true, Home: true, Login: true, CoordSocket: true, Ladder: LadderOwner},
	{Kind: AssistantInstall, CreationPrefix: "assistant-install:", NamePrefix: "assistant-install-", Ladder: LadderOwner},
	{Kind: AssistantNext, CreationPrefix: "assistant-next:", NamePrefix: "assistant-next-", Agent: true, Home: true, Login: true, CoordSocket: true, Ladder: LadderOwner},
	// Past the container's own sleep 900, and past the 30 minutes a
	// sign-in is given: each ends a VM a server crash left running.
	{Kind: AgentUpdate, CreationPrefix: "harness-update-", NamePrefix: "harness-update-", Home: true, Ladder: LadderLifetime, Lifetime: 20 * time.Minute},
	{Kind: SignIn, CreationPrefix: "login-signin-", NamePrefix: "login-signin-", Home: true, Login: true, Ladder: LadderLifetime, Lifetime: 35 * time.Minute},
	{Kind: ImageCheck, NamePrefix: "check-", Ladder: LadderLifetime, Lifetime: 10 * time.Minute},
	{Kind: Dictation, NamePrefix: "dictation-", Ladder: LadderOwner},
	{Kind: Bare, NamePrefix: "bare-", Ladder: LadderLifetime},
	// One a machine, named by its prefix alone. Its lifetime bounds a
	// rescue, the VM's start included.
	{Kind: Rescue, NamePrefix: "rescue", Ladder: LadderLifetime, Lifetime: 10 * time.Minute},
}

// Of returns kind's row. A kind the table does not list gets the zero
// Entry, which has nothing, and false.
func Of(kind Kind) (Entry, bool) {
	for _, e := range table {
		if e.Kind == kind {
			return e, true
		}
	}
	return Entry{}, false
}

// All returns every row.
func All() []Entry { return append([]Entry(nil), table...) }

var signInName = regexp.MustCompile(`^[0-9a-z]{32}$`)

// IsSignIn reports whether name is what a controller names the VM of one
// sign-in on a worker. No session has such a name: a run ID has a dash.
func IsSignIn(name string) bool { return signInName.MatchString(name) }

var sandboxID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// WorkerSandbox identifies a worker terminal or Assistant by its opaque
// name. The signed create must separately authorize the same kind.
func WorkerSandbox(name string) (Kind, bool) {
	for _, kind := range [...]Kind{Terminal, Assistant} {
		row, _ := Of(kind)
		if id, ok := strings.CutPrefix(name, row.NamePrefix); ok && sandboxID.MatchString(id) {
			return kind, true
		}
	}
	return "", false
}

// WorkerAttempt is the kind of a VM removed after one attempt or on
// expiry. A terminal needs a retained checkpoint before removal.
func WorkerAttempt(name string) Kind {
	if IsSignIn(name) {
		return SignIn
	}
	if kind, _ := WorkerSandbox(name); kind == Assistant {
		return Assistant
	}
	return ""
}

// ByCreationKey returns the row whose prefix starts key, and the name of
// the VM made for key. No two prefixes start the same key, and a session's
// key has none.
func ByCreationKey(key string) (Entry, string, bool) {
	for _, e := range table {
		if e.CreationPrefix == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(key, e.CreationPrefix); ok {
			return e, e.NamePrefix + rest, true
		}
	}
	return Entry{}, "", false
}
