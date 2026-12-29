package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fallback"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/quota"
	"github.com/cloudfield-ai/cloudfield/internal/signinfile"
	"golang.org/x/crypto/ssh"
)

type loginEnv struct {
	*testEnv
	logins *memberhome.Logins
}

func newLoginEnv(t *testing.T) *loginEnv {
	t.Helper()
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) { c.Logins, c.Homes = logins, homes })
	return &loginEnv{testEnv: e, logins: logins}
}

// seed adds a settled login as a finished sign-in would.
func (e *loginEnv) seed(t *testing.T, member domain.MemberID, id domain.LoginID, name, email string) {
	t.Helper()
	dir, err := e.logins.Add(member, "claude", id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, memberhome.LoginCredentials), []byte(`{"claudeAiOauth":{"accessToken":"test-access-`+name+`","refreshToken":"test-refresh-`+name+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.logins.Settle(member, "claude", id, memberhome.LoginIdentity{Kind: memberhome.LoginSubscription, Plan: "max", Email: email, OrganizationID: "org-" + name}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.AddAgentLogin(context.Background(), domain.AgentLogin{MemberID: member, Agent: "claude", ID: id, Name: name, CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
}

func (e *loginEnv) call(t *testing.T, member domain.MemberID, method string, params any) (json.RawMessage, *protocol.Error) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return e.srv.dispatch(context.Background(), member, method, raw)
}

func (e *loginEnv) list(t *testing.T, member domain.MemberID) (protocol.AgentLoginListResult, string) {
	t.Helper()
	raw, perr := e.call(t, member, protocol.MethodAgentLoginList, protocol.AgentLoginParams{Agent: "claude"})
	if perr != nil {
		t.Fatalf("agent.login.list: %v", perr)
	}
	var out protocol.AgentLoginListResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out, string(raw)
}

func ids(logins []protocol.AgentLogin) string {
	var out []string
	for _, l := range logins {
		out = append(out, l.Name)
	}
	return strings.Join(out, ",")
}

// A member who added no login lists the default one, and the listing writes
// no row and no file.
func TestAgentLoginListWithoutAddedLoginsWritesNothing(t *testing.T) {
	e := newLoginEnv(t)
	out, _ := e.list(t, e.member.ID)
	if len(out.Logins) != 1 || out.Logins[0].ID != "default" || !out.Logins[0].Automatic {
		t.Fatalf("logins = %+v; want the default login alone", out.Logins)
	}
	if rows, err := e.db.ListAgentLogins(context.Background(), e.member.ID, "claude"); err != nil || len(rows) != 0 {
		t.Fatalf("rows after listing = %v, %v; want none", rows, err)
	}
	if _, err := os.Lstat(e.logins.Root()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("logins root after listing: %v; want none", err)
	}
	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginOrder, protocol.AgentLoginOrderParams{Agent: "claude", LoginIDs: []string{"default"}}); perr == nil {
		t.Fatal("ordering with no added login succeeded")
	}
	if rows, _ := e.db.ListAgentLogins(context.Background(), e.member.ID, "claude"); len(rows) != 0 {
		t.Fatalf("rows after a refused order = %v; want none", rows)
	}
}

// The owner manages their logins; nothing returned carries a credential,
// and another member's login id is not found.
func TestAgentLoginMethodsActOnTheCallersOwnLogins(t *testing.T) {
	e := newLoginEnv(t)
	ctx := context.Background()
	bo := &domain.Member{DisplayName: "Bo", PublicKey: string(ssh.MarshalAuthorizedKey(newSigner(t).PublicKey())), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(ctx, bo); err != nil {
		t.Fatal(err)
	}
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	e.seed(t, e.member.ID, "lgn-spare00000", "spare", "ada@spare.example.test")

	out, raw := e.list(t, e.member.ID)
	if ids(out.Logins) != "default,work,spare" || out.Logins[1].Email != "ada@work.example.test" || out.Logins[1].Kind != memberhome.LoginSubscription {
		t.Fatalf("logins = %+v", out.Logins)
	}
	if strings.Contains(raw, "test-access") || strings.Contains(raw, "test-refresh") {
		t.Fatalf("agent.login.list carries a credential: %s", raw)
	}
	if other, _ := e.list(t, bo.ID); ids(other.Logins) != "default" {
		t.Fatalf("Bo sees %q; want only his default login", ids(other.Logins))
	}

	for _, tc := range []struct {
		method string
		params any
		code   int
	}{
		{protocol.MethodAgentLoginRename, protocol.AgentLoginRenameParams{Agent: "claude", LoginID: "lgn-work000000", Name: "mine"}, protocol.CodeNotFound},
		{protocol.MethodAgentLoginRemove, protocol.AgentLoginParams{Agent: "claude", LoginID: "lgn-work000000"}, protocol.CodeNotFound},
		{protocol.MethodAgentLoginUseAtLimit, protocol.AgentLoginUseAtLimitParams{Agent: "claude", LoginID: "lgn-work000000", UseAtLimit: new(false)}, protocol.CodeNotFound},
		{protocol.MethodAccountUsage, protocol.AccountUsageParams{AccountMemberID: string(e.member.ID), Login: "lgn-work000000"}, protocol.CodeDenied},
	} {
		if tc.method == protocol.MethodAccountUsage {
			installUsageStub(e.testEnv, &loginUsageStub{})
		}
		if _, perr := e.call(t, bo.ID, tc.method, tc.params); perr == nil || perr.Code != tc.code {
			t.Errorf("Bo calling %s on Ada's login: %v; want code %d", tc.method, perr, tc.code)
		}
	}

	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginRename, protocol.AgentLoginRenameParams{Agent: "claude", LoginID: "lgn-spare00000", Name: "work"}); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("rename onto a taken name: %v; want a conflict", perr)
	}
	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginRename, protocol.AgentLoginRenameParams{Agent: "claude", LoginID: "default", Name: "home"}); perr == nil {
		t.Fatal("renaming the default login succeeded")
	}
	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginOrder, protocol.AgentLoginOrderParams{Agent: "claude", LoginIDs: []string{"lgn-spare00000", "default", "lgn-work000000"}}); perr != nil {
		t.Fatal(perr)
	}
	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAutomatic, protocol.AgentLoginAutomaticParams{Agent: "claude", LoginID: "lgn-work000000", Automatic: new(false)}); perr != nil {
		t.Fatal(perr)
	}
	if out, _ := e.list(t, e.member.ID); ids(out.Logins) != "spare,default,work" || out.Logins[2].Automatic {
		t.Fatalf("after order and automatic off: %+v", out.Logins)
	}
	for _, id := range []string{"lgn-work000000", "lgn-spare00000"} {
		if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginRemove, protocol.AgentLoginParams{Agent: "claude", LoginID: id}); perr != nil {
			t.Fatal(perr)
		}
		dir, _ := e.logins.Path(e.member.ID, "claude", domain.LoginID(id))
		if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("login %s's directory after removal: %v; want it gone", id, err)
		}
	}
	if rows, err := e.db.ListAgentLogins(ctx, e.member.ID, "claude"); err != nil || len(rows) != 0 {
		t.Fatalf("rows after removing every added login = %v, %v; want none", rows, err)
	}
}

