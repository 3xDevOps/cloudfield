package twoteam

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/repotoken"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// sessionVMs is a runtime that says its sessions are VMs. No case here
// starts one.
type sessionVMs struct{ runtime.Runtime }

func (sessionVMs) SessionVMs() {}

// teamServer is one team's server and one member's home on it.
type teamServer struct {
	sched  *scheduler.Scheduler
	member *domain.Member
	// home is the member's home and homes the folder every home is in.
	home, homes string
}

// newTeamServer is a server whose sessions are VMs, with scoped sessions
// as given and a stop mark of unloadAfter. The member's home holds files,
// each with made-up content.
func newTeamServer(t *testing.T, scoped bool, unloadAfter time.Duration, files ...string) teamServer {
	t.Helper()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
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
	sched, err := scheduler.New(scheduler.Config{
		StandardImage: "standard:latest", Homes: homes, Store: db, Bus: bus, StateDir: t.TempDir(), Runtime: sessionVMs{},
		Git: struct{ scheduler.GitEngine }{}, PTY: struct{ scheduler.PTYHost }{},
		ScopedSessions: scoped, VMUnloadAfter: unloadAfter,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sched.Close() })
	s := teamServer{sched: sched, member: &domain.Member{ID: "member"}, homes: homes.Root()}
	if s.home, err = homes.Path(s.member.ID); err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		write(t, filepath.Join(s.home, name), "made-up "+name+"\n")
	}
	return s
}

// session is the plan of a session of agent for the server's member.
func (s teamServer) session(t *testing.T, id, parent domain.RunID, agent string) (*scheduler.EnvironmentPlan, error) {
	t.Helper()
	profile, ok := harness.Lookup(agent)
	if !ok {
		t.Fatalf("no agent %q", agent)
	}
	run := &domain.Run{ID: id, MemberID: s.member.ID, ParentRunID: parent, Harness: agent}
	return s.sched.BuildEnvironmentPlan(context.Background(), run, &domain.Workspace{ID: "ws"}, s.member, profile, scheduler.EnvironmentPurposeRun)
}

// fromHome is each path of the member's home that plan mounts, and whether
// the session can write it.
func (s teamServer) fromHome(plan *scheduler.EnvironmentPlan) map[string]bool {
	out := map[string]bool{}
	for _, m := range plan.Mounts {
		if m.HostPath == s.home || strings.HasPrefix(m.HostPath, s.homes+string(filepath.Separator)) {
			out[m.Subpath] = !m.ReadOnly
		}
	}
	return out
}

var homeFiles = []string{
	".claude/.credentials.json", ".claude/settings.json", ".claude/projects/p/c.jsonl", ".codex/auth.json", ".codex/config.toml",
	".ssh/id_ed25519", ".gnupg/key", ".config/gh/hosts.yml", ".netrc", ".git-credentials", ".bashrc", ".local/bin/tool",
}

// outside is what of a member's home no session of one agent may hold.
func outside(agent string) []string {
	other := map[string]string{"claude": ".codex", "codex": ".claude"}[agent]
	return []string{other, ".ssh", ".gnupg", ".config", ".netrc", ".git-credentials", ".bashrc"}
}

