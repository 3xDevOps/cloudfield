package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/provision"
	"github.com/cloudfield-ai/cloudfield/internal/provision/provisiontest"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type advancingOwnerStore struct{ *store.DB }

func (d advancingOwnerStore) StartFirstOwnerHistory(ctx context.Context, owner store.AcceptedOwner) (store.MembershipPosition, error) {
	p, err := d.DB.StartFirstOwnerHistory(ctx, owner)
	if err != nil {
		return p, err
	}
	// The next membership may commit before the operator reads the reply.
	m := &domain.Member{DisplayName: "second", Role: domain.RoleCollaborator}
	if err = d.CreateMember(ctx, m); err != nil {
		return p, err
	}
	return p, d.BindIdentity(ctx, &domain.Identity{Member: m.ID, Provider: "github", Subject: "7001"})
}

func TestOperatorFirstOwner(t *testing.T) {
	for _, kind := range []string{"ed25519", "ecdsa", "advance"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			testOperatorFirstOwner(t, kind)
		})
	}
}

func testOperatorFirstOwner(t *testing.T, kind string) {
	const route = "/v1/first-owner/acceptance"
	dir := t.TempDir()
	db, err := openStore(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	t.Run("off", func(t *testing.T) {
		post := startLookupSocket(t, Deps{DataDir: dir, Store: db}, true, route)
		if code, _ := post("{}"); code != http.StatusNotFound {
			t.Fatalf("disabled route returned %d", code)
		}
	})
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	cfg := sshd.Config{HostKeyPath: HostKeyPath(dir), RequireHostKey: true, Store: db, Bus: bus,
		Git: noGit{}, PTY: noPTY{}, Runs: noRuns{}}
	if _, err = sshd.New(cfg); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("before preparation: %v", err)
	}
	if kind == "ecdsa" {
		private, keyErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if keyErr != nil {
			t.Fatal(keyErr)
		}
		block, keyErr := ssh.MarshalPrivateKey(private, "")
		if keyErr != nil {
			t.Fatal(keyErr)
		}
		if err = os.MkdirAll(filepath.Dir(cfg.HostKeyPath), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(cfg.HostKeyPath, pem.EncodeToMemory(block), 0600); err != nil {
			t.Fatal(err)
		}
	}
	keyOnDisk, err := sshd.LoadOrCreateHostKey(cfg.HostKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := sshd.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	path := filepath.Join(dir, "order.json")
	deps := Deps{Config: Config{OperatorFirstOwner: true, OperatorMembership: true, ProvisioningFile: path}, DataDir: dir, Store: db,
		SSHServer: func() *sshd.Server { return srv }}
	if kind == "advance" {
		deps.Store = advancingOwnerStore{db}
	}
	acc := edgeproto.Account{Provider: "github", Subject: "12345", Login: "first"}
	iss := provisiontest.New(t)
	serverID := edgeproto.ServerID(keyOnDisk.PublicKey())
	now := time.Now()
	st := iss.Statement(serverID, acc, now)
	st.NotAfter = st.IssuedAt.Add(6 * time.Second)
	provisiontest.Write(t, path, iss.FileOf(t, st, now))
	_, digest, err := provision.ReadOrder(path)
	if err != nil {
		t.Fatal(err)
	}
	var use edgeagent.FirstOwnerUse
	if _, err = srv.FirstOwner(path, true)(t.Context(), acc, nil, func(u edgeagent.FirstOwnerUse) error {
		use = u
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	req := operator.FirstOwnerRequest{MembershipRequest: operator.MembershipRequest{Team: st.TeamID, Provider: acc.Provider, Subject: acc.Subject},
		ServerID: serverID, StatementID: st.StatementID, ProvisioningSHA256: digest, Nonce: strings.Repeat("ab", 32)}
	body := func() string {
		b, marshalErr := json.Marshal(req)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		return string(b)
	}
	call := startLookupServer(t, deps, true)
	post := func(data string) (int, string) { return call(route, data) }
	const start = "/v1/membership/history/start"
	const position = "/v1/membership/position"
	const team = `{"team":"` + membershipTeam + `"}`
	noStart := func() {
		t.Helper()
		if code, out := call(start, team); code != http.StatusServiceUnavailable || out != "" {
			t.Fatalf("start returned %d %q", code, out)
		}
	}
	refuse := func(data string, want int) {
		t.Helper()
		if code, out := post(data); code != want || out != "" {
			t.Fatalf("lookup = %d %q, want %d and no body", code, out, want)
		}
	}
	refuse(body(), http.StatusConflict)
	// Reopen the state a completed enrollment leaves. The edge harness
	// separately exercises the live enrollment and interrupted writes.
	key, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	state := edgeagent.OpenState(dir)
	if err = state.Trust(key, nil, time.Time{}, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
	keyID := strings.NewReplacer("+", "-", "/", "_").Replace(strings.TrimPrefix(edgeproto.EdgeKeyFingerprint(key), "SHA256:"))
	ownerDir := filepath.Join(edgeagent.StateDir(dir), "keys", "sha256-"+keyID)
	if err = os.MkdirAll(ownerDir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path string, v any) {
		t.Helper()
		b, marshalErr := json.Marshal(v)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if writeErr := os.WriteFile(path, b, 0600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	write(filepath.Join(ownerDir, "owner.json"), map[string]string{"provider": acc.Provider, "subject": acc.Subject, "provisioning_sha256": digest})
	usePath := filepath.Join(edgeagent.StateDir(dir), "first_owner.json")
	write(usePath, use)
	refuse(body(), http.StatusConflict)
	noStart()
	if u, _, readErr := state.FirstOwnerUse(); readErr != nil || u.Taken {
		t.Fatalf("read finished an incomplete claim: %+v %v", u, readErr)
	}
	use.Taken = true
	write(usePath, use)
	check := func() firstOwnerAnswer {
		t.Helper()
		start := time.Now().Truncate(time.Second)
		code, out := post(body())
		var answer firstOwnerAnswer
		var fields map[string]string
		if code != http.StatusOK || json.Unmarshal([]byte(out), &answer) != nil || answer.FirstOwnerRequest != req ||
			json.Unmarshal([]byte(out), &fields) != nil || len(fields) != 9 ||
			answer.ClaimedAt.Before(st.IssuedAt) || !answer.ClaimedAt.Before(st.NotAfter) ||
			answer.ObservedAt.Before(start) || answer.ObservedAt.After(time.Now()) ||
			fields["claimed_at"] != answer.ClaimedAt.UTC().Format(time.RFC3339) ||
			fields["observed_at"] != answer.ObservedAt.UTC().Format(time.RFC3339) {
			t.Fatalf("lookup = %d %q", code, out)
		}
		return answer
	}
	first := check()
	if err = os.Rename(cfg.HostKeyPath, cfg.HostKeyPath+".held"); err != nil {
		t.Fatal(err)
	}
	noStart()
	refuse(body(), http.StatusConflict)
	if _, err = os.Stat(cfg.HostKeyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing key: %v", err)
	}
	if _, err = sshd.LoadOrCreateHostKey(cfg.HostKeyPath); err != nil {
		t.Fatal(err)
	}
	noStart()
	refuse(body(), http.StatusConflict)
	if err = os.Rename(cfg.HostKeyPath+".held", cfg.HostKeyPath); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{body() + body(), `{"nonce":"` + req.Nonce + `",` + body()[1:],
		`{"extra":"x",` + body()[1:], strings.Replace(body(), "nonce", "Nonce", 1),
		strings.Replace(body(), req.Nonce, strings.ToUpper(req.Nonce), 1), strings.Repeat(" ", 4096) + body()} {
		refuse(bad, http.StatusBadRequest)
	}
	for from, to := range map[string]string{req.Team: "tzzzzzzzzzzzz", req.ServerID: strings.Repeat("c", 26),
		req.StatementID: strings.Repeat("d", 26), req.ProvisioningSHA256: strings.Repeat("e", 64), req.Subject: "98765"} {
		refuse(strings.Replace(body(), from, to, 1), http.StatusConflict)
	}
	time.Sleep(time.Until(st.NotAfter))
	req.Nonce = strings.Repeat("ef", 32)
	if next := check(); next.ClaimedAt != first.ClaimedAt || next.ObservedAt.Before(st.NotAfter) {
		t.Fatalf("delayed read = %+v, first = %+v", next, first)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	refuse(body(), http.StatusConflict)
	noStart()
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if code, _ := call(position, team); code != http.StatusServiceUnavailable {
		t.Fatalf("position before start: %d", code)
	}
	code, original := call(start, team)
	var p store.MembershipPosition
	if code != http.StatusOK || !strings.HasSuffix(original, "\n") || json.Unmarshal([]byte(original), &p) != nil || p.Sequence != 1 {
		t.Fatalf("initial position: %d %q", code, original)
	}
	noStart()
	code, current := call(position, team)
	var nextPosition store.MembershipPosition
	if code != http.StatusOK || json.Unmarshal([]byte(current), &nextPosition) != nil || nextPosition.Stream != p.Stream {
		t.Fatalf("current position: %d %q", code, current)
	}
	if kind == "advance" {
		if nextPosition.Sequence != 2 || nextPosition.Prefix == p.Prefix {
			t.Fatalf("next position: %q", current)
		}
	} else if current != original {
		t.Fatalf("repeated position: %d %q", code, current)
	}
	req.Nonce = strings.Repeat("34", 32)
	if next := check(); next.ClaimedAt != first.ClaimedAt {
		t.Fatal("history changed the original acceptance")
	}
}