type loginUsageStub struct {
	usageReaderStub
	read []domain.Account
}

func (r *loginUsageStub) ReadLogin(_ context.Context, account domain.Account, _ bool) ([]quota.Provider, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.read = append(r.read, account)
	return usageProviderFixture(), nil
}

// account.usage reads the owner's own added login by id, and a login the
// owner does not have is not found.
func TestAccountUsageReadsTheOwnersAddedLogin(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	stub := &loginUsageStub{}
	installUsageStub(e.testEnv, stub)
	result, perr := dispatchUsage(t, e.testEnv, e.member.ID, usageParams(t, protocol.AccountUsageParams{Login: "lgn-work000000"}))
	if perr != nil || result.Login != "lgn-work000000" || len(stub.read) != 1 || stub.read[0] != (domain.Account{Member: e.member.ID, Login: "lgn-work000000"}) {
		t.Fatalf("usage = %+v, %v, read %v; want the added login read", result, perr, stub.read)
	}
	if _, perr := dispatchUsage(t, e.testEnv, e.member.ID, usageParams(t, protocol.AccountUsageParams{Login: "lgn-gone000000"})); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("usage of a login Ada does not have: %v; want not found", perr)
	}
}

// Without the sign-in seam the server says it keeps no added logins, before
// it reads the name: no name could be added.
func TestAgentLoginAddNeedsTheSignInSeam(t *testing.T) {
	e := newLoginEnv(t)
	for _, name := range []string{"work", "Default"} {
		if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: "claude", Name: name}); perr == nil || perr.Code != protocol.CodeUnavailable {
			t.Fatalf("agent.login.add %q without the seam: %v; want unavailable", name, perr)
		}
	}
}

func TestAgentLoginMethodsRejectOtherAgents(t *testing.T) {
	e := newLoginEnv(t)
	for _, agent := range []string{"", "pi", "Claude"} {
		if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginList, protocol.AgentLoginParams{Agent: agent}); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Errorf("agent.login.list for %q: %v; want invalid params", agent, perr)
		}
	}
}

