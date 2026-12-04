package scheduler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	defaultLoginFile = `{"claudeAiOauth":{"accessToken":"test-access-default","refreshToken":"test-refresh-default","expiresAt":4102444800000,"subscriptionType":"pro"}}`
	addedLoginFile   = `{"claudeAiOauth":{"accessToken":"test-access-two","refreshToken":"test-refresh-two","expiresAt":4102444800000,"subscriptionType":"max"}}`
)

func cachedAccount(email, org string) string {
	return `{"numStartups":3,"oauthAccount":{"emailAddress":"` + email + `","organizationUuid":"` + org + `","organizationName":"Test Org"}}`
}

// signInAttachment is the terminal of a stand-in for the agent's sign-in
// command: what it saves is written by the test, and closing it ends the
// command.
type signInAttachment struct {
	pr *io.PipeReader
	pw *io.PipeWriter
}

func newSignInAttachment() *signInAttachment {
	pr, pw := io.Pipe()
	return &signInAttachment{pr: pr, pw: pw}
}

func (a *signInAttachment) Stdin() io.WriteCloser                    { return nopWriteCloser{io.Discard} }
func (a *signInAttachment) Stdout() io.Reader                        { return a.pr }
func (a *signInAttachment) Stderr() io.Reader                        { return bytes.NewReader(nil) }
func (a *signInAttachment) Resize(context.Context, uint, uint) error { return nil }
func (a *signInAttachment) Close() error                             { return a.pw.Close() }

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

type signInEnv struct {
	*testEnv
	logins *memberhome.Logins
	home   string
	// console: the sign-ins it begins choose the Anthropic Console.
	console bool
}

func newSignInEnv(t *testing.T) *signInEnv {
	t.Helper()
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) { c.Logins = logins })
	home, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, home, ".claude/.credentials.json", defaultLoginFile)
	writeHomeFile(t, home, ".claude.json", cachedAccount("ada@example.test", "org-default"))
	return &signInEnv{testEnv: e, logins: logins, home: home}
}

// signIn runs a sign-in of a login named name, chosen for shares, whose
// stand-in command, given the container's spec, saves what save writes, and
// returns its result.
func (e *signInEnv) signIn(t *testing.T, name string, save func(spec runtime.Spec)) (domain.LoginID, domain.AgentLogin, error) {
	t.Helper()
	return e.signInChoosing(t, name, true, save)
}

// signInChoosing is signIn with shared the choice the add carried.
func (e *signInEnv) signInChoosing(t *testing.T, name string, shared bool, save func(spec runtime.Spec)) (domain.LoginID, domain.AgentLogin, error) {
	t.Helper()
	ctx := t.Context()
	id, err := e.sched.BeginLoginSignIn(ctx, e.member.ID, "claude", name, shared, e.console, nil)
	if err != nil {
		t.Fatal(err)
	}
	login, err := e.runSignIn(t, id, save)
	return id, login, err
}

// runSignIn runs the reserved sign-in id as signIn does and returns its
// result.
func (e *signInEnv) runSignIn(t *testing.T, id domain.LoginID, save func(spec runtime.Spec)) (domain.AgentLogin, error) {
	t.Helper()
	ctx := t.Context()
	att := newSignInAttachment()
	e.rt.mu.Lock()
	e.rt.execTTYHook = func(_ context.Context, cid runtime.ID, argv []string, _ string, _, _ uint) (runtime.Attachment, error) {
		want := []string{"claude", "auth", "login"}
		if e.console {
			want = append(want, "--console")
		}
		if !slices.Equal(argv, want) {
			t.Errorf("sign-in argv = %q; want %q", argv, want)
		}
		if running := e.sched.RunningLoginSignIn(e.member.ID, "claude"); running == nil || running.Console != e.console {
			t.Errorf("the running sign-in = %+v; want it to say console %v", running, e.console)
		}
		c, getErr := e.rt.get(cid)
		if getErr != nil {
			return nil, getErr
		}
		go func() {
			save(c.spec)
			_ = att.pw.Close()
		}()
		return att, nil
	}
	e.rt.mu.Unlock()
	if _, err := e.sched.StartLoginSignIn(ctx, e.member.ID, id, 80, 24); err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return e.sched.LoginSignInResult(waitCtx, e.member.ID, "claude", id)
}

