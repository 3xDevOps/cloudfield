package scheduler

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// newScopedSignInEnv is newSignInEnv on a server with scoped sessions,
// whose member has Claude Code's program in their home.
func newScopedSignInEnv(t *testing.T) *signInEnv {
	t.Helper()
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) {
		c.Logins = logins
		c.ScopedSessions, c.VMUnloadAfter = true, time.Hour
		c.Runtime = vmFakeRuntime{c.Runtime.(*fakeRuntime)}
	})
	home, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, home, ".claude/.credentials.json", defaultLoginFile)
	writeHomeFile(t, home, ".claude.json", cachedAccount("ada@example.test", "org-default"))
	writeHomeFile(t, home, ".codex/auth.json", "made-up\n")
	writeHomeFile(t, home, ".local/bin/claude", "made-up\n")
	return &signInEnv{testEnv: e, logins: logins, home: home}
}

// signInDefault runs a sign-in of the member's default Claude Code login
// whose stand-in command, given the sign-in's own home, saves what save
// writes there. It returns the result and that home.
func (e *signInEnv) signInDefault(t *testing.T, save func(home string)) (domain.AgentLogin, string, error) {
	t.Helper()
	id, err := e.sched.BeginLoginReplace(t.Context(), e.member.ID, "claude", domain.DefaultLogin, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	var layer string
	login, err := e.runSignIn(t, id, func(spec runtime.Spec) {
		layer = hostPathAt(t, spec, "")
		for _, m := range spec.Mounts {
			if strings.HasPrefix(m.HostPath, e.logins.Root()) || strings.HasPrefix(m.HostPath, e.home) && !strings.HasPrefix(m.Subpath, ".local/") {
				t.Errorf("the sign-in mounts %s of %s at %s; want the agent's program and no login", m.Subpath, m.HostPath, m.ContainerPath)
			}
		}
		save(layer)
	})
	return login, layer, err
}

func (e *signInEnv) defaultLogin(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(e.home, ".claude/.credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// With scoped sessions no terminal holds a login, so the default login
// signs in in a sandbox of its own that holds no login either: what the
// agent's command saved in that sandbox's home becomes the login in the
// member's, and the home goes with the sandbox.
func TestAScopedDefaultSignInReplacesTheLoginFromItsOwnSandbox(t *testing.T) {
	e := newScopedSignInEnv(t)
	login, layer, err := e.signInDefault(t, func(home string) {
		writeHomeFile(t, home, ".claude/.credentials.json", addedLoginFile)
		writeHomeFile(t, home, ".claude.json", cachedAccount("ada@work.example.test", "org-work"))
	})
	if err != nil {
		t.Fatal(err)
	}
	if login.ID != domain.DefaultLogin || login.MemberID != e.member.ID || login.UsageLimit != domain.NoUsageLimit {
		t.Fatalf("login = %+v; want the member's default login, with no usage limit", login)
	}
	if layer != filepath.Join(e.sched.scratchRoot(), "sign-in-"+string(e.member.ID)) {
		t.Fatalf("the sign-in's home was %s; want one of its own under the scratch root", layer)
	}
	if got := e.defaultLogin(t); got != addedLoginFile {
		t.Fatalf("the default login after the sign-in = %s; want what the sign-in saved", got)
	}
	account, err := os.ReadFile(filepath.Join(e.home, ".claude.json"))
	if err != nil || !strings.Contains(string(account), "ada@work.example.test") || !strings.Contains(string(account), `"numStartups":3`) {
		t.Fatalf("the home's configuration file = %s, %v; want its own settings with the sign-in's account", account, err)
	}
	if _, err = os.Lstat(layer); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the sign-in's home after it ended: %v; want it gone", err)
	}
	logins, err := e.db.ListAgentLogins(t.Context(), e.member.ID, "claude")
	if err != nil || len(logins) != 0 {
		t.Fatalf("added logins = %+v, %v; want none", logins, err)
	}
}

func TestAScopedDefaultSignInThatSavedNoLoginChangesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		save func(e *signInEnv, home string)
		want string
		kept string
	}{
		"nothing saved": {
			save: func(*signInEnv, string) {},
			want: "the sign-in ended before claude saved a login; your default login is unchanged", kept: defaultLoginFile,
		},
		"a Console sign-in": {
			save: func(_ *signInEnv, home string) {
				writeHomeFile(t, home, ".claude.json", `{"primaryApiKey":"fixture-key"}`)
			},
			want: "the sign-in saved an Anthropic Console sign-in, which this server does not keep as a default login", kept: defaultLoginFile,
		},
		"the login changed meanwhile": {
			save: func(e *signInEnv, home string) {
				writeHomeFile(t, home, ".claude/.credentials.json", addedLoginFile)
				writeHomeFile(t, e.home, ".claude/.credentials.json", workLogin)
			},
			want: "your default login changed in your home while you signed in, so it was not replaced", kept: workLogin,
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newScopedSignInEnv(t)
			_, layer, err := e.signInDefault(t, func(home string) { tc.save(e, home) })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("the sign-in's result = %v; want %q", err, tc.want)
			}
			if got := e.defaultLogin(t); got != tc.kept {
				t.Fatalf("the default login after the sign-in = %s; want %s", got, tc.kept)
			}
			if _, err = os.Lstat(layer); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the sign-in's home after it ended: %v; want it gone", err)
			}
		})
	}
}