// A launch is admitted before anything of its workspace or of the
// account's logins is read, so a member with no added login meets the
// refusals in the order they met before logins existed: a workspace they
// cannot reach before another member's account, and no read of the
// workspace's variables for a launch that is refused.
func TestALaunchIsAdmittedBeforeItReadsTheWorkspaceOrTheLogins(t *testing.T) {
	e := newAccessEnv(t, nil)
	if err := e.db.GrantWorkspace(context.Background(), e.wsA.ID, e.u.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	for _, account := range []domain.MemberID{e.a.ID, e.u.ID} {
		raw, err := json.Marshal(protocol.RunLaunchParams{
			WorkspaceID: string(e.wsA.ID), ExtraWorkspaceIDs: []string{string(e.wsB.ID)}, Task: "refused", Harness: "claude", AccountMemberID: string(account),
		})
		if err != nil {
			t.Fatal(err)
		}
		_, perr := e.srv.dispatch(context.Background(), e.u.ID, protocol.MethodRunLaunch, raw)
		if perr == nil || perr.Code != protocol.CodeNotFound {
			t.Fatalf("U's launch on %s's account with a workspace U cannot reach: %v; want the workspace refusal first", account, perr)
		}
		e.runs.mu.Lock()
		reads := e.runs.environmentReads
		e.runs.mu.Unlock()
		if len(reads) != 0 {
			t.Fatalf("a refused launch read the variables of %v", reads)
		}
	}
}

// fakeLoginSignIns reports the sessions LoginInUse lists, fails to end
// sign-ins with endErr, records whose logins it reconciled, and records the
// logins whose volume it removed, failing with volumeErr.
type fakeLoginSignIns struct {
	LoginSignIns
	inUse      map[domain.RunID]domain.MemberID
	endErr     error
	reconciled []domain.MemberID
	volumes    []domain.LoginID
	volumeErr  error
	// reconcileErr is what ReconcileLogins fails with, when set.
	reconcileErr error
	// addedRefused is what AddedLoginsRefusal answers.
	addedRefused string
	// inUseErr is what LoginInUse fails with, when set.
	inUseErr error
	// asked records the logins LoginInUse was asked about, and agents the
	// agent each was for.
	asked  []domain.Account
	agents []string
	// steps records the logins' lock taken and released, and each volume
	// removed.
	steps []string
}

func (f *fakeLoginSignIns) RemoveLoginVolume(_ context.Context, _ domain.MemberID, _ string, id domain.LoginID) error {
	f.volumes = append(f.volumes, id)
	f.steps = append(f.steps, "volume")
	return f.volumeErr
}

func (f *fakeLoginSignIns) LockLogins(member domain.MemberID) func() {
	f.steps = append(f.steps, "lock "+string(member))
	return func() { f.steps = append(f.steps, "unlock") }
}

func (f *fakeLoginSignIns) LoginInUse(_ context.Context, account domain.Account, agent string) (map[domain.RunID]domain.MemberID, error) {
	f.asked = append(f.asked, account)
	f.agents = append(f.agents, agent)
	if f.inUseErr != nil {
		return nil, f.inUseErr
	}
	return f.inUse, nil
}

func (f *fakeLoginSignIns) EndLoginSignIns(context.Context, domain.MemberID) error {
	return f.endErr
}

func (f *fakeLoginSignIns) RunningLoginSignIn(domain.MemberID, string) *protocol.AgentLoginSignIn {
	return nil
}

func (f *fakeLoginSignIns) DefaultSignIn(context.Context, domain.MemberID, string) (bool, string) {
	return false, ""
}

func (f *fakeLoginSignIns) AddedLoginsRefusal(context.Context, domain.MemberID, string) string {
	return f.addedRefused
}

func (f *fakeLoginSignIns) ReconcileLogins(_ context.Context, member domain.MemberID) error {
	f.reconciled = append(f.reconciled, member)
	return f.reconcileErr
}

// A removal refused for a login in use names the owner's own sessions,
// queued subsessions included, but only counts teammates' sessions.
func TestRemovingALoginInUseNamesTheOwnersSessionsAndCountsTheRest(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	_, bo := addMember(t, e.testEnv, "Bo", domain.RoleCollaborator, false)
	e.srv.cfg.LoginSignIns = &fakeLoginSignIns{inUse: map[domain.RunID]domain.MemberID{
		e.run.ID: e.member.ID, "run-queuedchild": e.member.ID, "run-teammate000": bo.ID,
	}}
	_, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginRemove, protocol.AgentLoginParams{Agent: "claude", LoginID: "lgn-work000000"})
	own := []string{string(e.run.ID), "run-queuedchild"}
	slices.Sort(own)
	want := `login "work" is in use by your sessions ` + strings.Join(own, ", ") + ` (they hold it until they end and their sandboxes are removed) and 1 of your teammates' sessions`
	if perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, want) {
		t.Fatalf("removal of a login in use: %v; want %q", perr, want)
	}
}

// When the scheduler cannot read a kept session container's record, a
// removal and a check refuse with its reason alone, nothing added: the
// scheduler leaves the record's path, which names a session, to its log
// (TestLoginInUseFailsClosedOnAnUnreadSession).
func TestAnUnreadKeptRecordRefusesARemovalAndACheckWithItsReasonAlone(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	const reason = "the server could not read the record of a kept session container, so that container may still mount this login; the server reads its records again every hour, and the server's operator, whose log names the file, repairs or removes it if this persists"
	seam := &fakeLoginSignIns{inUseErr: errors.New(reason)}
	e.srv.cfg.LoginSignIns = seam
	for _, p := range []struct {
		method string
		params protocol.AgentLoginParams
	}{
		{protocol.MethodAgentLoginRemove, protocol.AgentLoginParams{Agent: "claude", LoginID: "lgn-work000000"}},
		{protocol.MethodAgentLoginCheck, protocol.AgentLoginParams{Agent: "claude"}},
	} {
		if _, perr := e.call(t, e.member.ID, p.method, p.params); perr == nil || perr.Message != reason {
			t.Fatalf("%s with an unread kept record: %v; want only %q", p.method, perr, reason)
		}
	}
	if len(seam.volumes) != 0 {
		t.Fatalf("the refused removal removed %v", seam.volumes)
	}
}

