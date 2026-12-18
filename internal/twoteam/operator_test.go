package twoteam

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/quota"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// Made-up sign-in files, in the shapes the agents' own programs write.
const (
	claudeSubscription = `{"claudeAiOauth":{"accessToken":"made-up-access","refreshToken":"made-up-refresh","subscriptionType":"max"}}`
	codexKey           = `{"OPENAI_API_KEY":"made-up-key"}`
	codexSubscription  = `{"auth_mode":"chatgpt","tokens":{"access_token":"made-up-access","refresh_token":"made-up-refresh","account_id":"made-up-account"}}`
)

// managedServer is one team's server under an operator's file, with the
// homes of two of its members.
type managedServer struct {
	sched        *scheduler.Scheduler
	policy       *operator.Policy
	homes        *memberhome.Manager
	owner, other *domain.Member
}

// operatorFile is the file of an operator who owns the server's settings,
// with settings as its settings object.
func operatorFile(settings string) string {
	return `{"seq":1,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{},"settings":` + settings + `}`
}

// accepted is the policy of a server that accepted file before it last
// stopped: what a start has in force before it reads anything again.
func accepted(t *testing.T, file string) *operator.Policy {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "operator.last.json"), file)
	policy, err := operator.Open(filepath.Join(dir, "operator.json"), dir)
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

// newManagedServer is a server whose operator's file holds settings.
func newManagedServer(t *testing.T, settings string) managedServer {
	t.Helper()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := storetest.Open(filepath.Join(t.TempDir(), "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	s := managedServer{policy: accepted(t, operatorFile(settings)), homes: homes, owner: &domain.Member{ID: "owner", DisplayName: "Owner", Role: domain.RoleCollaborator}, other: &domain.Member{ID: "other", DisplayName: "Other", Role: domain.RoleCollaborator}}
	for _, m := range []*domain.Member{s.owner, s.other} {
		if err = db.CreateMember(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	s.sched, err = scheduler.New(scheduler.Config{
		StandardImage: "standard:latest", Homes: homes, Logins: logins, Store: db, Bus: bus, StateDir: t.TempDir(),
		Runtime: struct{ runtime.Runtime }{}, Git: struct{ scheduler.GitEngine }{}, PTY: struct{ scheduler.PTYHost }{},
		Operator: s.policy,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.sched.Close() })
	return s
}

// signedIn puts a made-up sign-in file at rel of member's home.
func (s managedServer) signedIn(t *testing.T, member *domain.Member, rel, file string) {
	t.Helper()
	home, err := s.homes.Path(member.ID)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, rel), file)
}

// session asks for the environment of a session of agent that member owns
// on account's default login.
func (s managedServer) session(t *testing.T, member, account *domain.Member, agent string) error {
	t.Helper()
	profile, ok := harness.Lookup(agent)
	if !ok {
		t.Fatalf("no agent %q", agent)
	}
	run := &domain.Run{ID: "run-1", MemberID: member.ID, AccountMemberID: account.ID, Harness: agent}
	_, err := s.sched.BuildEnvironmentPlan(context.Background(), run, &domain.Workspace{ID: "ws"}, member, profile, scheduler.EnvironmentPurposeRun)
	return err
}

// byOperator fails the test unless err is a refusal that names the
// operator as its reason.
func byOperator(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "set by your operator") {
		t.Errorf("%s: %v, want a refusal that says it is set by the operator", what, err)
	}
}

// dials records each connection the process's HTTP transport asks for and
// refuses it, so nothing a case reads leaves the machine.
type dials struct {
	mu    sync.Mutex
	hosts []string
}

func captureDials(t *testing.T) *dials {
	t.Helper()
	d := &dials{}
	transport := http.DefaultTransport.(*http.Transport)
	dial, proxy := transport.DialContext, transport.Proxy
	transport.Proxy = nil
	transport.DialContext = func(_ context.Context, _, addr string) (net.Conn, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.hosts = append(d.hosts, addr)
		return nil, errors.New("no connection leaves a test")
	}
	t.Cleanup(func() { transport.DialContext, transport.Proxy = dial, proxy })
	return d
}

func (d *dials) seen() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.hosts)
}

