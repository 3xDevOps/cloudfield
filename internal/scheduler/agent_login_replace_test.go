package scheduler

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const againLoginFile = `{"claudeAiOauth":{"accessToken":"test-access-again","refreshToken":"test-refresh-again","expiresAt":4102444800000,"subscriptionType":"max"}}`

// signInDir is the login directory of the sign-in whose container spec is.
func (e *signInEnv) signInDir(t *testing.T, spec runtime.Spec) string {
	t.Helper()
	dir, err := e.logins.Path(e.member.ID, "claude", domain.LoginID(strings.TrimPrefix(spec.Name, "login-")))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// saving is a stand-in sign-in that saves a subscription login of email in
// org, or a keyless Console one when console is set.
func (e *signInEnv) saving(t *testing.T, email, org string, console bool) func(runtime.Spec) {
	return func(spec runtime.Spec) {
		dir := e.signInDir(t, spec)
		if console {
			writeHomeFile(t, dir, "anthropic/configs/default.json", `{"authentication":{"type":"user_oauth"}}`)
			writeHomeFile(t, dir, "anthropic/credentials/default.json", `{"access_token":"test-console-again","refresh_token":"test-console-refresh-again","expires_at":4102444800}`)
		} else {
			writeHomeFile(t, dir, memberhome.LoginCredentials, againLoginFile)
		}
		if email != "" {
			writeHomeFile(t, dir, memberhome.LoginConfig, cachedAccount(email, org))
		}
	}
}

// addWork adds a subscription login named work of ada@work.example.test in
// org-work, or of an account Claude Code did not record when anonymous.
func (e *signInEnv) addWork(t *testing.T, anonymous bool) domain.AgentLogin {
	t.Helper()
	_, login, err := e.signIn(t, "work", func(spec runtime.Spec) {
		dir := e.signInDir(t, spec)
		writeHomeFile(t, dir, memberhome.LoginCredentials, addedLoginFile)
		if !anonymous {
			writeHomeFile(t, dir, memberhome.LoginConfig, cachedAccount("ada@work.example.test", "org-work"))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return login
}

// replace signs login in again with a stand-in that runs save.
func (e *signInEnv) replace(t *testing.T, login domain.LoginID, save func(runtime.Spec)) (domain.LoginID, domain.AgentLogin, error) {
	t.Helper()
	id, err := e.sched.BeginLoginReplace(t.Context(), e.member.ID, "claude", login, e.console, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.runSignIn(t, id, save)
	return id, got, err
}

// snapshot is every entry below a login's directory: its kind, inode and
// content.
func (e *signInEnv) snapshot(t *testing.T, id domain.LoginID) map[string]string {
	t.Helper()
	dir, err := e.logins.Path(e.member.ID, "claude", id)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	if err := filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		entry := fmt.Sprintf("%v inode %d", info.Mode(), info.Sys().(*syscall.Stat_t).Ino)
		if d.Type().IsRegular() {
			body, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			entry += " " + string(body)
		}
		out[strings.TrimPrefix(name, dir)] = entry
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func (e *signInEnv) wantUntouched(t *testing.T, id domain.LoginID, before map[string]string) {
	t.Helper()
	if after := e.snapshot(t, id); !maps.Equal(after, before) {
		t.Fatalf("login %s after = %v; want it byte for byte as before, %v", id, after, before)
	}
}

func (e *signInEnv) wantGone(t *testing.T, id domain.LoginID) {
	t.Helper()
	dir, err := e.logins.Path(e.member.ID, "claude", id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the sign-in's directory %s: %v; want it gone", id, err)
	}
}

// Sign in again keeps the login's id and every change made to its row
// while the sign-in ran: the sign-in's files are renamed over the login's,
// so a file a session opened before keeps what it held, and the sign-in's
// own directory goes. The account it signs in to is the login's own, which
// the check for an account already added lets through.
func TestSignInAgainReplacesTheLoginInPlace(t *testing.T) {
	e := newSignInEnv(t)
	ctx := t.Context()
	work := e.addWork(t, false)
	dir, err := e.logins.Path(e.member.ID, "claude", work.ID)
	if err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(filepath.Join(dir, memberhome.LoginCredentials))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	var reported []domain.AgentLogin
	id, err := e.sched.BeginLoginReplace(ctx, e.member.ID, "claude", work.ID, false, func(l domain.AgentLogin) { reported = append(reported, l) })
	if err != nil {
		t.Fatal(err)
	}
	if running := e.sched.RunningLoginSignIn(e.member.ID, "claude"); running == nil || running.LoginID != string(id) || running.Replaces != string(work.ID) || running.Name != "work" || id == work.ID {
		t.Fatalf("running sign-in = %+v; want its own id, replacing %s", running, work.ID)
	}
	save := e.saving(t, "ada@work.example.test", "org-work", false)
	login, err := e.runSignIn(t, id, func(spec runtime.Spec) {
		if renameErr := e.db.RenameAgentLogin(ctx, e.member.ID, "claude", work.ID, "job"); renameErr != nil {
			t.Error(renameErr)
		}
		if autoErr := e.db.SetAgentLoginAutomatic(ctx, e.member.ID, "claude", work.ID, false); autoErr != nil {
			t.Error(autoErr)
		}
		if orderErr := e.db.OrderAgentLogins(ctx, e.member.ID, "claude", []domain.LoginID{work.ID, domain.DefaultLogin}); orderErr != nil {
			t.Error(orderErr)
		}
		save(spec)
	})
	if err != nil {
		t.Fatal(err)
	}
	if login.ID != work.ID || login.Name != "job" || login.Automatic || login.Position != 0 {
		t.Fatalf("login = %+v; want %s as renamed, automatic off, first", login, work.ID)
	}
	if len(reported) != 1 || reported[0].ID != work.ID {
		t.Fatalf("reported %+v; want %s once", reported, work.ID)
	}
	logins, err := e.db.ListAgentLogins(ctx, e.member.ID, "claude")
	if err != nil || len(logins) != 2 || logins[0].ID != work.ID || logins[0].Name != "job" || logins[0].Automatic {
		t.Fatalf("logins = %+v, %v; want job first, automatic off, and default", logins, err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, memberhome.LoginCredentials)); string(data) != againLoginFile {
		t.Fatalf("credentials after = %s; want the new sign-in's", data)
	}
	kept := make([]byte, 512)
	n, _ := held.ReadAt(kept, 0)
	if string(kept[:n]) != addedLoginFile {
		t.Fatalf("the file a session held = %s; want what it held before", kept[:n])
	}
	identity, err := e.logins.Identity(e.member.ID, "claude", work.ID)
	if err != nil || identity.Plan != "max" || identity.Email != "ada@work.example.test" {
		t.Fatalf("identity = %+v, %v", identity, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if strings.Join(names, ",") != "anthropic,credentials.json,identity.json" {
		t.Fatalf("the login's directory holds %v; want the three entries alone", names)
	}
	e.wantGone(t, id)
	if err := e.sched.CancelLoginSignIn(ctx, e.member.ID, "claude", id); !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), `signed your login "job" in again`) {
		t.Fatalf("cancel after it finished = %v; want it to say the login was signed in again", err)
	}
	// Before recovery the server cannot know no container mounts the old
	// profile, so it is kept; removing the login removes it too.
	if _, err := os.Lstat(dir + ".replaced"); err != nil {
		t.Fatalf("the old profile before recovery: %v; want it kept", err)
	}
	if err := e.logins.Remove(e.member.ID, "claude", work.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir + ".replaced"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the old profile after the login was removed: %v; want it gone", err)
	}
}

// A sign-in of another kind, or of another account the login recorded, is
// refused in words that name both and say to add it as a new login, and the
// login is left as it was.
func TestSignInAgainRefusesAnotherKindOrAccount(t *testing.T) {
	e := newSignInEnv(t)
	work := e.addWork(t, false)
	before := e.snapshot(t, work.ID)
	for _, tc := range []struct {
		name string
		save func(runtime.Spec)
		want string
	}{
		{"console", e.saving(t, "ada@work.example.test", "org-work", true),
			`this sign-in is a console login and your login "work" was added as a subscription login, so it was not signed in again; add it as a new login`},
		{"another account", e.saving(t, "ada@other.example.test", "org-other", false),
			`this sign-in is ada@other.example.test in organisation Test Org, not ada@work.example.test in organisation Test Org, the account your login "work" holds, so it was not signed in again; add it as a new login`},
		{"no account", e.saving(t, "", "", false),
			`this sign-in is an account Claude Code recorded no email or organisation of, not ada@work.example.test in organisation Test Org, the account your login "work" holds`},
	} {
		id, _, err := e.replace(t, work.ID, tc.save)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v; want %q", tc.name, err, tc.want)
		}
		e.wantUntouched(t, work.ID, before)
		e.wantGone(t, id)
	}
}

// Signing a login in again runs the sign-in of the kind it recorded: a
// Console login runs the Console sign-in though the client, older than
// console, asked for none, and a Console sign-in asked for a subscription
// login is refused before anything runs.
func TestSignInAgainRunsTheKindTheLoginRecorded(t *testing.T) {
	e := newSignInEnv(t)
	e.console = true
	_, api, err := e.signIn(t, "api", e.saving(t, "ada@api.example.test", "org-api", true))
	if err != nil {
		t.Fatal(err)
	}
	id, err := e.sched.BeginLoginReplace(t.Context(), e.member.ID, "claude", api.ID, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runSignIn(t, id, e.saving(t, "ada@api.example.test", "org-api", true)); err != nil {
		t.Fatalf("signing the Console login in again without console: %v; want the Console sign-in run and kept", err)
	}

	e.console = false
	work := e.addWork(t, false)
	if _, err := e.sched.BeginLoginReplace(t.Context(), e.member.ID, "claude", work.ID, true, nil); !errors.Is(err, ErrNoConsoleSignIn) ||
		err.Error() != `no Anthropic Console sign-in: your login "work" is a subscription login, so it signs in again with a subscription; add an Anthropic Console login as a new login` {
		t.Fatalf("a Console sign-in again of a subscription login = %v; want it refused", err)
	}
}

func TestSignInAgainOfALoginWithNoRecordedAccount(t *testing.T) {
	e := newSignInEnv(t)
	work := e.addWork(t, true)
	before := e.snapshot(t, work.ID)
	if _, _, err := e.replace(t, work.ID, e.saving(t, "ada@example.test", "org-default", false)); err == nil ||
		err.Error() != `this sign-in is the account and organisation your login "default" is signed in to, so your login "work" was not signed in again; sign in to the account it holds` {
		t.Fatalf("signing work in again as the default login's account: %v; want refused", err)
	}
	e.wantUntouched(t, work.ID, before)
	_, login, err := e.replace(t, work.ID, e.saving(t, "ada@work.example.test", "org-work", false))
	if err != nil {
		t.Fatal(err)
	}
	logins, listErr := e.db.ListAgentLogins(t.Context(), e.member.ID, "claude")
	if listErr != nil || len(logins) != 2 || login.ID != work.ID {
		t.Fatalf("login = %+v, logins = %+v, %v; want work signed in again", login, logins, listErr)
	}
	if identity, err := e.logins.Identity(e.member.ID, "claude", work.ID); err != nil || identity.Email != "ada@work.example.test" {
		t.Fatalf("identity = %+v, %v; want the new sign-in's account", identity, err)
	}
}

// A sign-in again that is cancelled, before its terminal opened or after it
// saved a login, or that saved nothing, leaves the login byte for byte as
// it was and removes only its own directory.
func TestSignInAgainThatDoesNotFinishLeavesTheLogin(t *testing.T) {
	e := newSignInEnv(t)
	ctx := t.Context()
	work := e.addWork(t, false)
	before := e.snapshot(t, work.ID)
	cancelled := func(id domain.LoginID) {
		t.Helper()
		if err := e.sched.CancelLoginSignIn(ctx, e.member.ID, "claude", id); err != nil {
			t.Fatal(err)
		}
		if _, err := e.sched.LoginSignInResult(ctx, e.member.ID, "claude", id); err == nil || err.Error() != "the sign-in was cancelled; nothing was added" {
			t.Fatalf("result = %v; want cancelled", err)
		}
		e.wantUntouched(t, work.ID, before)
		e.wantGone(t, id)
	}

	unopened, err := e.sched.BeginLoginReplace(ctx, e.member.ID, "claude", work.ID, false, func(domain.AgentLogin) { t.Error("a cancelled sign-in reported the login signed in again") })
	if err != nil {
		t.Fatal(err)
	}
	cancelled(unopened)

	running, err := e.sched.BeginLoginReplace(ctx, e.member.ID, "claude", work.ID, false, func(domain.AgentLogin) { t.Error("a cancelled sign-in reported the login signed in again") })
	if err != nil {
		t.Fatal(err)
	}
	_, saved := e.startSaving(t, running)
	<-saved
	cancelled(running)

	empty, _, err := e.replace(t, work.ID, func(runtime.Spec) {})
	if err == nil || !strings.Contains(err.Error(), "before Claude Code saved a login") {
		t.Fatalf("a sign-in that saved nothing: %v", err)
	}
	e.wantUntouched(t, work.ID, before)
	e.wantGone(t, empty)
}

// A login removed while its sign-in again runs is not recreated: the
// replace waits for a removal holding the logins' lock, then finds the
// login gone, adds nothing and removes its own directory.
func TestSignInAgainOfALoginRemovedMeanwhileAddsNothing(t *testing.T) {
	e := newSignInEnv(t)
	ctx := t.Context()
	work := e.addWork(t, false)
	id, err := e.sched.BeginLoginReplace(ctx, e.member.ID, "claude", work.ID, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Taken once the sign-in's container runs: building its mounts takes
	// the lock too.
	var unlock func()
	result, saved := make(chan error, 1), make(chan struct{})
	save := e.saving(t, "ada@work.example.test", "org-work", false)
	go func() {
		_, err := e.runSignIn(t, id, func(spec runtime.Spec) {
			save(spec)
			unlock = e.sched.LockLogins(e.member.ID)
			close(saved)
		})
		result <- err
	}()
	<-saved
	select {
	case err := <-result:
		unlock()
		t.Fatalf("the sign-in ended while its member's logins were locked: %v", err)
	case <-time.After(2 * time.Second):
	}
	if err := e.logins.Remove(e.member.ID, "claude", work.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.db.DeleteAgentLogin(ctx, e.member.ID, "claude", work.ID); err != nil {
		t.Fatal(err)
	}
	unlock()
	if err := <-result; err == nil || err.Error() != "login work was removed while you signed in; nothing was added" {
		t.Fatalf("result = %v; want the login removed", err)
	}
	e.wantGone(t, work.ID)
	e.wantGone(t, id)
	if logins, _ := e.db.ListAgentLogins(ctx, e.member.ID, "claude"); slices.ContainsFunc(logins, func(l domain.AgentLogin) bool { return l.ID.Added() }) {
		t.Fatalf("logins = %+v; want no added login", logins)
	}
}

// A member signs only their own login in again.
func TestSignInAgainOfAnotherMembersLoginIsNotFound(t *testing.T) {
	e := newSignInEnv(t)
	work := e.addWork(t, false)
	other := &domain.Member{DisplayName: "Bo", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.BeginLoginReplace(t.Context(), other.ID, "claude", work.ID, false, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another member signing work in again: %v; want not found", err)
	}
	if _, err := e.sched.BeginLoginReplace(t.Context(), e.member.ID, "claude", domain.DefaultLogin, false, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("signing the default login in again here: %v; want not found", err)
	}
}

// Building a session's mounts of a login waits for its owner's logins'
// lock, which a replace holds while it swaps the files.
func TestMountsOfAnAddedLoginWaitForItsLock(t *testing.T) {
	e := newPersonalLoginEnv(t)
	work := e.addLogin(t, e.member.ID, "lgn-work000000", "work", workLogin)
	profile, err := e.sched.addedLoginProfile(t.Context(), e.member.ID, e.member.ID, "claude")
	if err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{ID: "run-lock", MemberID: e.member.ID, AccountMemberID: work.Member, AccountLogin: work.Login, Harness: "claude"}
	unlock := e.sched.LockLogins(work.Member)
	built := make(chan error, 1)
	go func() {
		_, err := e.sched.addedLoginMounts(run, e.member.ID, profile, "/root", map[string]string{}, EnvironmentPurposeRun, false)
		built <- err
	}()
	select {
	case err := <-built:
		unlock()
		t.Fatalf("mounts were built while the logins were locked: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	unlock()
	if err := <-built; err != nil {
		t.Fatal(err)
	}
}

// The profile directory a sign-in again moved out of a login is kept beside
// it, never read as a login, while a session may still mount it, and goes
// at the first reconcile once none may.
func TestSignInAgainKeepsTheOldProfileWhileTheLoginIsInUse(t *testing.T) {
	e := newSignInEnv(t)
	ctx := t.Context()
	work := e.addWork(t, false)
	dir, err := e.logins.Path(e.member.ID, "claude", work.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, dir, "anthropic/marker", "test-old-profile")
	startScheduler(t, e.sched)
	waitFor(t, "recovery", func() bool {
		select {
		case <-e.sched.recoveryReady:
			return true
		default:
			return false
		}
	})
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.member.ID, AccountLogin: work.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err = e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	id, _, err := e.replace(t, work.ID, e.saving(t, "ada@work.example.test", "org-work", false))
	if err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(dir+".replaced", string(id), "marker")
	keptNow := func() bool {
		t.Helper()
		data, readErr := os.ReadFile(kept)
		if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
			t.Fatal(readErr)
		}
		return string(data) == "test-old-profile"
	}
	if !keptNow() {
		t.Fatal("the old profile is not kept while a session is on the login")
	}
	if _, err := os.Lstat(filepath.Join(dir, "anthropic", "marker")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the login's own profile after = %v; want the new sign-in's", err)
	}
	if stored, err := e.logins.List(e.member.ID); err != nil || len(stored) != 1 || stored[0].ID != work.ID {
		t.Fatalf("login directories = %+v, %v; want work alone", stored, err)
	}
	if err := e.sched.ReconcileLogins(ctx, e.member.ID); err != nil || !keptNow() {
		t.Fatalf("after a reconcile while the session runs: %v, kept %v; want it kept", err, keptNow())
	}
	ended := time.Now()
	if _, err := e.db.UpdateRunStatus(ctx, run.ID, domain.RunCompleted, "", "", nil, &ended); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReconcileLogins(ctx, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir + ".replaced"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("what was kept, once no session is on the login: %v; want it gone", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, memberhome.LoginCredentials)); err != nil || string(data) != againLoginFile {
		t.Fatalf("the login after = %s, %v; want it signed in again", data, err)
	}
}

// On a server that runs sessions as VMs, which read a login by path, Sign
// in again gives the login the sign-in's directory and leaves the one a
// session on it mounted as it was, so that session cannot write its old
// sign-in over the new one; the old directory goes at the first reconcile
// once no session is on the login.
func TestSignInAgainOnSessionVMsGivesTheLoginANewDirectory(t *testing.T) {
	e := newSignInEnv(t)
	ctx := t.Context()
	work := e.addWork(t, false)
	e.sched.cfg.Runtime = vmFakeRuntime{e.rt}
	old, err := e.logins.Path(e.member.ID, "claude", work.ID)
	if err != nil {
		t.Fatal(err)
	}
	startScheduler(t, e.sched)
	waitFor(t, "recovery", func() bool {
		select {
		case <-e.sched.recoveryReady:
			return true
		default:
			return false
		}
	})
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.member.ID, AccountLogin: work.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err = e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	id, again, err := e.replace(t, work.ID, e.saving(t, "ada@work.example.test", "org-work", false))
	if err != nil || again.ID != work.ID {
		t.Fatalf("sign in again on session VMs = %+v, %v; want work signed in again", again, err)
	}
	now, err := e.logins.Path(e.member.ID, "claude", work.ID)
	if err != nil || now == old {
		t.Fatalf("the login's directory after = %s, %v; want a new one", now, err)
	}
	if data, err := os.ReadFile(filepath.Join(now, memberhome.LoginCredentials)); err != nil || string(data) != againLoginFile {
		t.Fatalf("the login after = %s, %v; want it signed in again", data, err)
	}
	oldNow := func() string {
		t.Helper()
		data, readErr := os.ReadFile(filepath.Join(old, memberhome.LoginCredentials))
		if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
			t.Fatal(readErr)
		}
		return string(data)
	}
	if oldNow() != addedLoginFile {
		t.Fatal("the directory the session mounted changed while it runs")
	}
	e.wantGone(t, id)
	if stored, err := e.logins.List(e.member.ID); err != nil || len(stored) != 1 || stored[0].ID != work.ID {
		t.Fatalf("login directories = %+v, %v; want work alone", stored, err)
	}
	if err := e.sched.ReconcileLogins(ctx, e.member.ID); err != nil || oldNow() != addedLoginFile {
		t.Fatalf("after a reconcile while the session runs: %v; want the old directory kept", err)
	}
	// A sign-in again holds the member's logins lock while Renew names the
	// new directory, so a reconcile waits for it before telling old from new.
	// Taken before the session ends, the lock also holds back the reconcile
	// the sign-in's end may still be running.
	unlock := e.sched.LockLogins(e.member.ID)
	ended := time.Now()
	if _, err := e.db.UpdateRunStatus(ctx, run.ID, domain.RunCompleted, "", "", nil, &ended); err != nil {
		unlock()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.sched.ReconcileLogins(ctx, e.member.ID) }()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("a reconcile finished while a sign-in held the logins lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if oldNow() != addedLoginFile {
		t.Fatal("a reconcile removed the old directory while a sign-in held the logins lock")
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(old); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the old directory once no session is on the login: %v; want it gone", err)
	}
	if data, err := os.ReadFile(filepath.Join(now, memberhome.LoginCredentials)); err != nil || string(data) != againLoginFile {
		t.Fatalf("the login after the reconcile = %s, %v", data, err)
	}

}

// A login signed in again on a server with session VMs gets a new directory
// at every later sign-in again on containers too: a VM that outlived the
// server's switch to containers may still serve the current one.
func TestSignInAgainOnContainersKeepsARenewedLoginsDirectory(t *testing.T) {
	e := newSignInEnv(t)
	ctx := t.Context()
	work := e.addWork(t, false)
	const vmSignIn domain.LoginID = "lgn-vmsign00000"
	// The work sign-in's reconcile may still run and would remove a
	// directory with no row; a real sign-in again holds this lock until
	// Renew has moved its directory in.
	err := func() error {
		defer e.sched.LockLogins(e.member.ID)()
		dir, err := e.logins.Add(e.member.ID, "claude", vmSignIn)
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(dir, memberhome.LoginCredentials), []byte(againLoginFile), 0o600); err != nil {
			return err
		}
		base, err := e.logins.Path(e.member.ID, "claude", work.ID)
		if err != nil {
			return err
		}
		identity, err := os.ReadFile(filepath.Join(base, "identity.json"))
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(dir, "identity.json"), identity, 0o600); err != nil {
			return err
		}
		return e.logins.Renew(e.member.ID, "claude", vmSignIn, work.ID)
	}()
	if err != nil {
		t.Fatal(err)
	}
	served, err := e.logins.Path(e.member.ID, "claude", work.ID)
	if err != nil {
		t.Fatal(err)
	}
	startScheduler(t, e.sched)
	waitFor(t, "recovery", func() bool {
		select {
		case <-e.sched.recoveryReady:
			return true
		default:
			return false
		}
	})
	outlived := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.member.ID, AccountLogin: work.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err = e.db.CreateRun(ctx, outlived); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.replace(t, work.ID, e.saving(t, "ada@work.example.test", "org-work", false)); err != nil {
		t.Fatalf("sign in again on containers: %v", err)
	}
	if latest, pathErr := e.logins.Path(e.member.ID, "claude", work.ID); pathErr != nil || latest == served {
		t.Fatalf("the login's directory after a sign-in again on containers = %s, %v; want a new one", latest, pathErr)
	}
	if data, readErr := os.ReadFile(filepath.Join(served, memberhome.LoginCredentials)); readErr != nil || string(data) != againLoginFile {
		t.Fatalf("the directory a VM may still serve holds %s, %v after a sign-in again on containers; want it as it was", data, readErr)
	}
}

func TestFirstRenewalAfterSwitchingToContainers(t *testing.T) {
	e := newSignInEnv(t)
	e.sched.cfg.DataDir = t.TempDir()
	if err := os.Mkdir(filepath.Join(e.sched.cfg.DataDir, "vm"), 0o700); err != nil {
		t.Fatal(err)
	}
	work := e.addWork(t, false)
	served, err := e.logins.Path(e.member.ID, "claude", work.ID)
	if err != nil {
		t.Fatal(err)
	}
	sign, _, err := e.replace(t, work.ID, e.saving(t, "ada@work.example.test", "org-work", false))
	if err != nil {
		t.Fatal(err)
	}
	temporary, err := e.logins.Path(e.member.ID, "claude", sign)
	if err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	removed := slices.Contains(e.rt.removedVolumes, temporary)
	e.rt.mu.Unlock()
	if !removed {
		t.Fatal("temporary sign-in volume survived renewal")
	}
	if data, err := os.ReadFile(filepath.Join(served, memberhome.LoginCredentials)); err != nil || string(data) != addedLoginFile {
		t.Fatalf("credentials served to the old VM changed after renewal: %v", err)
	}
	if err := os.WriteFile(filepath.Join(served, memberhome.LoginCredentials), []byte("old VM refresh"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := e.logins.ReadCredential(e.member.ID, "claude", work.ID, 4096); err != nil || string(data) != againLoginFile {
		t.Fatalf("old VM refresh changed the new sign-in: %v", err)
	}
}