// hostPathAt is the host path mounted at the home-relative rel.
func hostPathAt(t *testing.T, spec runtime.Spec, rel string) string {
	t.Helper()
	target := path.Join(spec.Env["HOME"], rel)
	for _, m := range spec.Mounts {
		if m.ContainerPath == target {
			if m.Subpath != "" {
				return filepath.Join(m.HostPath, m.Subpath)
			}
			return m.HostPath
		}
	}
	t.Fatalf("nothing mounted at %s; mounts %+v", target, spec.Mounts)
	return ""
}

// A sign-in runs the agent's own command in a container of its own whose
// three login stores are the new login's directory, and adds the login it
// saved. The default login's files are never written, and nothing of the
// login reaches the result.
func TestSignInAddsTheLoginItSavedAndTouchesNoOtherLogin(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "test-server-key")
	e := newSignInEnv(t)
	var dir string
	id, login, err := e.signIn(t, "work", func(spec runtime.Spec) {
		var pathErr error
		dir, pathErr = e.logins.Path(e.member.ID, "claude", domain.LoginID(strings.TrimPrefix(spec.Name, "login-")))
		if pathErr != nil {
			t.Error(pathErr)
			return
		}
		for rel, want := range map[string]string{
			".claude/.credentials.json": filepath.Join(dir, memberhome.LoginCredentials),
			".config/anthropic":         filepath.Join(dir, memberhome.LoginAnthropic),
			".claude/.claude.json":      filepath.Join(dir, memberhome.LoginConfig),
			".claude/backups":           filepath.Join(dir, memberhome.LoginBackups),
		} {
			if got := hostPathAt(t, spec, rel); got != want {
				t.Errorf("~/%s is mounted from %s; want %s", rel, got, want)
			}
		}
		for _, m := range spec.Mounts {
			if strings.HasPrefix(m.HostPath, e.logins.Root()) && !strings.HasPrefix(m.HostPath, dir) {
				t.Errorf("the sign-in mounts %s, another login's", m.HostPath)
			}
		}
		if spec.Env["CLAUDE_CONFIG_DIR"] != path.Join(spec.Env["HOME"], ".claude") || spec.Env["ANTHROPIC_CONFIG_DIR"] != path.Join(spec.Env["HOME"], ".config/anthropic") {
			t.Errorf("env CLAUDE_CONFIG_DIR %q ANTHROPIC_CONFIG_DIR %q; want both at the mounted stores", spec.Env["CLAUDE_CONFIG_DIR"], spec.Env["ANTHROPIC_CONFIG_DIR"])
		}
		if key, ok := spec.Env["ANTHROPIC_API_KEY"]; !ok || key != "" || spec.Sudo {
			t.Errorf("the sign-in container has ANTHROPIC_API_KEY %q (set %v) and sudo %v; want it set empty, over any image ENV, and no sudo", key, ok, spec.Sudo)
		}
		for _, m := range spec.Mounts {
			if m.ContainerPath == "/aether-cache" {
				t.Error("the sign-in container mounts a cache pool")
			}
			if m.ContainerPath == path.Join(spec.Env["HOME"], ".claude.json") && !m.ReadOnly {
				t.Error("the home's ~/.claude.json is writable in the sign-in container")
			}
		}
		config, readErr := os.ReadFile(filepath.Join(dir, memberhome.LoginConfig))
		if readErr != nil || strings.Contains(string(config), "oauthAccount") {
			t.Errorf("the sign-in's configuration copy = %s, %v; want the member's without the account", config, readErr)
		}
		writeHomeFile(t, dir, memberhome.LoginCredentials, addedLoginFile)
		writeHomeFile(t, dir, memberhome.LoginConfig, cachedAccount("ada@work.example.test", "org-work"))
		writeHomeFile(t, dir, "backups/.claude.json.backup", cachedAccount("ada@work.example.test", "org-work"))
	})
	if err != nil {
		t.Fatal(err)
	}
	if login.ID != id || login.Name != "work" || !login.Automatic || !login.Shared {
		t.Fatalf("login = %+v; want work, automatic and shared", login)
	}
	logins, err := e.db.ListAgentLogins(t.Context(), e.member.ID, "claude")
	if err != nil || len(logins) != 2 || logins[0].ID != domain.DefaultLogin || logins[1].ID != id {
		t.Fatalf("logins = %+v, %v; want default then work", logins, err)
	}
	identity, err := e.logins.Identity(e.member.ID, "claude", id)
	if err != nil || identity != (memberhome.LoginIdentity{Kind: memberhome.LoginSubscription, Plan: "max", Email: "ada@work.example.test", OrganizationID: "org-work", OrganizationName: "Test Org"}) {
		t.Fatalf("identity = %+v, %v", identity, err)
	}
	for _, gone := range []string{memberhome.LoginConfig, memberhome.LoginBackups} {
		if _, err := os.Lstat(filepath.Join(dir, gone)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s after the sign-in: %v; want it gone", gone, err)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(e.home, ".claude/.credentials.json")); string(data) != defaultLoginFile {
		t.Fatalf("the default login after the sign-in = %s; want it untouched", data)
	}
	if e.rt.byName("login-"+string(id)) != nil {
		t.Fatal("the sign-in's container outlived it")
	}
}