var g26 = []ruleCase{
	{name: "session-on-another-members-subscription-is-refused", run: func(t *testing.T) {
		s := newManagedServer(t, `{"account_sharing":"keys_only"}`)
		s.signedIn(t, s.owner, ".claude/.credentials.json", claudeSubscription)
		byOperator(t, "a member's session on a teammate's subscription login", s.session(t, s.other, s.owner, "claude"))
		if err := s.session(t, s.owner, s.owner, "claude"); err != nil {
			t.Errorf("control: the owner's session on their own subscription login: %v", err)
		}

		// Control: a teammate's API key is still shared.
		keyed := newManagedServer(t, `{"account_sharing":"keys_only"}`)
		keyed.signedIn(t, keyed.owner, ".codex/auth.json", codexKey)
		if err := keyed.session(t, keyed.other, keyed.owner, "codex"); err != nil {
			t.Errorf("control: a member's session on a teammate's API key: %v", err)
		}

		// Control: the same subscription login where the file does not
		// set it.
		free := newManagedServer(t, `{}`)
		free.signedIn(t, free.owner, ".claude/.credentials.json", claudeSubscription)
		if err := free.session(t, free.other, free.owner, "claude"); err != nil {
			t.Errorf("control: the shared subscription login on a server whose file leaves sharing on: %v", err)
		}
	}},
	{name: "subscription-logins-off-for-one-agent", run: func(t *testing.T) {
		s := newManagedServer(t, `{"subscription_logins":{"codex":"off"}}`)
		s.signedIn(t, s.owner, ".codex/auth.json", codexSubscription)
		s.signedIn(t, s.owner, ".claude/.credentials.json", claudeSubscription)
		byOperator(t, "the owner's own session on a subscription login of the agent that is off", s.session(t, s.owner, s.owner, "codex"))
		if err := s.session(t, s.owner, s.owner, "claude"); err != nil {
			t.Errorf("control: the other agent's subscription login: %v", err)
		}
	}},
	// The session of a hand-over to another member is the first case's
	// session: its owner is not the login's.
	{name: "hand-over-to-another-member-answers-with-the-reason", pending: "waits for run.handoff to answer with the operator's setting; until then the session handed over does not start"},
	{name: "added-subscription-login-is-refused", run: func(t *testing.T) {
		recorded := memberhome.LoginIdentity{Kind: memberhome.LoginSubscription, Email: "made-up@example.test", OrganizationID: "made-up-organization"}
		add := func(s managedServer) error {
			_, err := s.sched.ImportLogin(context.Background(), s.owner.ID, "claude", "second", []byte(claudeSubscription), recorded, true)
			return err
		}
		byOperator(t, "a second subscription login", add(newManagedServer(t, `{"added_logins":"keys_only"}`)))
		byOperator(t, "a second subscription login of an agent whose subscription logins are off", add(newManagedServer(t, `{"subscription_logins":{"claude":"off"}}`)))
		if err := add(newManagedServer(t, `{}`)); err != nil {
			t.Errorf("control: a second subscription login on a server whose file leaves them on: %v", err)
		}
		if err := add(newManagedServer(t, `{"subscription_logins":{"codex":"off"}}`)); err != nil {
			t.Errorf("control: a second subscription login where another agent's are off: %v", err)
		}
	}},
	{name: "usage-reads-off-reach-no-vendor", run: func(t *testing.T) {
		seen := captureDials(t)
		read := func(s managedServer) error {
			s.signedIn(t, s.owner, ".claude/.credentials.json", claudeSubscription)
			usage := quota.New(s.homes, nil)
			usage.Disabled = func() bool { return s.policy.Current().Settings.UsageReads == "off" }
			_, err := usage.Read(context.Background(), s.owner.ID, true)
			return err
		}
		err := read(newManagedServer(t, `{"usage_reads":"off"}`))
		if err == nil || !strings.Contains(err.Error(), "by your operator") || len(seen.seen()) != 0 {
			t.Errorf("a usage read that is off: %v, connections asked for %q; want a refusal by the operator and none", err, seen.seen())
		}
		// Control: where reads are on, the same read asks for the vendor.
		if err = read(newManagedServer(t, `{}`)); err != nil || !slices.Contains(seen.seen(), "api.anthropic.com:443") {
			t.Errorf("control: a usage read that is on: %v, connections asked for %q; want one to the vendor", err, seen.seen())
		}
	}},
	{name: "settings-hold-until-the-operator-replaces-them", run: func(t *testing.T) {
		file := operatorFile(`{"account_sharing":"keys_only","added_logins":"keys_only","usage_reads":"off"}`)
		got := accepted(t, file).Current()
		if !got.Managed || got.Settings.AccountSharing != "keys_only" || got.Settings.AddedLogins != "keys_only" || got.Settings.UsageReads != "off" {
			t.Errorf("a start with the accepted file gone: %+v, want the three settings in force", got)
		}
		for _, value := range []string{`"shared"`, `"on"`, `true`} {
			dir := t.TempDir()
			write(t, filepath.Join(dir, "operator.last.json"), strings.Replace(file, `"keys_only"`, value, 1))
			if _, err := operator.Open(filepath.Join(dir, "operator.json"), dir); err == nil {
				t.Errorf("a file whose account_sharing is %s was accepted", value)
			}
		}
	}},
	{name: "server-environment-holds-no-agent-key", pending: "waits for a server under an operator's file to keep its own environment's agent keys out of sessions"},
	{name: "quiet-controller-calls-no-usage-address-on-a-cell", pending: "needs a capture of a controller's traffic on a cell: shown on a test machine, by commit, never here"},
}