var g24 = []ruleCase{
	{name: "one-agent-login-in-a-session", run: func(t *testing.T) {
		s := newTeamServer(t, true, time.Hour, homeFiles...)
		plan, err := s.session(t, "run-1", "", "claude")
		if err != nil {
			t.Fatal(err)
		}
		got := s.fromHome(plan)
		if writable, ok := got[".claude/.credentials.json"]; !ok || !writable {
			t.Fatalf("control: the session's own login is not in it, writable: %v", got)
		}
		for rel := range got {
			for _, out := range outside("claude") {
				if rel == "" || rel == out || strings.HasPrefix(rel, out+"/") {
					t.Errorf("the session mounts ~/%s of the member's home", rel)
				}
			}
		}
		// The same home on a server without the option is mounted whole:
		// what is left out above is left out by the option.
		whole := newTeamServer(t, false, time.Hour, homeFiles...)
		plan, err = whole.session(t, "run-1", "", "claude")
		if err != nil {
			t.Fatal(err)
		}
		if _, all := whole.fromHome(plan)[""]; !all {
			t.Errorf("control: a session without the option does not mount the home whole: %v", whole.fromHome(plan))
		}
	}},
	{name: "helper-on-another-agent-has-its-own-home", run: func(t *testing.T) {
		s := newTeamServer(t, true, time.Hour, homeFiles...)
		homes := map[string]string{}
		for agent, parent := range map[string]domain.RunID{"claude": "", "codex": "run-claude"} {
			plan, err := s.session(t, domain.RunID("run-"+agent), parent, agent)
			if err != nil {
				t.Fatal(err)
			}
			own := plan.Mounts[0]
			if own.ContainerPath != plan.Home || own.HostPath == s.home || strings.HasPrefix(own.HostPath, s.homes) {
				t.Fatalf("the %s session's home is %+v, want a directory of its own outside the member's home", agent, own)
			}
			homes[agent] = own.HostPath
			got := s.fromHome(plan)
			login := map[string]string{"claude": ".claude/.credentials.json", "codex": ".codex/auth.json"}[agent]
			if _, ok := got[login]; !ok {
				t.Errorf("control: the %s session has no login of its own: %v", agent, got)
			}
			for rel := range got {
				for _, out := range outside(agent) {
					if rel == out || strings.HasPrefix(rel, out+"/") {
						t.Errorf("the %s session mounts ~/%s", agent, rel)
					}
				}
			}
		}
		if homes["claude"] == homes["codex"] {
			t.Error("the helper on another agent shares its parent's home")
		}
	}},
	{name: "dotfile-write-stays-in-the-session", run: func(t *testing.T) {
		s := newTeamServer(t, true, time.Hour, homeFiles...)
		const gitConfig = "[user]\n\tname = Test Member\n"
		write(t, filepath.Join(s.home, ".gitconfig"), gitConfig)
		plan, err := s.session(t, "run-1", "", "claude")
		if err != nil {
			t.Fatal(err)
		}
		got := s.fromHome(plan)
		// The session reads a copy of ~/.gitconfig made when it was planned,
		// kept outside every home: the member's own file is not in it.
		if _, ok := got[".gitconfig"]; ok {
			t.Error("the session mounts the member's own ~/.gitconfig")
		}
		at := slices.IndexFunc(plan.Mounts, func(m runtime.Mount) bool { return path.Base(m.ContainerPath) == ".gitconfig" })
		if at < 0 {
			t.Fatalf("no ~/.gitconfig in the session: %+v", plan.Mounts)
		}
		copied := plan.Mounts[at]
		source := filepath.Join(s.home, ".gitconfig")
		if !copied.ReadOnly || copied.Subpath != "" || copied.HostPath == source || strings.HasPrefix(copied.HostPath, s.homes+string(filepath.Separator)) {
			t.Errorf("~/.gitconfig in the session is %+v; want a read-only file outside the homes", copied)
		}
		read := func() string {
			t.Helper()
			data, readErr := os.ReadFile(copied.HostPath)
			if readErr != nil {
				t.Fatal(readErr)
			}
			return string(data)
		}
		if got := read(); got != gitConfig {
			t.Errorf("control: the session's ~/.gitconfig holds %q, want the member's %q", got, gitConfig)
		}
		write(t, source, "[user]\n\tname = Changed Later\n")
		if got := read(); got != gitConfig {
			t.Errorf("the session's ~/.gitconfig after the member's file changed: %q, want what it was planned with", got)
		}
		// What the session can write of the home is its agent's login and
		// conversations. A file it makes at the top of its home, or under
		// ~/.local, lands in its own directory.
		for rel, writable := range got {
			if writable && !strings.HasPrefix(rel, ".claude/") {
				t.Errorf("the session can write ~/%s of the member's home", rel)
			}
		}
		if writable, ok := got[".claude/settings.json"]; !ok || writable {
			t.Errorf("the agent's settings in the session: mounted %v, writable %v; want read-only", ok, writable)
		}
	}},
	{name: "terminal-has-no-credential-path", run: func(t *testing.T) {
		s := newTeamServer(t, true, time.Hour, homeFiles...)
		plan, err := s.sched.BuildEnvironmentPlan(context.Background(), nil, nil, s.member, harness.Profile{}, scheduler.EnvironmentPurposeTerminal)
		if err != nil {
			t.Fatal(err)
		}
		home := plan.Mounts[0]
		if home.HostPath != s.home || home.ReadOnly {
			t.Fatalf("control: the terminal's home is %+v, want the member's home, writable", home)
		}
		hidden := home.HiddenPaths()
		for _, rel := range []string{".claude/.credentials.json", ".codex/auth.json", ".ssh", ".config/gh/hosts.yml", ".netrc", ".git-credentials"} {
			if !slices.Contains(hidden, rel) {
				t.Errorf("~/%s is not hidden from the terminal", rel)
			}
		}
		if slices.Contains(hidden, ".bashrc") {
			t.Error("control: ~/.bashrc is hidden from the terminal")
		}
		for _, m := range plan.Mounts[1:] {
			if strings.HasPrefix(m.HostPath, s.homes) {
				t.Errorf("the terminal mounts ~/%s over what is hidden", m.Subpath)
			}
		}
		for name, value := range plan.Env {
			if slices.Contains(carry.ForgeTokenVariables, name) && value != "" {
				t.Errorf("the terminal has %s set", name)
			}
		}
	}},
	{name: "another-agents-login-read-in-a-vm-on-a-worker", pending: needsWorker},
}