// agent.login.check asks about the default login, which a run records as
// "", and refuses while sessions use it in the words a removal uses; with
// none it answers. The member has no added login: the check needs none.
func TestCheckingTheDefaultLoginNamesTheSessionsOnIt(t *testing.T) {
	e := newLoginEnv(t)
	_, bo := addMember(t, e.testEnv, "Bo", domain.RoleCollaborator, false)
	seam := &fakeLoginSignIns{inUse: map[domain.RunID]domain.MemberID{e.run.ID: e.member.ID, "run-queuedchild": e.member.ID, "run-teammate000": bo.ID}}
	e.srv.cfg.LoginSignIns = seam
	_, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginCheck, protocol.AgentLoginParams{Agent: "claude"})
	own := []string{string(e.run.ID), "run-queuedchild"}
	slices.Sort(own)
	want := `your default login is in use by your sessions ` + strings.Join(own, ", ") + ` (they hold it until they end and their sandboxes are removed) and 1 of your teammates' sessions (ask their owners to end them), and signing it in again rewrites the files they sign in with; sign it in again once no session uses it`
	if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want {
		t.Fatalf("check with sessions on the default login: %v; want %q", perr, want)
	}
	if len(seam.asked) != 1 || seam.asked[0] != (domain.Account{Member: e.member.ID}) || seam.agents[0] != "claude" {
		t.Fatalf("LoginInUse was asked about %v for %v; want only %s's default login for claude", seam.asked, seam.agents, e.member.ID)
	}
	seam.inUse = map[domain.RunID]domain.MemberID{"run-teammate000": bo.ID}
	if _, perr = e.call(t, e.member.ID, protocol.MethodAgentLoginCheck, protocol.AgentLoginParams{Agent: "claude"}); perr == nil || strings.Contains(perr.Message, "run-teammate000") || !strings.HasPrefix(perr.Message, "your default login is in use by 1 of your teammates' sessions") {
		t.Fatalf("check with a teammate's session on the default login: %v; want it counted, not named", perr)
	}
	seam.inUse = nil
	if _, perr = e.call(t, e.member.ID, protocol.MethodAgentLoginCheck, protocol.AgentLoginParams{Agent: "claude"}); perr != nil {
		t.Fatalf("check with no session on the default login: %v", perr)
	}
}

// Removing a login removes the volume its sessions' mounts came from
// before its directory and row; a volume the runtime will not remove keeps
// the login, so the removal can be asked again.
func TestRemovingALoginRemovesItsVolume(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	signIns := &fakeLoginSignIns{volumeErr: errors.New("volume is in use")}
	e.srv.cfg.LoginSignIns = signIns
	params := protocol.AgentLoginParams{Agent: "claude", LoginID: "lgn-work000000"}
	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginRemove, params); perr == nil || !strings.Contains(perr.Message, "volume is in use") {
		t.Fatalf("removal whose volume stays: %v; want refused with the runtime's error", perr)
	}
	if _, ids := e.list(t, e.member.ID); !strings.Contains(ids, "lgn-work000000") {
		t.Fatalf("logins after the refused removal = %s; want work kept", ids)
	}
	signIns.volumeErr = nil
	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginRemove, params); perr != nil {
		t.Fatal(perr)
	}
	if !slices.Equal(signIns.volumes, []domain.LoginID{"lgn-work000000", "lgn-work000000"}) {
		t.Fatalf("volumes removed = %v; want work's, once per attempt", signIns.volumes)
	}
	// Under the lock a sign-in again swaps files in, so the swap finds the
	// login whole or gone.
	attempt := "lock " + string(e.member.ID) + ",volume,unlock"
	if got := strings.Join(signIns.steps, ","); got != attempt+","+attempt {
		t.Fatalf("removal steps = %s; want each attempt under the member's logins' lock", got)
	}
}

func TestRelaunchRejectsAnotherMembersAddedLogin(t *testing.T) {
	e := newLoginEnv(t)
	ctx := context.Background()
	_, grace := addMember(t, e.testEnv, "Grace", domain.RoleCollaborator, false)
	e.seed(t, grace.ID, "lgn-work000000", "work", "grace@work.example.test")
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: grace.ID, AccountLogin: "lgn-work000000",
		Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/run-login"}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.UpdateRunStatus(ctx, run.ID, domain.RunMerged, "closed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	_, perr := e.call(t, e.member.ID, protocol.MethodRunRelaunch, protocol.RunIDParams{RunID: string(run.ID)})
	if perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("relaunch on a foreign login = %v; want denied", perr)
	}
	if calls := e.runs.Calls(); len(calls) != 0 {
		t.Fatalf("scheduler calls after the refused relaunch = %v; want none", calls)
	}
}

