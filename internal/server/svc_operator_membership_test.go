package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const membershipTeam = "tabcdefghijkl"

// startMembershipSocket serves operator.sock from dir and returns a
// function that posts body to /v1/membership.
func startMembershipSocket(t *testing.T, dir string, db store.Store, accepted, on bool) func(body string) (int, string) {
	t.Helper()
	return startLookupSocket(t, Deps{Config: Config{OperatorMembership: on}, DataDir: dir, Store: db}, accepted, "/v1/membership")
}

func startLookupSocket(t *testing.T, d Deps, accepted bool, path string) func(body string) (int, string) {
	t.Helper()
	post := startLookupServer(t, d, accepted)
	return func(body string) (int, string) {
		t.Helper()
		code, raw := post(path, body)
		return code, strings.TrimSpace(raw)
	}
}

func startLookupServer(t *testing.T, d Deps, accepted bool) func(path, body string) (int, string) {
	t.Helper()
	dir := d.DataDir
	if accepted {
		data := []byte(`{"seq":1,"team_id":"` + membershipTeam + `","operator-owns":true,"compute":"active","limits":{"vcpus":4}}`)
		if err := os.WriteFile(filepath.Join(dir, "operator.last.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	policy, err := operator.Open(filepath.Join(dir, "absent"), dir)
	if err != nil {
		t.Fatal(err)
	}
	d.Config.Operator = policy
	svc := &operatorService{d: d,
		apply: func(context.Context) error { return nil }}
	if err = svc.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	socket := filepath.Join(dir, "operator.sock")
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	t.Cleanup(client.CloseIdleConnections)
	return func(path, body string) (int, string) {
		t.Helper()
		resp, postErr := client.Post("http://localhost"+path, "application/json", strings.NewReader(body))
		if postErr != nil {
			t.Fatal(postErr)
		}
		defer func() { _ = resp.Body.Close() }()
		out, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if resp.StatusCode == http.StatusOK && resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control = %q", resp.Header.Get("Cache-Control"))
		}
		return resp.StatusCode, string(out)
	}
}

func membershipBody(team, subject string) string {
	return `{"team":"` + team + `","provider":"github","subject":"` + subject + `"}`
}

func TestOperatorMembershipPosition(t *testing.T) {
	ctx := t.Context()
	db, err := openStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	post := func(path string, on, accepted bool) func(string) (int, string) {
		return startLookupSocket(t, Deps{Config: Config{OperatorMembership: on}, DataDir: t.TempDir(), Store: db}, accepted, path)
	}
	const start = "/v1/membership/history/start"
	const read = "/v1/membership/position"
	const request = `{"team":"` + membershipTeam + `"}`
	for _, path := range []string{start, read} {
		if status, _ := post(path, false, true)(request); status != http.StatusNotFound {
			t.Fatalf("off %s: %d", path, status)
		}
		if status, _ := post(path, true, false)(request); status != http.StatusServiceUnavailable {
			t.Fatalf("no file %s: %d", path, status)
		}
	}
	begin, position := post(start, true, true), post(read, true, true)
	for _, call := range []func(string) (int, string){begin, position} {
		for _, body := range []string{`{}`, `{"Team":"` + membershipTeam + `"}`, `{"team":"` + membershipTeam + `","team":"` + membershipTeam + `"}`, request + request} {
			if status, _ := call(body); status != http.StatusBadRequest {
				t.Fatalf("invalid request: %d", status)
			}
		}
		if status, _ := call(`{"team":"tbbbbbbbbbbbb"}`); status != http.StatusConflict {
			t.Fatalf("other team: %d", status)
		}
	}
	if status, _ := position(request); status != http.StatusServiceUnavailable {
		t.Fatalf("history started implicitly: %d", status)
	}
	status, before := begin(request)
	var base store.MembershipPosition
	if status != http.StatusOK || json.Unmarshal([]byte(before), &base) != nil || base.Version != 1 || base.Sequence != 0 {
		t.Fatalf("initial position: %d", status)
	}
	if status, _ = begin(request); status == http.StatusOK {
		t.Fatal("replaced an existing stream")
	}
	member := &domain.Member{DisplayName: "member", TailnetLogin: "member@", Color: "#e6194b", Role: domain.RoleSuperAdmin}
	if err = db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	if err = db.BindIdentity(ctx, &domain.Identity{Member: member.ID, Provider: "github", Subject: "7001"}); err != nil {
		t.Fatal(err)
	}
	status, body := position(request)
	var got store.MembershipPosition
	if status != http.StatusOK || json.Unmarshal([]byte(body), &got) != nil || got.Stream != base.Stream || got.Sequence != 1 || got.Prefix == base.Prefix {
		t.Fatalf("next position: %d", status)
	}
	onlyPosition, err := json.Marshal(got)
	if err != nil || string(onlyPosition) != body {
		t.Fatal("unexpected position fields")
	}
}

func TestOperatorMembershipIsOffByDefault(t *testing.T) {
	dir := t.TempDir()
	db, err := openStore(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	post := startMembershipSocket(t, dir, db, true, false)
	if status, body := post(membershipBody(membershipTeam, "7001")); status != http.StatusNotFound {
		t.Fatalf("lookup with the option off = %d %q; want 404", status, body)
	}
}

func TestOperatorMembershipNeedsAnAcceptedFile(t *testing.T) {
	dir := t.TempDir()
	db, err := openStore(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	post := startMembershipSocket(t, dir, db, false, true)
	if status, body := post(membershipBody(membershipTeam, "7001")); status != http.StatusServiceUnavailable || body != operator.ErrNoTeam.Error() {
		t.Fatalf("lookup with no accepted file = %d %q; want 503", status, body)
	}
}

func TestOperatorMembershipNeedsTheStore(t *testing.T) {
	post := startMembershipSocket(t, t.TempDir(), nil, true, true)
	if status, body := post(membershipBody(membershipTeam, "7001")); status != http.StatusServiceUnavailable {
		t.Fatalf("lookup with no store = %d %q; want 503", status, body)
	}
}

func TestOperatorMembershipLookup(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)

	dir := t.TempDir()
	db, err := openStore(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	boss := &domain.Member{DisplayName: "boss", TailnetLogin: "boss@", Color: "#e6194b", Role: domain.RoleSuperAdmin}
	dev := &domain.Member{DisplayName: "dev", TailnetLogin: "dev@", Color: "#3cb44b", Role: domain.RoleCollaborator}
	for _, m := range []*domain.Member{boss, dev} {
		if err = db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.BindIdentity(ctx, &domain.Identity{Member: dev.ID, Provider: "github", Subject: "7001"}); err != nil {
		t.Fatal(err)
	}
	post := startMembershipSocket(t, dir, db, true, true)

	stored, err := db.LookupMembership(ctx, "github", "7001")
	if err != nil {
		t.Fatal(err)
	}
	answer := func(role, revision string) string {
		return `{"team":"` + membershipTeam + `","provider":"github","subject":"7001","member":{"role":"` + role + `","revision":"` + revision + `"}}`
	}
	for range 2 {
		if status, body := post(membershipBody(membershipTeam, "7001")); status != http.StatusOK || body != answer("collaborator", stored.Revision) {
			t.Fatalf("member = %d %s; want %s", status, body, answer("collaborator", stored.Revision))
		}
	}
	if status, body := post(membershipBody(membershipTeam, "7002")); status != http.StatusOK ||
		body != `{"team":"`+membershipTeam+`","provider":"github","subject":"7002","member":null}` {
		t.Fatalf("absent account = %d %s", status, body)
	}

	for _, role := range []domain.Role{domain.RoleViewer, domain.RoleCollaborator} {
		if _, err = db.SetMemberRole(ctx, dev.ID, role, ""); err != nil {
			t.Fatal(err)
		}
	}
	promoted, err := db.LookupMembership(ctx, "github", "7001")
	if err != nil || promoted.Revision == stored.Revision {
		t.Fatalf("after a downgrade and a promotion = %+v, %v; want a revision other than %s", promoted, err, stored.Revision)
	}
	if status, body := post(membershipBody(membershipTeam, "7001")); status != http.StatusOK || body != answer("collaborator", promoted.Revision) {
		t.Fatalf("member after role changes = %d %s", status, body)
	}

	for what, want := range map[string]int{
		membershipBody("tbbbbbbbbbbbb", "7001"):                                                               http.StatusConflict,
		membershipBody(membershipTeam, "07001"):                                                               http.StatusBadRequest,
		`{"team":"` + membershipTeam + `","provider":"github","subject":"7001","role":"admin"}`:               http.StatusBadRequest,
		`{"team":"` + membershipTeam + `","provider":"github","subject":"` + strings.Repeat("1", 5000) + `"}`: http.StatusBadRequest,
	} {
		if status, body := post(what); status != want || strings.Contains(body, "revision") {
			t.Errorf("request %.80s = %d %q; want %d", what, status, body, want)
		}
	}

	dev.Pending = true
	if err = db.UpdateMember(ctx, dev); err != nil {
		t.Fatal(err)
	}
	if status, body := post(membershipBody(membershipTeam, "7001")); status != http.StatusServiceUnavailable || strings.Contains(body, "role") {
		t.Fatalf("pending member = %d %q; want 503 with no member", status, body)
	}
	if strings.Contains(logged.String(), "7001") || strings.Contains(logged.String(), "7002") {
		t.Fatalf("the log names an account:\n%s", logged.String())
	}
}

func TestOperatorMembershipSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.db")
	db, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	dev := &domain.Member{DisplayName: "dev", TailnetLogin: "dev@", Color: "#3cb44b", Role: domain.RoleAdmin}
	if err = db.CreateMember(t.Context(), dev); err != nil {
		t.Fatal(err)
	}
	if err = db.BindIdentity(t.Context(), &domain.Identity{Member: dev.ID, Provider: "github", Subject: "7001"}); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(dir, "first")
	second := filepath.Join(dir, "second")
	for _, d := range []string{first, second} {
		if err = os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	status, before := startMembershipSocket(t, first, db, true, true)(membershipBody(membershipTeam, "7001"))
	if status != http.StatusOK || !strings.Contains(before, `"role":"admin"`) {
		t.Fatalf("before the restart = %d %s", status, before)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = openStore(path); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if status, after := startMembershipSocket(t, second, db, true, true)(membershipBody(membershipTeam, "7001")); status != http.StatusOK || after != before {
		t.Fatalf("after the restart = %d %s; want %s", status, after, before)
	}
}