// Only the shipped Claude Code and Codex sign in in a sandbox. Every other
// agent's sign-in would need a terminal that holds logins, which a server
// with scoped sessions does not have, so it is refused with the reason.
func TestAScopedDefaultSignInIsRefusedWhereItCannotRunInASandbox(t *testing.T) {
	e := newScopedSignInEnv(t)
	ctx := t.Context()
	for _, agent := range []string{"claude", "codex"} {
		if sandbox, refusal := e.sched.DefaultSignIn(ctx, e.member.ID, agent); !sandbox || refusal != "" {
			t.Fatalf("%s signs in in a sandbox: %v, refused with %q; want a sandbox", agent, sandbox, refusal)
		}
	}
	const terminal = "scoped_sign_in: This server supports sign-in only for Claude Code and Codex."
	if sandbox, refusal := e.sched.DefaultSignIn(ctx, e.member.ID, "gemini"); sandbox || refusal != terminal {
		t.Fatalf("gemini signs in in a sandbox: %v, refused with %q; want %q", sandbox, refusal, terminal)
	}
	if _, err := e.sched.BeginLoginReplace(ctx, e.member.ID, "gemini", domain.DefaultLogin, false, nil); err == nil || err.Error() != terminal {
		t.Fatalf("a sign-in of gemini's default login = %v; want %q", err, terminal)
	}
	if _, err := e.sched.BeginLoginReplace(ctx, e.member.ID, "claude", domain.DefaultLogin, true, nil); err == nil || !strings.Contains(err.Error(), "cloudfield agent login claude --as <name> --console") {
		t.Fatalf("a Console sign-in of the default login = %v; want it sent to a login of its own", err)
	}
	if _, err := e.sched.StageCodexAPIKey(ctx, e.member.ID, "fixture-key"); err == nil || !strings.Contains(err.Error(), "save no OpenAI API key as the default Codex login") {
		t.Fatalf("saving an API key as the default Codex login = %v; want it refused before it reaches the terminal", err)
	}
	if e.rt.byName(terminalContainerName(e.member.ID)) != nil {
		t.Fatal("a refused API key sign-in opened the terminal")
	}
	e.sched.harnesses["codex"] = HarnessSpec{TUIArgs: []string{"codex"}}
	if sandbox, refusal := e.sched.DefaultSignIn(ctx, e.member.ID, "codex"); sandbox || !strings.Contains(refusal, "--agent-definitions") {
		t.Fatalf("a codex the server defines signs in in a sandbox: %v, refused with %q; want it refused", sandbox, refusal)
	}
	if len(e.sched.loginSignIns) != 0 {
		t.Fatalf("a refused sign-in was reserved: %v", e.sched.loginSignIns)
	}
}

// Without scoped sessions the default login still signs in in the
// member's terminal.
func TestWithoutScopedSessionsTheDefaultLoginSignsInInTheTerminal(t *testing.T) {
	e := newSignInEnv(t)
	if sandbox, refusal := e.sched.DefaultSignIn(t.Context(), e.member.ID, "claude"); sandbox || refusal != "" {
		t.Fatalf("the default login signs in in a sandbox: %v, refused with %q; want neither", sandbox, refusal)
	}
	_, err := e.sched.BeginLoginReplace(t.Context(), e.member.ID, "claude", domain.DefaultLogin, false, nil)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a sandbox sign-in of the default login = %v; want not found", err)
	}
}