// Removing a member removes each of their logins with its Docker volume,
// and keeps the directory of one whose volume stays, so the next start
// finds and removes both.
func TestMemberRemovalRemovesEachLoginWithItsVolume(t *testing.T) {
	for _, volumeStays := range []bool{false, true} {
		e := newLoginEnv(t)
		asSuperAdmin(t, e.testEnv)
		_, bob := addMember(t, e.testEnv, "Bob", domain.RoleCollaborator, false)
		e.seed(t, bob.ID, "lgn-work000000", "work", "bob@work.example.test")
		signIns := &fakeLoginSignIns{}
		if volumeStays {
			signIns.reconcileErr = errors.New("login lgn-work000000: volume is in use")
		}
		e.srv.cfg.LoginSignIns = signIns
		if err := controlClient(t, e.testEnv).Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(bob.ID)}, nil); err != nil {
			t.Fatalf("member.remove: %v", err)
		}
		if !slices.Equal(signIns.reconciled, []domain.MemberID{bob.ID}) {
			t.Fatalf("logins reconciled for %v; want Bob's, which removes each with its volume", signIns.reconciled)
		}
		dir, _ := e.logins.Path(bob.ID, "claude", "lgn-work000000")
		if _, err := os.Lstat(dir); volumeStays != (err == nil) {
			t.Fatalf("volume stays %v: Bob's login directory: %v", volumeStays, err)
		}
	}
}

// Removing a member whose sign-in could not be ended keeps that sign-in's
// login directory for the next start, and removes every other login of the
// member now rather than keeping them all.
func TestMemberRemovalThatCannotEndASignInStillRemovesTheOtherLogins(t *testing.T) {
	e := newLoginEnv(t)
	asSuperAdmin(t, e.testEnv)
	_, bob := addMember(t, e.testEnv, "Bob", domain.RoleCollaborator, false)
	e.seed(t, bob.ID, "lgn-work000000", "work", "bob@work.example.test")
	signIns := &fakeLoginSignIns{endErr: errors.New("test: destroy unavailable")}
	e.srv.cfg.LoginSignIns = signIns
	if err := controlClient(t, e.testEnv).Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(bob.ID)}, nil); err != nil {
		t.Fatalf("member.remove: %v", err)
	}
	if len(signIns.reconciled) != 1 || signIns.reconciled[0] != bob.ID {
		t.Fatalf("logins reconciled for %v; want Bob's, whose other logins go now", signIns.reconciled)
	}
	dir, _ := e.logins.Path(bob.ID, "claude", "lgn-work000000")
	if _, err := os.Lstat(dir); err != nil {
		t.Fatalf("Bob's login directory before reconcile: %v; want it left to reconcile, not removed whole", err)
	}
}

// A launch that names no login chooses its start again under the
// authorization mutex, so a login that stopped serving while its usage was
// read is not kept.
func TestAnUnnamedStartIsChosenAgainUnderTheMutex(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	e.runs.mu.Lock()
	e.runs.startLogins = []domain.LoginID{"lgn-work000000", ""}
	e.runs.mu.Unlock()
	if _, perr := e.call(t, e.member.ID, protocol.MethodRunLaunch, protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Task: "t", Harness: "claude"}); perr != nil {
		t.Fatalf("run.launch: %v", perr)
	}
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	if n := len(e.runs.launchOptions); n != 1 || e.runs.launchOptions[0].AccountLogin != "" {
		t.Fatalf("launches = %+v; want one on the login chosen under the mutex, the default", e.runs.launchOptions)
	}
}

// usageByLogin reads each login's used share of its Claude five-hour
// window.
type usageByLogin map[domain.Account]float64

func (u usageByLogin) Read(ctx context.Context, member domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(member), refresh)
}

func (u usageByLogin) ReadLogin(_ context.Context, account domain.Account, _ bool) ([]quota.Provider, error) {
	resets := time.Now().Add(time.Hour)
	return []quota.Provider{{Provider: "claude", Status: "ok", Windows: []quota.Window{{ID: "five_hour", UsedPercent: u[account], ResetsAt: &resets}}}}, nil
}

func TestOnlyAnExplicitLoginOverridesThePlanLimit(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-work000000", "work", "")
	for _, named := range []string{"", "default", "lgn-work000000"} {
		if _, perr := e.call(t, e.member.ID, protocol.MethodRunLaunch, protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Task: "t", Harness: "claude", Login: named}); perr != nil {
			t.Fatal(perr)
		}
	}
	got := e.runs.LaunchOptions()
	if len(got) != 3 || got[0].NamedLogin || !got[1].NamedLogin || !got[2].NamedLogin || got[1].AccountLogin != "" || got[2].AccountLogin != "lgn-work000000" {
		t.Fatalf("automatic, named default and named added launches: %+v", got)
	}
	params, err := json.Marshal(protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Task: "t", Harness: "claude", Login: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := e.srv.Local(e.member.ID).Call(domain.WithVia(t.Context(), "app"), protocol.MethodRunLaunch, params); perr != nil {
		t.Fatal(perr)
	}
	if got = e.runs.LaunchOptions(); len(got) != 4 || got[3].NamedLogin || got[3].LoginOwner {
		t.Fatal("a relayed request got the owner's login controls")
	}
	ctx := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: e.member.ID})
	params, err = json.Marshal(protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Task: "t", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := e.srv.dispatch(ctx, e.member.ID, protocol.MethodRunLaunch, params); perr != nil {
		t.Fatal(perr)
	}
	if got = e.runs.LaunchOptions(); len(got) != 5 || !got[4].LoginOwner || got[4].NamedLogin {
		t.Fatal("tailnet owner should see the refusal without overriding it")
	}
}