// signInWithSlowReconcile signs a login in for a member who has a login
// directory no row names, which the reconcile after the sign-in removes. It
// returns once that reconcile is removing the directory's volume, where it
// stays until release is closed; cancelled is closed if its context ends
// first.
func signInWithSlowReconcile(t *testing.T) (e *signInEnv, orphan string, release, cancelled chan struct{}) {
	t.Helper()
	e = newSignInEnv(t)
	orphan, err := e.logins.Add(e.member.ID, "claude", "lgn-orphan0000")
	if err != nil {
		t.Fatal(err)
	}
	reconciling, release, cancelled := make(chan struct{}), make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	e.rt.mu.Lock()
	e.rt.removeVolumeHook = func(ctx context.Context) {
		close(reconciling)
		select {
		case <-ctx.Done():
			close(cancelled)
			<-release
		case <-release:
		}
	}
	e.rt.mu.Unlock()
	if _, _, err = e.signIn(t, "work", func(spec runtime.Spec) {
		dir, pathErr := e.logins.Path(e.member.ID, "claude", domain.LoginID(strings.TrimPrefix(spec.Name, "login-")))
		if pathErr != nil {
			t.Error(pathErr)
			return
		}
		writeHomeFile(t, dir, memberhome.LoginCredentials, addedLoginFile)
		writeHomeFile(t, dir, memberhome.LoginConfig, cachedAccount("ada@work.example.test", "org-work"))
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reconciling:
	case <-time.After(10 * time.Second):
		t.Fatal("the sign-in's reconcile never reached the orphaned login")
	}
	return e, orphan, release, cancelled
}

// A sign-in's result does not wait for the reconcile that follows it, which
// still removes the member's login directories no row names.
func TestSignInResultComesBeforeItsReconcile(t *testing.T) {
	_, orphan, release, _ := signInWithSlowReconcile(t)
	if _, err := os.Lstat(orphan); err != nil {
		t.Fatalf("the orphaned login directory while its reconcile is held: %v; want it there, the result having come first", err)
	}
	close(release)
	waitFor(t, "the reconcile removing the orphaned login directory", func() bool {
		_, err := os.Lstat(orphan)
		return errors.Is(err, fs.ErrNotExist)
	})
}

// Close cancels the reconcile a finished sign-in started and waits for it,
// so nothing of the sign-in works on the store once Close has returned.
func TestCloseWaitsForAFinishedSignInsReconcile(t *testing.T) {
	e, _, release, cancelled := signInWithSlowReconcile(t)
	closed := make(chan struct{})
	go func() {
		_ = e.sched.Close()
		close(closed)
	}()
	select {
	case <-cancelled:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not cancel the sign-in's reconcile")
	}
	select {
	case <-closed:
		t.Fatal("Close returned while the sign-in's reconcile was running")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return once the reconcile ended")
	}
}

// A sign-in that saved a Console API key, saved nothing, or signed in to the
// account of a login the member already has adds no login and leaves no
// directory.
func TestSignInRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		save func(dir string)
		want string
	}{
		{"api key", func(dir string) {
			writeHomeFile(t, dir, memberhome.LoginConfig, `{"primaryApiKey":"test-not-a-key"}`)
		}, "Console API key"},
		{"nothing", func(string) {}, "before Claude Code saved a login"},
		{"same account as the default", func(dir string) {
			writeHomeFile(t, dir, memberhome.LoginCredentials, addedLoginFile)
			writeHomeFile(t, dir, memberhome.LoginConfig, cachedAccount("ada@example.test", "org-default"))
		}, `your login "default"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSignInEnv(t)
			id, _, err := e.signIn(t, "work", func(spec runtime.Spec) {
				dir, _ := e.logins.Path(e.member.ID, "claude", domain.LoginID(strings.TrimPrefix(spec.Name, "login-")))
				tc.save(dir)
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "test-not-a-key") || strings.Contains(err.Error(), "test-access") {
				t.Fatalf("sign-in error = %v; want one naming %q and quoting no credential", err, tc.want)
			}
			dir, _ := e.logins.Path(e.member.ID, "claude", id)
			if _, statErr := os.Lstat(dir); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("the refused login's directory: %v; want it removed", statErr)
			}
			if logins, listErr := e.db.ListAgentLogins(t.Context(), e.member.ID, "claude"); listErr != nil || len(logins) != 0 {
				t.Fatalf("logins after a refused sign-in = %+v, %v; want no row", logins, listErr)
			}
		})
	}
}

// A sign-in another member reserved cannot be started or read by this one.
func TestSignInIsTheMembersOwn(t *testing.T) {
	e := newSignInEnv(t)
	id, err := e.sched.BeginLoginSignIn(t.Context(), e.member.ID, "claude", "work", true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.StartLoginSignIn(t.Context(), "mem-other", id, 80, 24); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another member starting the sign-in: %v; want not found", err)
	}
	if _, err := e.sched.LoginSignInResult(t.Context(), "mem-other", "claude", id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another member reading the result: %v; want not found", err)
	}
	if _, err := e.sched.BeginLoginSignIn(t.Context(), e.member.ID, "codex", "work", true, false, nil); !errors.Is(err, ErrNoAddedLogins) {
		t.Fatalf("an added Codex login: %v; want ErrNoAddedLogins", err)
	}
}

// A server that runs sessions as VMs adds logins as Docker does, but says
// Sign in again cannot run, and refuses it with those words before it
// reserves a sign-in or makes a login's directory; Docker says nothing.
func TestSessionVMsRefuseSignInAgainBeforeReservingIt(t *testing.T) {
	e := newSignInEnv(t)
	if refusal := e.sched.AddedLoginsRefusal(t.Context(), e.member.ID, "claude"); refusal != "" {
		t.Fatalf("refusal on Docker sessions = %q; want none", refusal)
	}
	if refusal := e.sched.LoginReplaceRefusal(t.Context(), e.member.ID, "claude"); refusal != "" {
		t.Fatalf("Sign in again refusal on Docker sessions = %q; want none", refusal)
	}
	if refusal := e.sched.AddedLoginsRefusal(t.Context(), e.member.ID, "codex"); refusal != ErrNoAddedLogins.Error() {
		t.Fatalf("refusal of an added Codex login = %q; want %q", refusal, ErrNoAddedLogins)
	}
	if refusal := e.sched.LoginReplaceRefusal(t.Context(), e.member.ID, "codex"); refusal != ErrNoAddedLogins.Error() {
		t.Fatalf("Sign in again refusal of a Codex login = %q; want the added logins' %q", refusal, ErrNoAddedLogins)
	}
	work := e.addWork(t, false)
	dir, err := e.logins.Path(e.member.ID, "claude", work.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.sched.cfg.Runtime = vmFakeRuntime{e.rt}
	if refusal := e.sched.AddedLoginsRefusal(t.Context(), e.member.ID, "claude"); refusal != "" {
		t.Fatalf("refusal of added logins on session VMs = %q; want none", refusal)
	}
	want := "sign in again in place is not available on a server that runs sessions as VMs yet: a session running on the login could write its old sign-in over the new one; remove the login and add it again"
	if refusal := e.sched.LoginReplaceRefusal(t.Context(), e.member.ID, "claude"); refusal != want {
		t.Fatalf("Sign in again refusal on session VMs = %q; want %q", refusal, want)
	}
	if _, err = e.sched.BeginLoginReplace(t.Context(), e.member.ID, "claude", work.ID, false, nil); !errors.Is(err, ErrReplaceOnVMs) || err.Error() != "scheduler: "+want {
		t.Fatalf("a sign-in again on session VMs: %v; want %q", err, want)
	}
	if running := e.sched.RunningLoginSignIn(e.member.ID, "claude"); running != nil {
		t.Fatalf("a refused sign-in is running: %+v", running)
	}
	entries, err := os.ReadDir(filepath.Dir(dir))
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(dir) {
		t.Fatalf("login directories after the refusals = %v, %v; want only %s", entries, err, work.ID)
	}
}

// A member who adds no login gets no row and no file from a launch, and a
// server restart's reconciliation creates none either.
func TestAMemberWithoutAddedLoginsGetsNoRowOrFile(t *testing.T) {
	e := newSignInEnv(t)
	run, _ := e.launchFake(t, "work")
	if run.AccountLogin != "" {
		t.Fatalf("run account login = %q; want the default login", run.AccountLogin)
	}
	if err := e.sched.ReconcileLogins(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(e.logins.Root()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("logins root after a launch: %v; want none created", err)
	}
	if logins, err := e.db.ListAgentLogins(t.Context(), e.member.ID, "claude"); err != nil || len(logins) != 0 {
		t.Fatalf("logins after a launch = %+v, %v; want no row", logins, err)
	}
}

// At start a login directory with no row, left by a sign-in the server
// stopped during, goes; one with a row stays.
func TestReconcileRemovesOnlyLoginsWithoutARow(t *testing.T) {
	e := newSignInEnv(t)
	// The kept login is added without a sign-in, whose own reconcile would
	// run beside this test's.
	const kept = domain.LoginID("lgn-kept000000")
	if _, err := e.logins.Add(e.member.ID, "claude", kept); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.AddAgentLogin(t.Context(), domain.AgentLogin{MemberID: e.member.ID, Agent: "claude", ID: kept, Name: "work", Shared: true, CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	orphan, err := e.logins.Add(e.member.ID, "claude", "lgn-orphan0000")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReconcileLogins(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(orphan); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("orphan login directory: %v; want it removed", err)
	}
	keptDir, _ := e.logins.Path(e.member.ID, "claude", kept)
	if _, err := os.Lstat(keptDir); err != nil {
		t.Fatalf("added login's directory: %v; want it kept", err)
	}
}

// A member runs one sign-in at a time, and one that ended frees its name at
// once: a new sign-in under it starts.
func TestASignInThatEndedFreesItsName(t *testing.T) {
	e := newSignInEnv(t)
	pending, err := e.sched.BeginLoginSignIn(t.Context(), e.member.ID, "claude", "other", true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.BeginLoginSignIn(t.Context(), e.member.ID, "claude", "work", true, false, nil); !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), `"other" (`+string(pending)+`)`) {
		t.Fatalf("a second sign-in while one is pending: %v; want a conflict naming the pending one and its id", err)
	}
	if err := e.sched.EndLoginSignIns(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.signIn(t, "work", func(runtime.Spec) {}); err == nil || !strings.Contains(err.Error(), "before Claude Code saved a login") {
		t.Fatalf("an empty sign-in: %v", err)
	}
	if _, err := e.sched.BeginLoginSignIn(t.Context(), e.member.ID, "claude", "work", true, false, nil); err != nil {
		t.Fatalf("a sign-in under the name of one that ended: %v", err)
	}
}

// When the sign-in's container cannot be removed, nothing is added and its
// directory stays, so the next start finds the container by it; a later
// reconcile removes both once the container goes.
func TestASignInWhoseContainerStaysAddsNothing(t *testing.T) {
	e := newSignInEnv(t)
	removeErr := errors.New("test: destroy unavailable")
	var dir string
	id, _, err := e.signIn(t, "work", func(spec runtime.Spec) {
		dir, _ = e.logins.Path(e.member.ID, "claude", domain.LoginID(strings.TrimPrefix(spec.Name, "login-")))
		writeHomeFile(t, dir, memberhome.LoginCredentials, addedLoginFile)
		writeHomeFile(t, dir, memberhome.LoginConfig, cachedAccount("ada@work.example.test", "org-work"))
		e.rt.mu.Lock()
		e.rt.destroyErr = removeErr
		e.rt.mu.Unlock()
	})
	if err == nil || !strings.Contains(err.Error(), "could not be removed") {
		t.Fatalf("sign-in error = %v; want the kept container named", err)
	}
	if logins, _ := e.db.ListAgentLogins(t.Context(), e.member.ID, "claude"); len(logins) != 0 {
		t.Fatalf("logins = %+v; want none added", logins)
	}
	if _, statErr := os.Lstat(dir); statErr != nil {
		t.Fatalf("the directory of a sign-in whose container lives: %v; want it kept", statErr)
	}
	if err := e.sched.ReconcileLogins(t.Context(), ""); err == nil {
		t.Fatal("reconcile reported nothing while the container stays")
	}
	if _, statErr := os.Lstat(dir); statErr != nil {
		t.Fatalf("after a failed reconcile the directory: %v; want it kept", statErr)
	}
	e.rt.mu.Lock()
	e.rt.destroyErr = nil
	e.rt.mu.Unlock()
	if err := e.sched.ReconcileLogins(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Lstat(dir); !errors.Is(statErr, fs.ErrNotExist) || e.rt.byName("login-"+string(id)) != nil {
		t.Fatalf("after the container went: directory %v; want both gone", statErr)
	}
}

// A sign-in that ends after its member was removed adds nothing.
func TestASignInOfARemovedMemberAddsNothing(t *testing.T) {
	e := newSignInEnv(t)
	_, _, err := e.signIn(t, "work", func(spec runtime.Spec) {
		dir, _ := e.logins.Path(e.member.ID, "claude", domain.LoginID(strings.TrimPrefix(spec.Name, "login-")))
		writeHomeFile(t, dir, memberhome.LoginCredentials, addedLoginFile)
		writeHomeFile(t, dir, memberhome.LoginConfig, cachedAccount("ada@work.example.test", "org-work"))
		if delErr := e.db.DeleteMember(t.Context(), e.member.ID, ""); delErr != nil {
			t.Error(delErr)
		}
	})
	if err == nil || !strings.Contains(err.Error(), "removed or merged") {
		t.Fatalf("sign-in error = %v; want the member gone", err)
	}
}

// A sign-in whose login id already has a directory removes nothing of it.
func TestASignInNeverRemovesADirectoryItDidNotCreate(t *testing.T) {
	e := newSignInEnv(t)
	id, err := e.sched.BeginLoginSignIn(t.Context(), e.member.ID, "claude", "work", true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := e.logins.Add(e.member.ID, "claude", id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.StartLoginSignIn(t.Context(), e.member.ID, id, 80, 24); err == nil {
		t.Fatal("a sign-in over an existing directory started")
	}
	if _, err := os.Lstat(dir); err != nil {
		t.Fatalf("the existing directory: %v; want it kept", err)
	}
}

// The duplicate check fails closed: a login whose identity cannot be read
// refuses the sign-in rather than letting a duplicate in.
func TestTheDuplicateCheckFailsClosed(t *testing.T) {
	e := newSignInEnv(t)
	first, _, err := e.signIn(t, "work", func(spec runtime.Spec) {
		dir, _ := e.logins.Path(e.member.ID, "claude", domain.LoginID(strings.TrimPrefix(spec.Name, "login-")))
		writeHomeFile(t, dir, memberhome.LoginCredentials, addedLoginFile)
		writeHomeFile(t, dir, memberhome.LoginConfig, cachedAccount("ada@work.example.test", "org-work"))
	})
	if err != nil {
		t.Fatal(err)
	}
	firstDir, _ := e.logins.Path(e.member.ID, "claude", first)
	writeHomeFile(t, firstDir, "identity.json", "{torn")
	_, _, err = e.signIn(t, "spare", func(spec runtime.Spec) {
		dir, _ := e.logins.Path(e.member.ID, "claude", domain.LoginID(strings.TrimPrefix(spec.Name, "login-")))
		writeHomeFile(t, dir, memberhome.LoginCredentials, addedLoginFile)
		writeHomeFile(t, dir, memberhome.LoginConfig, cachedAccount("ada@spare.example.test", "org-spare"))
	})
	if err == nil || !strings.Contains(err.Error(), `your login "work" could not be read`) {
		t.Fatalf("sign-in with an unreadable login beside it: %v; want refused", err)
	}
}

// A sign-in whose member was removed before its terminal opened recreates
// neither a home nor a login directory.
func TestASignInOfAMemberRemovedBeforeItStartsMakesNothing(t *testing.T) {
	e := newSignInEnv(t)
	other := &domain.Member{DisplayName: "Bo", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	id, err := e.sched.BeginLoginSignIn(t.Context(), other.ID, "claude", "work", true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.DeleteMember(t.Context(), other.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.StartLoginSignIn(t.Context(), other.ID, id, 80, 24); err == nil {
		t.Fatal("the sign-in of a removed member started")
	}
	dir, _ := e.logins.Path(other.ID, "claude", id)
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the removed member's login directory: %v; want none", err)
	}
	if has, err := e.cfg.Homes.HasHome(other.ID); err != nil || has {
		t.Fatalf("the removed member's home exists = %v, %v; want none", has, err)
	}
}

// A sign-in whose member is removed after its start read the member, while
// its container is made, stops before the sign-in command runs and leaves
// no login directory.
func TestASignInOfAMemberRemovedWhileItStartsRunsNothing(t *testing.T) {
	e := newSignInEnv(t)
	other := &domain.Member{DisplayName: "Bo", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	id, err := e.sched.BeginLoginSignIn(t.Context(), other.ID, "claude", "work", true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.createHook = func() {
		if delErr := e.db.DeleteMember(t.Context(), other.ID, ""); delErr != nil {
			t.Error(delErr)
		}
	}
	e.rt.execTTYHook = func(context.Context, runtime.ID, []string, string, uint, uint) (runtime.Attachment, error) {
		t.Error("the sign-in command ran for a removed member")
		return newSignInAttachment(), nil
	}
	e.rt.mu.Unlock()
	if _, err := e.sched.StartLoginSignIn(t.Context(), other.ID, id, 80, 24); err == nil || !strings.Contains(err.Error(), "removed or merged") {
		t.Fatalf("the sign-in of a member removed while it started: %v; want it stopped", err)
	}
	dir, _ := e.logins.Path(other.ID, "claude", id)
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the removed member's login directory: %v; want none", err)
	}
}

// When a removed member's running sign-in cannot be ended, reconciling
// the member's logins keeps that sign-in's directory, by which the next
// start finds its container, and removes the settled logins.
func TestReconcileAfterASignInCouldNotEndKeepsOnlyItsDirectory(t *testing.T) {
	e := newSignInEnv(t)
	ctx := t.Context()
	settled, err := e.logins.Add(e.member.ID, "claude", "lgn-settled000")
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, settled, memberhome.LoginCredentials, addedLoginFile)
	if err = e.logins.Settle(e.member.ID, "claude", "lgn-settled000", memberhome.LoginIdentity{Kind: memberhome.LoginSubscription}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: e.member.ID, Agent: "claude", ID: "lgn-settled000", Name: "settled", Shared: true, CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	id, err := e.sched.BeginLoginSignIn(ctx, e.member.ID, "claude", "work", true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.execTTYHook = func(context.Context, runtime.ID, []string, string, uint, uint) (runtime.Attachment, error) {
		return newSignInAttachment(), nil
	}
	e.rt.mu.Unlock()
	if _, err := e.sched.StartLoginSignIn(ctx, e.member.ID, id, 80, 24); err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.destroyErr = errors.New("test: destroy unavailable")
	e.rt.mu.Unlock()
	if err := e.db.DeleteMember(ctx, e.member.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.EndLoginSignIns(ctx, e.member.ID); err == nil {
		t.Fatal("ending a sign-in whose container cannot be removed reported nothing")
	}
	if err := e.sched.ReconcileLogins(ctx, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(settled); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the removed member's settled login: %v; want it gone", err)
	}
	signIn, _ := e.logins.Path(e.member.ID, "claude", id)
	if _, err := os.Lstat(signIn); err != nil {
		t.Fatalf("the directory of the sign-in whose container lives: %v; want it kept", err)
	}
}

// A login row whose directory is gone holds nothing to duplicate, so it
// does not block the next sign-in.
func TestALoginWithoutADirectoryDoesNotBlockASignIn(t *testing.T) {
	e := newSignInEnv(t)
	save := func(email string) func(runtime.Spec) {
		return func(spec runtime.Spec) {
			dir, _ := e.logins.Path(e.member.ID, "claude", domain.LoginID(strings.TrimPrefix(spec.Name, "login-")))
			writeHomeFile(t, dir, memberhome.LoginCredentials, addedLoginFile)
			writeHomeFile(t, dir, memberhome.LoginConfig, cachedAccount(email, "org-"+email))
		}
	}
	first, _, err := e.signIn(t, "work", save("ada@work.example.test"))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.logins.Remove(e.member.ID, "claude", first); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.signIn(t, "spare", save("ada@spare.example.test")); err != nil {
		t.Fatalf("a sign-in beside a login whose directory is gone: %v", err)
	}
}

// A sign-in that adds nothing removes its login's Docker volume with its
// directory. A volume that stays keeps the directory, through which the
// next reconcile finds and removes both.
func TestASignInThatAddsNothingRemovesItsVolume(t *testing.T) {
	for _, volumeStays := range []bool{false, true} {
		e := newSignInEnv(t)
		var dir string
		_, _, err := e.signIn(t, "work", func(spec runtime.Spec) {
			dir, _ = e.logins.Path(e.member.ID, "claude", domain.LoginID(strings.TrimPrefix(spec.Name, "login-")))
			if volumeStays {
				e.rt.mu.Lock()
				e.rt.volumeErr = errors.New("test: daemon unreachable")
				e.rt.mu.Unlock()
			}
		})
		if err == nil {
			t.Fatal("a sign-in that saved nothing added a login")
		}
		if _, statErr := os.Lstat(dir); volumeStays != (statErr == nil) {
			t.Fatalf("volume stays %v: the sign-in's directory: %v", volumeStays, statErr)
		}
		e.rt.mu.Lock()
		e.rt.volumeErr = nil
		e.rt.mu.Unlock()
		if err := e.sched.ReconcileLogins(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		e.rt.mu.Lock()
		removed := slices.Contains(e.rt.removedVolumes, dir)
		e.rt.mu.Unlock()
		if _, statErr := os.Lstat(dir); !removed || !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("volume stays %v: volume removed %v, directory %v; want both gone", volumeStays, removed, statErr)
		}
	}
}

// A login starts on for shares as its add chose, in the write that adds it,
// except one billed per use: it starts off whatever was chosen, so no
// teammate's session spends its owner's money before the owner turned
// sharing on. Every new login starts automatic, as does the default login's
// row the first added login writes.
func TestANewLoginIsSharedAsChosenUnlessBilledPerUse(t *testing.T) {
	subscription := func(t *testing.T, dir string) {
		writeHomeFile(t, dir, memberhome.LoginCredentials, addedLoginFile)
	}
	console := func(t *testing.T, dir string) {
		writeHomeFile(t, dir, "anthropic/configs/default.json", `{"authentication":{"type":"user_oauth"}}`)
		writeHomeFile(t, dir, "anthropic/credentials/default.json", `{"access_token":"test-console-added","refresh_token":"test-console-refresh-added","expires_at":4102444800}`)
	}
	for name, tc := range map[string]struct {
		save    func(t *testing.T, dir string)
		console bool
		chosen  bool
		shared  bool
	}{
		"subscription chosen shared":   {subscription, false, true, true},
		"subscription chosen unshared": {subscription, false, false, false},
		"console chosen shared":        {console, true, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSignInEnv(t)
			e.console = tc.console
			id, login, err := e.signInChoosing(t, "second", tc.chosen, func(spec runtime.Spec) {
				dir, _ := e.logins.Path(e.member.ID, "claude", domain.LoginID(strings.TrimPrefix(spec.Name, "login-")))
				tc.save(t, dir)
				writeHomeFile(t, dir, memberhome.LoginConfig, cachedAccount("ada@second.example.test", "org-second"))
			})
			if err != nil {
				t.Fatal(err)
			}
			if !login.Automatic || login.Shared != tc.shared {
				t.Fatalf("the sign-in's result: automatic %v, shared %v; want automatic and shared %v", login.Automatic, login.Shared, tc.shared)
			}
			logins, err := e.db.ListAgentLogins(t.Context(), e.member.ID, "claude")
			if err != nil || len(logins) != 2 {
				t.Fatalf("logins = %+v, %v; want the default login and the added one", logins, err)
			}
			for _, l := range logins {
				want := tc.shared || l.ID == domain.DefaultLogin
				if !l.Automatic || l.Shared != want || (l.ID != domain.DefaultLogin && l.ID != id) {
					t.Errorf("login %s: automatic %v, shared %v; want automatic and shared %v", l.ID, l.Automatic, l.Shared, want)
				}
			}
		})
	}
}

// A Console sign-in of a profile with no Console sign-in command is refused
// with the reason, never run as the subscription one.
func TestAConsoleSignInNeedsTheProfilesConsoleCommand(t *testing.T) {
	profile := harness.Profile{Name: "claude", LoginCommand: "claude auth login"}
	if argv, err := signInCommand(profile, true); !errors.Is(err, ErrNoConsoleSignIn) {
		t.Fatalf("signInCommand = %q, %v; want ErrNoConsoleSignIn", argv, err)
	}
	profile.ConsoleLoginCommand = "claude auth login --console"
	if argv, err := signInCommand(profile, true); err != nil || !slices.Equal(argv, []string{"claude", "auth", "login", "--console"}) {
		t.Fatalf("signInCommand = %q, %v; want claude auth login --console", argv, err)
	}
}