// A server that stopped during a sign-in of the default login leaves the
// sign-in's sandbox and home. The member's next sign-in removes that
// sandbox before it starts its own, and the scratch sweep removes both.
func TestADefaultSignInAStoppedServerLeftIsRemoved(t *testing.T) {
	e := newScopedSignInEnv(t)
	plant := func() runtime.ID {
		t.Helper()
		id, err := e.rt.Create(t.Context(), runtime.Spec{Name: "login-left", Image: "busybox:1.36", Command: []string{"sleep"}, CreationKey: defaultSignInCreationKey(e.member.ID)})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	left := plant()
	const leftSignIn, added = domain.LoginID("lgn-left000000"), domain.LoginID("lgn-added00000")
	if _, err := e.logins.Add(e.member.ID, "claude", added); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.AddAgentLogin(t.Context(), domain.AgentLogin{MemberID: e.member.ID, Agent: "claude", ID: added, Name: "added", CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	e.pty.mu.Lock()
	e.pty.leftSignIns = []domain.LoginID{leftSignIn, added}
	e.pty.mu.Unlock()
	if _, _, err := e.signInDefault(t, func(home string) {
		writeHomeFile(t, home, ".claude/.credentials.json", addedLoginFile)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.rt.get(left); err == nil {
		t.Fatal("the sandbox an earlier sign-in left outlived the member's next sign-in")
	}
	// The finished sign-in reconciles the logins after it reads as done.
	if err := e.sched.ReconcileLogins(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.pty.mu.Lock()
	removed := slices.Clone(e.pty.removedTranscripts)
	e.pty.mu.Unlock()
	if !slices.Contains(removed, ptyhost.LoginSignInSession(e.member.ID, leftSignIn)) || slices.Contains(removed, ptyhost.LoginSignInSession(e.member.ID, added)) {
		t.Fatalf("transcripts removed: %v; want the left sign-in's, and not the one a login directory answers for", removed)
	}

	left = plant()
	layer := filepath.Join(e.sched.scratchRoot(), "sign-in-"+string(e.member.ID))
	writeHomeFile(t, layer, ".claude/.credentials.json", workLogin)
	old := time.Now().Add(-2 * scratchOrphanAge)
	if err := os.Chtimes(layer, old, old); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepScratch(t.Context())
	if _, err := e.rt.get(left); err == nil {
		t.Fatal("the sweep left the sandbox of a sign-in no server runs")
	}
	if _, err := os.Lstat(layer); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the sweep left the sign-in's home: %v", err)
	}
	if got := e.defaultLogin(t); got != addedLoginFile {
		t.Fatalf("the default login after the sweep = %s; want what the finished sign-in saved", got)
	}
}

// A default sign-in makes no login directory to find its transcript by.
// When the transcript cannot be removed as the sign-in ends, its home
// stays, emptied, and the next server's sweep removes the transcript by
// it, and no transcript a login directory answers for.
func TestADefaultSignInTranscriptThatCouldNotBeRemovedIsRemovedLater(t *testing.T) {
	e := newScopedSignInEnv(t)
	e.pty.mu.Lock()
	e.pty.removeTranscriptErr = errors.New("test: transcript storage unavailable")
	e.pty.mu.Unlock()
	id, err := e.sched.BeginLoginReplace(t.Context(), e.member.ID, "claude", domain.DefaultLogin, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	var layer string
	if _, err = e.runSignIn(t, id, func(spec runtime.Spec) {
		layer = hostPathAt(t, spec, "")
		writeHomeFile(t, layer, ".claude/.credentials.json", addedLoginFile)
	}); err == nil {
		t.Fatal("the sign-in whose transcript could not be removed reads as done")
	}
	if got := e.defaultLogin(t); got != defaultLoginFile {
		t.Fatalf("the default login after the failed sign-in = %s; want it unchanged", got)
	}
	if entries, readErr := os.ReadDir(layer); readErr != nil || len(entries) != 0 {
		t.Fatalf("the sign-in's home after it ended holds %v, %v; want it kept, and empty", entries, readErr)
	}

	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	const added = domain.LoginID("lgn-added00000")
	if _, err = e.logins.Add(e.member.ID, "claude", added); err != nil {
		t.Fatal(err)
	}
	e.pty.mu.Lock()
	e.pty.removeTranscriptErr = nil
	e.pty.leftSignIns = []domain.LoginID{id, added}
	e.pty.mu.Unlock()
	next := e.newScheduler(t, vmFakeRuntime{e.rt}, e.pty)
	old := time.Now().Add(-2 * scratchOrphanAge)
	if err = os.Chtimes(layer, old, old); err != nil {
		t.Fatal(err)
	}
	next.sweepScratch(t.Context())
	e.pty.mu.Lock()
	removed := slices.Clone(e.pty.removedTranscripts)
	e.pty.mu.Unlock()
	if want := []ptyhost.SessionKey{ptyhost.LoginSignInSession(e.member.ID, id)}; !slices.Equal(removed, want) {
		t.Fatalf("transcripts the next server removed: %v; want %v", removed, want)
	}
	if _, err = os.Lstat(layer); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the sweep left the sign-in's home: %v", err)
	}
}

// A sign-in the server knows keeps its transcript, whatever the host
// lists: only one no sign-in answers for is a stopped server's.
func TestARunningSignInKeepsItsTranscript(t *testing.T) {
	e := newScopedSignInEnv(t)
	running, err := e.sched.BeginLoginReplace(t.Context(), e.member.ID, "claude", domain.DefaultLogin, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	const left = domain.LoginID("lgn-left000000")
	e.pty.mu.Lock()
	e.pty.leftSignIns = []domain.LoginID{running, left}
	e.pty.mu.Unlock()
	if err = e.sched.removeLeftDefaultSignIn(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.pty.mu.Lock()
	removed := slices.Clone(e.pty.removedTranscripts)
	e.pty.mu.Unlock()
	if want := []ptyhost.SessionKey{ptyhost.LoginSignInSession(e.member.ID, left)}; !slices.Equal(removed, want) {
		t.Fatalf("transcripts removed: %v; want %v", removed, want)
	}
}