func TestExhaustedLoginIsNotRotatedToSpare(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	e.seed(t, e.member.ID, "lgn-spare00000", "spare", "ada@spare.example.test")
	if err := e.db.SetAgentLoginAutomatic(context.Background(), e.member.ID, "claude", "lgn-work000000", false); err != nil {
		t.Fatal(err)
	}
	installUsageStub(e.testEnv, usageByLogin{
		{Member: e.member.ID, Login: "lgn-work000000"}: 10, domain.AccountOf(e.member.ID): 100, {Member: e.member.ID, Login: "lgn-spare00000"}: 20,
	})
	e.runs.mu.Lock()
	e.runs.startLogins = []domain.LoginID{"lgn-work000000", ""}
	e.runs.mu.Unlock()
	if _, perr := e.call(t, e.member.ID, protocol.MethodRunLaunch, protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Task: "t", Harness: "claude"}); perr != nil {
		t.Fatalf("run.launch: %v", perr)
	}
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	if n := len(e.runs.launchOptions); n != 1 || e.runs.launchOptions[0].AccountLogin != "" {
		t.Fatalf("launches = %+v; want one on the spent default chosen under the mutex", e.runs.launchOptions)
	}
}

func TestPerUseLoginIsNotReplacedByOneWithUsageLeft(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-console000", "console", "ada@console.example.test")
	installUsageStub(e.testEnv, usageByLogin{domain.AccountOf(e.member.ID): 10})
	e.runs.mu.Lock()
	e.runs.startLogins = []domain.LoginID{"lgn-console000", "lgn-console000"}
	e.runs.perUse = map[domain.LoginID]bool{"lgn-console000": true}
	e.runs.mu.Unlock()
	for _, named := range []string{"", "lgn-console000"} {
		if _, perr := e.call(t, e.member.ID, protocol.MethodRunLaunch, protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Task: "t", Harness: "claude", Login: named}); perr != nil {
			t.Fatalf("run.launch naming %q: %v", named, perr)
		}
	}
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	if n := len(e.runs.launchOptions); n != 2 || e.runs.launchOptions[0].AccountLogin != "lgn-console000" || e.runs.launchOptions[1].AccountLogin != "lgn-console000" {
		t.Fatalf("launches = %+v; want both on console", e.runs.launchOptions)
	}
}

// A launch that names an added login where a workspace variable signs the
// agent in is refused with the reason, never moved to another login.
func TestANamedLoginAVariableWouldPayForIsRefused(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	e.runs.mu.Lock()
	e.runs.environmentPays = true
	e.runs.mu.Unlock()
	_, perr := e.call(t, e.member.ID, protocol.MethodRunLaunch, protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Task: "t", Harness: "claude", Login: "lgn-work000000"})
	if perr == nil || perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, "login lgn-work000000 would not pay") {
		t.Fatalf("run.launch naming work where a variable pays: %v; want refused with the reason", perr)
	}
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	if len(e.runs.launchOptions) != 0 {
		t.Fatalf("launches = %+v; want none", e.runs.launchOptions)
	}
}

func TestALoginSwitchNeedsItsValue(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	for _, tc := range []struct{ method, params string }{
		{protocol.MethodAgentLoginAutomatic, `{"agent":"claude","login_id":"lgn-work000000"}`},
		{protocol.MethodAgentLoginAutomatic, `{"agent":"claude","login_id":"lgn-work000000","automatic":null}`},
		{protocol.MethodAgentLoginUseAtLimit, `{"agent":"claude","login_id":"lgn-work000000"}`},
		{protocol.MethodAgentLoginUseAtLimit, `{"agent":"claude","login_id":"lgn-work000000","use_at_limit":null}`},
		{protocol.MethodAgentLoginUseAtLimit, `{"agent":"claude","use_at_limit":false}`},
		{protocol.MethodAgentLoginUseAtLimit, `{"agent":"claude","login_id":"lgn-work000000","use_at_limit":false,"account_member_id":"other"}`},
		{protocol.MethodAgentLoginUseAtLimit, `{"agent":"codex","login_id":"default","use_at_limit":false}`},
	} {
		if _, perr := e.srv.dispatch(context.Background(), e.member.ID, tc.method, json.RawMessage(tc.params)); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Errorf("%s %s: %v; want invalid params", tc.method, tc.params, perr)
		}
	}
	if out, _ := e.list(t, e.member.ID); !out.Logins[1].Automatic || out.Logins[1].UseAtLimit == nil || !*out.Logins[1].UseAtLimit {
		t.Fatal("refused requests changed a login setting")
	}
}