var g25 = []ruleCase{
	{name: "no-stop-mark-no-session", run: func(t *testing.T) {
		// With no stop mark an idle session's memory would be written to
		// disk, so such a server starts no session.
		s := newTeamServer(t, true, 0, homeFiles...)
		_, err := s.session(t, "run-1", "", "claude")
		refused(t, "a session on a server with no stop mark", err, scheduler.ErrScopedSessions)
		marked := newTeamServer(t, true, time.Hour, homeFiles...)
		if _, err = marked.session(t, "run-1", "", "claude"); err != nil {
			t.Errorf("control: a session on a server with a stop mark: %v", err)
		}
	}},
	// What a VM does at its stop mark is the scheduler's own tests, which
	// make test-two-team runs by name.
	{name: "memory-image-written-under-pressure", pending: "waits for the memory image a machine writes under memory pressure, which is not built"},
}

// broker stands in for a token broker: it records what each request
// carries and answers what the test sets.
type broker struct {
	srv *httptest.Server

	mu       sync.Mutex
	requests []brokerRequest
	answer   func(repository string) (int, string, time.Duration)
}

type brokerRequest struct {
	repository          string
	team, key, presents string
}

func (b *broker) serve(w http.ResponseWriter, r *http.Request) {
	var ask struct {
		Repository string `json:"repository"`
	}
	_ = json.NewDecoder(r.Body).Decode(&ask)
	seen := brokerRequest{repository: ask.Repository, team: r.Header.Get(repotoken.TeamCertificateHeader), key: r.Header.Get(repotoken.KeyCertificateHeader)}
	if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		seen.presents = r.TLS.PeerCertificates[0].Subject.CommonName
	}
	b.mu.Lock()
	b.requests = append(b.requests, seen)
	status, token, lifetime := b.answer(ask.Repository)
	b.mu.Unlock()
	if status == http.StatusTemporaryRedirect {
		http.Redirect(w, r, token, status)
		return
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"token": token, "expires_at": time.Now().Add(lifetime).UTC().Format(time.RFC3339)})
}

func (b *broker) seen() []brokerRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.requests)
}

func (b *broker) answers(answer func(repository string) (int, string, time.Duration)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answer = answer
}

func newBroker(t *testing.T) *broker {
	t.Helper()
	b := &broker{}
	b.srv = httptest.NewTLSServer(http.HandlerFunc(b.serve))
	t.Cleanup(b.srv.Close)
	return b
}

// authority signs the certificates of a broker and of the teams' servers.
type authority struct {
	t    *testing.T
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	dir  string
}

func newAuthority(t *testing.T) *authority {
	t.Helper()
	a := &authority{t: t, dir: t.TempDir()}
	a.cert, a.key = a.issue("made-up authority", nil, nil)
	return a
}

// issue makes a certificate for name, signed by the authority, or by
// itself when parent is nil.
func (a *authority) issue(name string, parent *x509.Certificate, signer *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
	a.t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		a.t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		a.t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: name}, DNSNames: []string{"localhost"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IsCA:        parent == nil, BasicConstraintsValid: true,
	}
	if parent == nil {
		parent, signer = template, key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, signer)
	if err != nil {
		a.t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		a.t.Fatal(err)
	}
	return cert, key
}

// files writes name's certificate and key as PEM and returns their paths.
func (a *authority) files(name string) (certFile, keyFile string) {
	a.t.Helper()
	cert, key := a.issue(name, a.cert, a.key)
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		a.t.Fatal(err)
	}
	certFile, keyFile = filepath.Join(a.dir, name+".pem"), filepath.Join(a.dir, name+".key")
	write(a.t, certFile, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})))
	write(a.t, keyFile, string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})))
	return certFile, keyFile
}

