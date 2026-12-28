package scheduler

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/repotoken"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// tokenBroker is a broker with made-up data: it gives a token for
// example/alpha and example/beta and denies every other repository, to a
// client that presents an Ed25519 certificate over TLS 1.3 with the two
// signed documents.
type tokenBroker struct {
	mu     sync.Mutex
	asked  []string
	minted []string
}

func newTokenBroker(t *testing.T) (*tokenBroker, *repotoken.Client) {
	t.Helper()
	b := &tokenBroker{}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Repository string `json:"repository"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		b.mu.Lock()
		defer b.mu.Unlock()
		b.asked = append(b.asked, req.Repository)
		_, signs := r.TLS.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
		known := signs && r.TLS.Version == tls.VersionTLS13 && r.Header.Get(repotoken.TeamCertificateHeader) == "made-up.team" && r.Header.Get(repotoken.KeyCertificateHeader) == "made-up.key"
		if !known || req.Repository != "example/alpha" && req.Repository != "example/beta" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		token := fmt.Sprintf("made-up-token-%d", len(b.minted))
		b.minted = append(b.minted, token)
		_ = json.NewEncoder(w).Encode(map[string]string{"token": token, "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	}))
	server.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert}
	server.StartTLS()
	t.Cleanup(server.Close)
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := func(name string, data []byte) string {
		name = filepath.Join(dir, name)
		if writeErr := os.WriteFile(name, data, 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
		return name
	}
	client, err := repotoken.NewTLS(server.URL,
		file("ca.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		file("controller.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		file("controller.key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
		file("team", []byte("made-up.team\n")), file("key", []byte("made-up.key\n")))
	if err != nil {
		t.Fatal(err)
	}
	return b, client
}

func (b *tokenBroker) last(t *testing.T) string {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.minted) == 0 {
		t.Fatal("the broker gave no token")
	}
	return b.minted[len(b.minted)-1]
}

// holders lists the files under roots that hold text.
func holders(t *testing.T, text string, roots ...string) []string {
	t.Helper()
	var found []string
	for _, root := range roots {
		err := filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			data, err := os.ReadFile(name)
			if err == nil && bytes.Contains(data, []byte(text)) {
				found = append(found, name)
			}
			// A token replaced or removed meanwhile.
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found
}

func TestAScopedSessionGetsATokenForItsRepositoryOnly(t *testing.T) {
	t.Parallel()
	s, member, _ := scopedScheduler(t, ".claude/.credentials.json", ".config/gh/hosts.yml")
	broker, client := newTokenBroker(t)
	s.cfg.RepositoryTokens = client
	claude, _ := harness.Lookup("claude")
	ws := &domain.Workspace{ID: "ws", Origin: "https://github.com/example/alpha.git"}
	plan, err := s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-1"}, ws, member, claude, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.accountConfigRoot(), "run-1", repositoryTokenDir)
	if !slices.Contains(plan.Mounts, runtime.Mount{HostPath: dir, ContainerPath: repositoryTokenMount, ReadOnly: true}) {
		t.Fatalf("the session has no read-only token directory: %+v", plan.Mounts)
	}
	if plan.Env["GH_CONFIG_DIR"] != repositoryTokenMount || plan.Env["GH_TOKEN"] != "" || plan.Env["GIT_CONFIG_COUNT"] != "2" || plan.Env["GIT_CONFIG_VALUE_0"] != "" ||
		plan.Env["GIT_CONFIG_VALUE_1"] != "store --file=/run/repository-token/git-credentials" {
		t.Fatalf("gh and git are not pointed at the token: %v", plan.Env)
	}
	token := broker.last(t)
	want := []string{filepath.Join(dir, gitCredentials), filepath.Join(dir, ghHosts)}
	if got := holders(t, token, s.cfg.StateDir, s.cfg.Homes.Root(), s.scratchRoot()); !slices.Equal(got, want) {
		t.Fatalf("the token is in %v, want only %v", got, want)
	}
	if !slices.Equal(broker.asked, []string{"example/alpha"}) {
		t.Fatalf("the broker was asked for %v", broker.asked)
	}
	state, err := s.repositoryTokenState("run-1")
	if left := time.Until(state.ExpiresAt); err != nil || state.Repository != "example/alpha" || left <= 0 || left > time.Hour+time.Minute {
		t.Fatalf("the record reads %+v, %v", state, err)
	}

	// Awake with time left, the token stays. Near its expiry it is replaced.
	s.runs = map[domain.RunID]*supervised{"run-1": {runID: "run-1"}}
	s.renewRepositoryTokens(context.Background())
	s.wg.Wait()
	if got := broker.last(t); got != token {
		t.Fatalf("a token with an hour left was replaced by %s", got)
	}
	if err = s.writeRepositoryToken("run-1", "example/alpha", repotoken.Token{Value: token, ExpiresAt: time.Now().Add(repositoryTokenRenew - time.Minute)}); err != nil {
		t.Fatal(err)
	}
	s.renewRepositoryTokens(context.Background())
	s.wg.Wait()
	renewed := broker.last(t)
	if renewed == token || len(holders(t, token, s.cfg.StateDir)) != 0 || len(holders(t, renewed, dir)) != 2 {
		t.Fatalf("the token near its expiry was not replaced: %s after %s", renewed, token)
	}

	// Paused in memory it is neither renewed nor removed. Stopped, it is removed.
	s.runs["run-1"].asleepSince, s.runs["run-1"].asleepRunning = time.Now(), true
	s.renewRepositoryTokens(context.Background())
	s.wg.Wait()
	if len(holders(t, renewed, dir)) != 2 || broker.last(t) != renewed {
		t.Fatal("a paused session's token changed")
	}
	s.runs["run-1"].asleepRunning = false
	s.renewRepositoryTokens(context.Background())
	s.wg.Wait()
	if got := holders(t, "made-up-token", s.cfg.StateDir); len(got) != 0 {
		t.Fatalf("a stopped session's token is still in %v", got)
	}
	// Awake again, it gets a new one.
	s.runs["run-1"].asleepSince = time.Time{}
	s.renewRepositoryTokens(context.Background())
	s.wg.Wait()
	if fresh := broker.last(t); fresh == renewed || len(holders(t, fresh, dir)) != 2 {
		t.Fatalf("the woken session has no new token: %s", fresh)
	}
}

func TestAScopedSessionWithoutATokenGetsNoOtherLogin(t *testing.T) {
	t.Parallel()
	claude, _ := harness.Lookup("claude")
	for name, origin := range map[string]string{"denied": "https://github.com/example/gamma", "no broker": "https://github.com/example/alpha", "another forge": "https://git.example.com/example/alpha"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, member, _ := scopedScheduler(t, ".claude/.credentials.json", ".config/gh/hosts.yml", ".git-credentials")
			broker, client := newTokenBroker(t)
			if name != "no broker" {
				s.cfg.RepositoryTokens = client
			}
			plan, err := s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-1"}, &domain.Workspace{ID: "ws", Origin: origin}, member, claude, EnvironmentPurposeRun)
			if err != nil {
				t.Fatal(err)
			}
			if len(broker.minted) != 0 || len(holders(t, "made-up-token", s.cfg.StateDir)) != 0 {
				t.Fatalf("a token was given: %v", broker.minted)
			}
			for _, m := range plan.Mounts {
				if strings.Contains(m.Subpath, "gh") || strings.Contains(m.Subpath, "git-credentials") {
					t.Errorf("the member's own GitHub login is mounted: %+v", m)
				}
			}
			if mounted := plan.Env["GH_CONFIG_DIR"] != ""; mounted != (name == "denied") {
				t.Errorf("GH_CONFIG_DIR is %q", plan.Env["GH_CONFIG_DIR"])
			}
		})
	}
}

// refusingTokens refuses every token.
type refusingTokens struct{ asked atomic.Int32 }

func (r *refusingTokens) Token(context.Context, string) (repotoken.Token, error) {
	r.asked.Add(1)
	return repotoken.Token{}, errors.New("made-up refusal")
}

// An awake session whose token cannot be renewed is left with none, and
// its timeline says so once, not at every sweep.
func TestAScopedSessionWhoseTokenIsNotRenewedIsToldOnce(t *testing.T) {
	t.Parallel()
	s, _, _ := scopedScheduler(t)
	tokens := &refusingTokens{}
	s.cfg.RepositoryTokens = tokens
	sub, err := s.cfg.Bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Workspace: "ws"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	s.runs = map[domain.RunID]*supervised{"run-1": {runID: "run-1", workspaceID: "ws"}}
	if err = s.writeRepositoryToken("run-1", "example/alpha", repotoken.Token{Value: "made-up-token-0", ExpiresAt: time.Now().Add(repositoryTokenRenew - time.Minute)}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		s.renewRepositoryTokens(context.Background())
		s.wg.Wait()
	}
	if got := holders(t, "made-up-token", s.cfg.StateDir); tokens.asked.Load() != 3 || len(got) != 0 {
		t.Fatalf("asked %d times, and the token is still in %v; want it asked for at each sweep and removed", tokens.asked.Load(), got)
	}
	s.publishTimeline(context.Background(), "ws", "run-1", "", events.TimelineNote, "the sweeps are over")
	var notes []string
	for {
		msg := waitTimelineEvent(t, sub, "run-1", events.TimelineNote).Payload.(events.TimelinePayload).Message
		if msg == "the sweeps are over" {
			break
		}
		notes = append(notes, msg)
	}
	const want = "This session's GitHub token for example/alpha could not be renewed, so it has none until one can be had: made-up refusal"
	if !slices.Equal(notes, []string{want}) {
		t.Fatalf("the timeline notes %q, want one: %q", notes, want)
	}
}