func TestAgentLoginUseAtLimit(t *testing.T) {
	e := newLoginEnv(t)
	member := e.member.ID
	const method = protocol.MethodAgentLoginUseAtLimit
	home := homeOf(t, e.srv.cfg.Homes, member)
	writeFixture(t, home, signinfile.ClaudeFile, `{"claudeAiOauth":{"accessToken":"fixture"}}`)
	set := func(id string, on bool) {
		t.Helper()
		if _, perr := e.call(t, member, method, protocol.AgentLoginUseAtLimitParams{Agent: "claude", LoginID: id, UseAtLimit: &on}); perr != nil {
			t.Fatal(perr)
		}
	}
	check := func(want ...bool) {
		t.Helper()
		out, _ := e.list(t, member)
		if len(out.Logins) != len(want) {
			t.Fatalf("got %d logins, want %d", len(out.Logins), len(want))
		}
		for i, login := range out.Logins {
			if !login.Automatic || login.UseAtLimit == nil || *login.UseAtLimit != want[i] {
				t.Errorf("%s: want automatic on and use_at_limit=%v", login.Name, want[i])
			}
		}
	}
	check(true)
	set("default", false)
	check(false)
	e.seed(t, member, "lgn-work000000", "work", "ada@work.example.test")
	check(false, true)
	set("lgn-work000000", false)
	set("default", true)
	check(true, false)

	ctx := domain.WithVia(t.Context(), "app")
	if _, perr := e.srv.Local(member).Call(ctx, method, json.RawMessage(`{"agent":"claude","login_id":"default","use_at_limit":false}`)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("relayed change: %v", perr)
	}
	if raw, perr := e.srv.AssistantLocal(member).Call(t.Context(), protocol.MethodAgentLoginList, signInParams[protocol.MethodAgentLoginList]); perr != nil || strings.Contains(string(raw), "use_at_limit") {
		t.Fatalf("assistant login list: %v, want no use_at_limit field", perr)
	}
	check(true, false)
}

func TestAgentLoginUseAtLimitRequiresClaudeSubscription(t *testing.T) {
	e := newLoginEnv(t)
	member := e.member.ID
	params := protocol.AgentLoginUseAtLimitParams{Agent: "claude", LoginID: "default", UseAtLimit: new(false)}
	for _, kind := range []string{"", memberhome.LoginAPIKey} {
		if kind == memberhome.LoginAPIKey {
			writeFixture(t, homeOf(t, e.srv.cfg.Homes, member), ".claude.json", `{"primaryApiKey":"fixture"}`)
		}
		if out, raw := e.list(t, member); out.Logins[0].Kind != kind || strings.Contains(raw, "use_at_limit") {
			t.Fatalf("want kind %q without use_at_limit", kind)
		}
		if _, perr := e.call(t, member, protocol.MethodAgentLoginUseAtLimit, params); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Errorf("change for kind %q: %v", kind, perr)
		}
	}
}

func TestAgentLoginListReportsModelRefusals(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	e.seed(t, e.member.ID, "lgn-spare00000", "spare", "ada@spare.example.test")
	work := domain.Account{Member: e.member.ID, Login: "lgn-work000000"}
	usage := &vendorUsage{used: 100}
	installUsageStub(e.testEnv, usage)
	t.Cleanup(func() { fallback.ForgetRunOuts(e.member.ID, "claude") })
	at := time.Now().Add(-time.Minute).Truncate(time.Second)
	fallback.NoteModelRunOut(work, "fable", nil, at)
	out, raw := e.list(t, e.member.ID)
	if held := out.Logins[1].ModelRefusals["fable"]; held.KnownReset || !held.Until.Equal(at.Add(30*time.Minute)) || len(out.Logins[2].ModelRefusals) != 0 {
		t.Fatalf("want a temporary Fable refusal on work alone, got %s", raw)
	}
	if n := usage.reads; n != 0 {
		t.Fatalf("the list read the vendor's usage %d times; want none", n)
	}
}

// vendorUsage answers every login with one used share, read now, and counts
// the reads.
type vendorUsage struct {
	used  float64
	reads int
}

func (u *vendorUsage) Read(ctx context.Context, member domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(member), refresh)
}

func (u *vendorUsage) ReadLogin(context.Context, domain.Account, bool) ([]quota.Provider, error) {
	u.reads++
	return []quota.Provider{{Provider: "claude", Status: "ok", CheckedAt: time.Now(), Windows: []quota.Window{{ID: "five_hour", UsedPercent: u.used}}}}, nil
}

func TestRemovingALoginForgetsItsModelRefusals(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	work := domain.Account{Member: e.member.ID, Login: "lgn-work000000"}
	fallback.NoteModelRunOut(work, "opus", nil, time.Now())
	t.Cleanup(func() { fallback.ForgetRunOuts(e.member.ID, "claude") })
	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginRemove, protocol.AgentLoginParams{Agent: "claude", LoginID: "lgn-work000000"}); perr != nil {
		t.Fatal(perr)
	}
	if held := fallback.ModelRefusals(work); len(held) != 0 {
		t.Fatalf("removed login retains model refusals: %v", held)
	}
}