var g32 = []ruleCase{
	{name: "token-is-for-one-repository-and-an-hour", run: func(t *testing.T) {
		b := newBroker(t)
		client, err := repotoken.New(b.srv.URL, b.srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		lifetime := 50 * time.Minute
		b.answers(func(repository string) (int, string, time.Duration) {
			if repository != "example/installed" {
				return http.StatusForbidden, "", 0
			}
			return http.StatusOK, "made-up-token", lifetime
		})
		token, err := client.Token(context.Background(), "example/installed")
		if err != nil || token.Value != "made-up-token" {
			t.Fatalf("control: a token for the team's repository: %q, %v", token.Value, err)
		}
		if asked := b.seen(); len(asked) != 1 || asked[0].repository != "example/installed" {
			t.Errorf("the request named %+v, want the one repository", asked)
		}
		token, err = client.Token(context.Background(), "example/another")
		if !errors.Is(err, repotoken.ErrDenied) || token.Value != "" {
			t.Errorf("a repository the team did not install: token %q, %v; want none and %v", token.Value, err, repotoken.ErrDenied)
		}
		for what, d := range map[string]time.Duration{"that lives over an hour": time.Hour + time.Minute, "that already expired": -time.Minute} {
			lifetime = d
			if token, err = client.Token(context.Background(), "example/installed"); err == nil || token.Value != "" {
				t.Errorf("a token %s was taken: %q", what, token.Value)
			}
		}
		// A redirect would carry the request to a server the team did not
		// name: it is not followed.
		other := newBroker(t)
		other.answers(func(string) (int, string, time.Duration) { return http.StatusOK, "made-up-token", time.Minute })
		b.answers(func(string) (int, string, time.Duration) {
			return http.StatusTemporaryRedirect, other.srv.URL + "/v1/repository-token", 0
		})
		if token, err = client.Token(context.Background(), "example/installed"); err == nil || token.Value != "" || len(other.seen()) != 0 {
			t.Errorf("a redirect was followed: token %q, %d requests at the other server", token.Value, len(other.seen()))
		}
	}},
	{name: "each-team-asks-as-itself", run: func(t *testing.T) {
		ca := newAuthority(t)
		caFile := filepath.Join(ca.dir, "authority.pem")
		write(t, caFile, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw})))
		pool := x509.NewCertPool()
		pool.AddCert(ca.cert)
		serverCert, serverKey := ca.issue("localhost", ca.cert, ca.key)
		b := &broker{}
		b.srv = httptest.NewUnstartedServer(http.HandlerFunc(b.serve))
		b.srv.TLS = &tls.Config{
			MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool,
			Certificates: []tls.Certificate{{Certificate: [][]byte{serverCert.Raw}, PrivateKey: serverKey}},
		}
		b.srv.StartTLS()
		t.Cleanup(b.srv.Close)
		b.answers(func(string) (int, string, time.Duration) { return http.StatusOK, "made-up-token", time.Minute })
		base := strings.Replace(b.srv.URL, "127.0.0.1", "localhost", 1)

		client := func(team string) (*repotoken.Client, error) {
			certFile, keyFile := ca.files(team)
			teamDoc, keyDoc := filepath.Join(ca.dir, team+".team"), filepath.Join(ca.dir, team+".keydoc")
			write(t, teamDoc, "team-certificate-of-"+team+"\n")
			write(t, keyDoc, "key-certificate-of-"+team+"\n")
			return repotoken.NewTLS(base, caFile, certFile, keyFile, teamDoc, keyDoc)
		}
		for _, team := range []string{"taaaaaaaaaaaa", "tbbbbbbbbbbbb"} {
			c, err := client(team)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.Token(context.Background(), "example/"+team); err != nil {
				t.Fatalf("control: team %s's token: %v", team, err)
			}
		}
		asked := b.seen()
		if len(asked) != 2 {
			t.Fatalf("the broker saw %d requests, want 2", len(asked))
		}
		for _, r := range asked {
			team := strings.TrimPrefix(r.repository, "example/")
			if r.presents != team || r.team != "team-certificate-of-"+team || r.key != "key-certificate-of-"+team {
				t.Errorf("the request for %s came as %q with documents %q and %q, want that team's own", r.repository, r.presents, r.team, r.key)
			}
		}
		// A server with no certificate of the authority's gets no answer.
		stranger := newAuthority(t)
		certFile, keyFile := stranger.files("tcccccccccccc")
		teamDoc := filepath.Join(ca.dir, "taaaaaaaaaaaa.team")
		c, err := repotoken.NewTLS(base, caFile, certFile, keyFile, teamDoc, filepath.Join(ca.dir, "taaaaaaaaaaaa.keydoc"))
		if err != nil {
			t.Fatal(err)
		}
		if token, tErr := c.Token(context.Background(), "example/taaaaaaaaaaaa"); tErr == nil || token.Value != "" || len(b.seen()) != 2 {
			t.Errorf("a server the authority did not sign got token %q with team A's documents", token.Value)
		}
	}},
	{name: "token-for-one-repository-fails-on-another-on-a-worker", pending: needsWorker},
}