func TestNamedCodexProtocol(t *testing.T) {
	e := newLoginEnv(t)
	ctx := t.Context()
	member := e.member.ID
	_, other := addMember(t, e.testEnv, "Other", domain.RoleCollaborator, false)
	sign := &signInSeam{}
	e.srv.cfg.LoginSignIns = sign
	add := protocol.AgentLoginAddParams{Agent: "codex", Name: "work"}
	if _, perr := e.call(t, member, protocol.MethodAgentLoginAdd, add); perr != nil || sign.running == nil || sign.running.Name != add.Name {
		t.Fatalf("Codex sign-in: %v", perr)
	}
	const id = "lgn-work000000"
	dir, err := e.logins.Add(member, "codex", id)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, dir, ".codex/auth.json", `{"OPENAI_API_KEY":"invented"}`)
	identity, err := e.logins.Inspect(member, "codex", id)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.logins.Settle(member, "codex", id, identity); err != nil {
		t.Fatal(err)
	}
	row, err := e.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: member, Agent: "codex", Name: "work", ID: id, Automatic: true, CreatedAt: time.Now()}, "")
	if err != nil || row.Automatic {
		t.Fatalf("explicit-only at creation: %v", err)
	}
	params := protocol.AgentLoginParams{Agent: "codex", LoginID: id}
	raw, perr := e.call(t, member, protocol.MethodAgentLoginList, protocol.AgentLoginParams{Agent: "codex"})
	var list protocol.AgentLoginListResult
	if perr != nil || json.Unmarshal(raw, &list) != nil || len(list.Logins) != 2 || !list.Logins[1].PerUse || list.Logins[1].Kind != "api_key" || list.Logins[1].Automatic || list.Logins[1].Problem != "" || strings.Contains(string(raw), "invented") {
		t.Fatal("wrong Codex billing, state or disclosure")
	}
	request := protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Harness: "codex", Task: "test", Login: id}
	type legacy struct{ RunController }
	if _, launchErr := launchWithOptions(ctx, legacy{e.runs}, e.ws.ID, member, member, "test", "codex", domain.LaunchTUI, domain.LaunchOptions{AccountLogin: id}); !errors.Is(launchErr, errLaunchOptionsUnsupported) {
		t.Fatal("controller without launch options dropped named login")
	}
	body, _ := json.Marshal(request)
	if _, callErr := e.srv.AssistantLocal(member).Call(ctx, protocol.MethodRunLaunch, body); callErr == nil {
		t.Fatal("assistant selected a named Codex login")
	}
	for _, method := range []string{protocol.MethodAgentLoginAutomatic, protocol.MethodAgentLoginOrder} {
		if _, perr = e.call(t, member, method, map[string]any{"agent": "codex", "login_id": id, "automatic": true, "login_ids": []string{"default", id}}); perr == nil {
			t.Fatal(method)
		}
	}
	for _, bad := range []protocol.AgentLoginAddParams{{Agent: "codex", Name: "work", Console: true}, {Agent: "codex", Replace: "default"}} {
		if _, perr = e.call(t, member, protocol.MethodAgentLoginAdd, bad); perr == nil {
			t.Fatal("invalid add accepted")
		}
	}
	stub := &loginUsageStub{}
	installUsageStub(e.testEnv, stub)
	usage := protocol.AccountUsageParams{Login: id}
	if _, perr = e.call(t, member, protocol.MethodAccountUsage, usage); perr != nil || len(stub.read) != 1 || stub.read[0].Login != id {
		t.Fatal("usage did not select the login")
	}
	usage.AccountMemberID = string(member)
	if _, perr = e.call(t, other.ID, protocol.MethodAccountUsage, usage); perr == nil || len(stub.read) != 1 {
		t.Fatal("read another member's login")
	}
	if _, perr = e.call(t, other.ID, protocol.MethodAgentLoginRemove, params); perr == nil {
		t.Fatal("foreign removal")
	}
	if _, perr = e.call(t, other.ID, protocol.MethodRunLaunch, request); perr == nil {
		t.Fatal("foreign launch")
	}
	request.AccountMemberID = string(member)
	if _, perr = e.call(t, other.ID, protocol.MethodRunLaunch, request); perr == nil {
		t.Fatal("shared launch")
	}
	request.Permission = "isolated"
	if _, perr = e.call(t, member, protocol.MethodRunLaunch, request); perr == nil {
		t.Fatal("isolated launch")
	}
	request.Permission = ""
	request.FallbackAccountMemberIDs = []string{string(other.ID)}
	if _, perr = e.call(t, member, protocol.MethodRunLaunch, request); perr == nil {
		t.Fatal("fallback launch")
	}
	request.FallbackAccountMemberIDs = nil
	if _, perr = e.call(t, member, protocol.MethodRunLaunch, request); perr != nil {
		t.Fatal(perr)
	}
	request.Login = ""
	if _, perr = e.call(t, member, protocol.MethodRunLaunch, request); perr != nil {
		t.Fatal(perr)
	}
	e.runs.mu.Lock()
	launches := slices.Clone(e.runs.launchOptions)
	e.runs.mu.Unlock()
	if len(launches) != 2 || launches[0].AccountLogin != id || launches[1].AccountLogin != "" {
		t.Fatal("launch selection")
	}
	e.srv.cfg.LoginSignIns = &fakeLoginSignIns{inUse: map[domain.RunID]domain.MemberID{e.run.ID: member}}
	if _, perr = e.call(t, member, protocol.MethodAgentLoginRemove, params); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatal("removed busy login")
	}
	e.srv.cfg.LoginSignIns = &fakeLoginSignIns{}
	if _, perr = e.call(t, member, protocol.MethodAgentLoginRemove, params); perr != nil {
		t.Fatal(perr)
	}
	if _, err = os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatal("removed login remains")
	}
}
