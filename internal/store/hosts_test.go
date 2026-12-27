package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

const testJoinHash = "hash-of-the-join-code"

func mustJoinHost(t *testing.T, db *DB, key string) *domain.Host {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	if err := db.SetHostJoinCode(ctx, testJoinHash, now.Add(time.Hour), 5, ""); err != nil {
		t.Fatalf("SetHostJoinCode: %v", err)
	}
	h := &domain.Host{Name: "rack-" + strings.TrimSpace(key)[60:], PublicKey: key, JoinedAddr: "192.0.2.7:4022"}
	if err := db.JoinHost(ctx, testJoinHash, h, now); err != nil {
		t.Fatalf("JoinHost: %v", err)
	}
	return h
}

func mustRegisterDevice(t *testing.T, db *DB, member domain.MemberID, subject, key string) error {
	t.Helper()
	ctx := context.Background()
	if err := db.BindIdentity(ctx, &domain.Identity{Member: member, Provider: "github", Subject: subject, Login: subject}); err != nil {
		t.Fatalf("BindIdentity: %v", err)
	}
	return db.RegisterDevice(ctx, &domain.Device{Member: member, Provider: "github", Subject: subject,
		Credential: key, Label: "laptop", Status: domain.DeviceApproved})
}

func TestHostMigrationFromV126(t *testing.T) {
	t.Parallel()
	const previous = 126
	path := filepath.Join(t.TempDir(), "aether.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'super_admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');`, testKey(t, "")); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v%d): %v", previous, err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	for _, table := range []string{"hosts", "host_join_codes", "host_workspaces", "host_members"} {
		var n int
		mustScan(t, db, &n, `SELECT COUNT(*) FROM `+table)
		if n != 0 {
			t.Errorf("%s has %d rows after the migration, want none", table, n)
		}
	}
	h := mustJoinHost(t, db, testKey(t, ""))
	if err := db.SetHostWorkspace(ctx, h.ID, "w1", true, "m1", time.Now()); err != nil {
		t.Fatalf("SetHostWorkspace on the migrated database: %v", err)
	}
	if err := db.SetHostMember(ctx, h.ID, "m1", true, time.Now()); err != nil {
		t.Fatalf("SetHostMember on the migrated database: %v", err)
	}
}

func TestNoHostAnswersEmpty(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	if hosts, err := db.ListHosts(ctx); err != nil || len(hosts) != 0 {
		t.Errorf("ListHosts = %v, %v; want none", hosts, err)
	}
	if ws, err := db.HostWorkspaces(ctx); err != nil || len(ws) != 0 {
		t.Errorf("HostWorkspaces = %v, %v; want none", ws, err)
	}
	if hosts, err := db.MemberHosts(ctx, m.ID); err != nil || len(hosts) != 0 {
		t.Errorf("MemberHosts = %v, %v; want none", hosts, err)
	}
	if _, err := db.GetHost(ctx, "host-none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetHost = %v, want ErrNotFound", err)
	}
	if _, err := db.GetHostByPublicKey(ctx, m.PublicKey); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetHostByPublicKey of a member's key = %v, want ErrNotFound", err)
	}
	h := &domain.Host{Name: "rack-2", PublicKey: testKey(t, "")}
	if err := db.JoinHost(ctx, testJoinHash, h, time.Now()); !errors.Is(err, ErrNoJoinCode) {
		t.Errorf("JoinHost with no code = %v, want ErrNoJoinCode", err)
	}
	// With no host, a member's key is still accepted as a device's and a
	// device's as a member's.
	if err := mustRegisterDevice(t, db, m.ID, "1", m.PublicKey); err != nil {
		t.Errorf("a device with its member's key = %v, want it registered", err)
	}
	deviceKey := testKey(t, "")
	if err := mustRegisterDevice(t, db, m.ID, "2", deviceKey); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateMember(ctx, &domain.Member{DisplayName: "Bob", PublicKey: deviceKey, Color: "#3cb44b", Role: domain.RoleCollaborator}); err != nil {
		t.Errorf("a member with a device's key = %v, want it created", err)
	}
}

func TestJoinHostSpendsTheCode(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()
	join := func(hash string, at time.Time) (*domain.Host, error) {
		h := &domain.Host{Name: "rack-2", PublicKey: testKey(t, "root@rack-2"), JoinedAddr: "192.0.2.7:4022"}
		return h, db.JoinHost(ctx, hash, h, at)
	}
	attempts := func() (n int) {
		mustScan(t, db, &n, `SELECT COALESCE((SELECT attempts_left FROM host_join_codes), -1)`)
		return n
	}

	if err := db.SetHostJoinCode(ctx, testJoinHash, now.Add(time.Minute), 2, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := join("wrong", now); !errors.Is(err, ErrJoinCodeWrong) || attempts() != 1 {
		t.Fatalf("first wrong try = %v with %d attempts left; want ErrJoinCodeWrong and 1", err, attempts())
	}
	if _, err := join("wrong", now); !errors.Is(err, ErrJoinCodeExhausted) || attempts() != 0 {
		t.Fatalf("the wrong try that spends the last attempt = %v with %d attempts left; want ErrJoinCodeExhausted and 0", err, attempts())
	}
	var kept int
	mustScan(t, db, &kept, `SELECT COUNT(*) FROM host_join_codes WHERE hash <> ''`)
	if kept != 0 {
		t.Fatal("the hash of an exhausted code is still stored")
	}
	if _, err := join(testJoinHash, now); !errors.Is(err, ErrJoinCodeExhausted) {
		t.Fatalf("the right code after the last attempt = %v, want ErrJoinCodeExhausted", err)
	}
	if _, err := join("", now); !errors.Is(err, ErrJoinCodeExhausted) {
		t.Fatalf("an empty hash against the forgotten one = %v, want ErrJoinCodeExhausted", err)
	}

	if err := db.SetHostJoinCode(ctx, testJoinHash, now.Add(time.Minute), 5, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := join(testJoinHash, now.Add(time.Minute)); !errors.Is(err, ErrJoinCodeExpired) || attempts() != -1 {
		t.Fatalf("an expired code = %v with %d attempts left; want ErrJoinCodeExpired and the code gone", err, attempts())
	}

	if err := db.SetHostJoinCode(ctx, "replaced", now.Add(time.Minute), 5, ""); err != nil {
		t.Fatal(err)
	}
	if err := db.SetHostJoinCode(ctx, testJoinHash, now.Add(time.Minute), 5, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := join("replaced", now); !errors.Is(err, ErrJoinCodeWrong) {
		t.Fatalf("a replaced code = %v, want ErrJoinCodeWrong", err)
	}
	h, err := join(testJoinHash, now)
	if err != nil {
		t.Fatalf("JoinHost: %v", err)
	}
	got, err := db.GetHost(ctx, h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != domain.HostJoined || got.SessionCap != 0 || got.Name != "rack-2" || got.JoinedAddr != "192.0.2.7:4022" ||
		!got.JoinedAt.Equal(now) || got.EnabledAt != nil || got.RemovedAt != nil || got.PublicKey != h.PublicKey {
		t.Fatalf("joined host = %+v", got)
	}
	if byKey, gerr := db.GetHostByPublicKey(ctx, h.PublicKey+" a comment"); gerr != nil || byKey.ID != h.ID {
		t.Fatalf("GetHostByPublicKey = %+v, %v", byKey, gerr)
	}
	if _, err = join(testJoinHash, now); !errors.Is(err, ErrNoJoinCode) {
		t.Fatalf("a code used once = %v, want ErrNoJoinCode", err)
	}

	// The SSH join carries no hostname: the first hello names the host,
	// and a later one does not rename it.
	if err = db.SetHostJoinCode(ctx, testJoinHash, now.Add(time.Minute), 5, ""); err != nil {
		t.Fatal(err)
	}
	unnamed := &domain.Host{PublicKey: testKey(t, "")}
	if err = db.JoinHost(ctx, testJoinHash, unnamed, now); err != nil {
		t.Fatalf("JoinHost without a name: %v", err)
	}
	for _, hostname := range []string{"rack-9", "renamed"} {
		if err = db.SetHostHello(ctx, unnamed.ID, hostname, "v0.12.0", 1, ""); err != nil {
			t.Fatal(err)
		}
	}
	if got, err = db.GetHost(ctx, unnamed.ID); err != nil || got.Name != "rack-9" {
		t.Fatalf("host named by its hello = %+v, %v; want rack-9", got, err)
	}
}

// A host's key is no member's and no device's, and the reverse: each of the
// three writes refuses it. A member's key may be a device's, as before
// there were hosts.
func TestKeyIsOneMemberDeviceOrHost(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()
	owner := mustCreateMember(t, db)
	deviceKey, hostKey := testKey(t, ""), testKey(t, "")
	if err := mustRegisterDevice(t, db, owner.ID, "1", deviceKey); err != nil {
		t.Fatalf("RegisterDevice: %v", err)
	}
	host := mustJoinHost(t, db, hostKey)

	newMember := func(key string) error {
		return db.CreateMember(ctx, &domain.Member{DisplayName: "Bob", PublicKey: key, Color: "#3cb44b", Role: domain.RoleCollaborator})
	}
	rekey := func(key string) error {
		m := *owner
		m.PublicKey = key
		return db.UpdateMember(ctx, &m)
	}
	newHost := func(key string) error {
		if err := db.SetHostJoinCode(ctx, testJoinHash, now.Add(time.Hour), 5, ""); err != nil {
			t.Fatal(err)
		}
		return db.JoinHost(ctx, testJoinHash, &domain.Host{Name: "rack-3", PublicKey: key}, now)
	}
	newDevice := func(subject, key string) error { return mustRegisterDevice(t, db, owner.ID, subject, key) }

	refused := map[string]error{
		"a member with a host's key":               newMember(hostKey),
		"a member changing to a host's key":        rekey(hostKey),
		"a device with a host's key and a comment": newDevice("2", hostKey+" root@rack-2\n"),
		"a device with a host's key":               newDevice("3", hostKey),
		"a host with a member's key":               newHost(owner.PublicKey),
		"a host with a device's key":               newHost(deviceKey),
		"a host with another host's key":           newHost(hostKey),
		"a member with a host's key and comment":   newMember(hostKey + " root@rack-2"),
		"a host with a member's key and a comment": newHost(owner.PublicKey + " ada@desk"),
	}
	// The edge path reads ErrConflict from a device's registration as a
	// concurrent first contact and reads the device back, which would
	// hide this refusal behind "not found".
	for what, err := range refused {
		if !errors.Is(err, ErrKeyHeld) || errors.Is(err, ErrConflict) {
			t.Errorf("%s = %v, want ErrKeyHeld and no ErrConflict", what, err)
		}
	}
	var code int
	mustScan(t, db, &code, `SELECT COUNT(*) FROM host_join_codes WHERE attempts_left = 5`)
	if code != 1 {
		t.Error("a join refused for its key spent the code")
	}

	if err := db.RemoveHost(ctx, host.ID, "", now); err != nil {
		t.Fatalf("RemoveHost: %v", err)
	}
	if err := newMember(hostKey); !errors.Is(err, ErrKeyHeld) {
		t.Errorf("a member with a removed host's key = %v, want ErrKeyHeld", err)
	}
	if err := newDevice("4", hostKey); !errors.Is(err, ErrKeyHeld) {
		t.Errorf("a device with a removed host's key = %v, want ErrKeyHeld", err)
	}
	if err := newHost(hostKey); !errors.Is(err, ErrKeyHeld) {
		t.Errorf("a removed host's key joining again = %v, want ErrKeyHeld", err)
	}

	if err := newDevice("5", owner.PublicKey); err != nil {
		t.Errorf("a device with a member's key = %v, want it registered as before", err)
	}
	if err := newMember(deviceKey); err != nil {
		t.Errorf("a member with a device's key = %v, want it created as before", err)
	}

	owner.DisplayName = "Ada L."
	if err := db.UpdateMember(ctx, owner); err != nil {
		t.Errorf("UpdateMember keeping its key = %v", err)
	}
	if err := rekey(testKey(t, "")); err != nil {
		t.Errorf("UpdateMember to a free key = %v", err)
	}
	gone := *owner
	gone.ID = "mem-none"
	if err := db.UpdateMember(ctx, &gone); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateMember of no member = %v, want ErrNotFound", err)
	}
}

func TestUpdateAndRemoveHost(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()
	admin := mustCreateSuperAdmin(t, db)
	other := mustCreateTeammate(t, db)
	w := mustCreateWorkspace(t, db)
	h := mustJoinHost(t, db, testKey(t, ""))
	named, on, joined, bogus := domain.HostNamed, domain.HostOn, domain.HostJoined, domain.HostMode("lost")
	name, empty, sessions, negative := "big box", "", 4, -1

	if _, err := db.UpdateHost(ctx, h.ID, domain.HostChange{Mode: &named}, other.ID, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateHost by a collaborator = %v, want ErrConflict", err)
	}
	for what, change := range map[string]domain.HostChange{
		"back to joined": {Mode: &joined}, "an unknown mode": {Mode: &bogus},
		"an empty name": {Name: &empty}, "a negative cap": {SessionCap: &negative},
	} {
		if _, err := db.UpdateHost(ctx, h.ID, change, admin.ID, now); err == nil {
			t.Errorf("UpdateHost with %s succeeded", what)
		}
	}
	got, err := db.UpdateHost(ctx, h.ID, domain.HostChange{Name: &name, Mode: &named, SessionCap: &sessions}, admin.ID, now)
	if err != nil {
		t.Fatalf("UpdateHost: %v", err)
	}
	if got.Name != name || got.Mode != domain.HostNamed || got.SessionCap != 4 || got.EnabledBy != admin.ID ||
		got.EnabledAt == nil || !got.EnabledAt.Equal(now) {
		t.Fatalf("updated host = %+v", got)
	}
	if _, err = db.UpdateHost(ctx, h.ID, domain.HostChange{Mode: &on}, "", now.Add(time.Hour)); err != nil {
		t.Fatalf("UpdateHost by the machine administrator: %v", err)
	}
	stored, err := db.GetHost(ctx, h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name != name || stored.Mode != domain.HostOn || stored.SessionCap != 4 || stored.EnabledBy != admin.ID ||
		!stored.EnabledAt.Equal(now) {
		t.Fatalf("stored host = %+v; want the mode changed and the first enabling kept", stored)
	}

	if err = db.SetHostHello(ctx, h.ID, "rack-2.example", "v0.12.0", 1, "100.64.0.9:51000"); err != nil {
		t.Fatalf("SetHostHello: %v", err)
	}
	if err = db.TouchHost(ctx, h.ID, now); err != nil {
		t.Fatalf("TouchHost: %v", err)
	}
	if stored, err = db.GetHost(ctx, h.ID); err != nil || stored.Name != name || stored.Release != "v0.12.0" || stored.Protocol != 1 ||
		stored.LastAddr != "100.64.0.9:51000" || stored.LastSeenAt == nil || !stored.LastSeenAt.Equal(now) {
		t.Fatalf("host after hello and heartbeat = %+v, %v", stored, err)
	}

	if err = db.SetHostWorkspace(ctx, h.ID, w.ID, true, admin.ID, now); err != nil {
		t.Fatal(err)
	}
	if err = db.SetHostMember(ctx, h.ID, other.ID, true, now); err != nil {
		t.Fatal(err)
	}
	if err = db.RemoveHost(ctx, h.ID, other.ID, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("RemoveHost by a collaborator = %v, want ErrConflict", err)
	}
	if err = db.RemoveHost(ctx, h.ID, admin.ID, now); err != nil {
		t.Fatalf("RemoveHost: %v", err)
	}
	if hosts, lerr := db.ListHosts(ctx); lerr != nil || len(hosts) != 0 {
		t.Errorf("ListHosts after the removal = %v, %v; want none", hosts, lerr)
	}
	if ws, lerr := db.HostWorkspaces(ctx); lerr != nil || len(ws) != 0 {
		t.Errorf("HostWorkspaces after the removal = %v, %v; want none", ws, lerr)
	}
	if hosts, lerr := db.MemberHosts(ctx, other.ID); lerr != nil || len(hosts) != 0 {
		t.Errorf("MemberHosts after the removal = %v, %v; want none", hosts, lerr)
	}
	if byKey, gerr := db.GetHostByPublicKey(ctx, h.PublicKey); gerr != nil || byKey.RemovedAt == nil || !byKey.RemovedAt.Equal(now) {
		t.Errorf("GetHostByPublicKey of a removed host = %+v, %v; want the row with its removal time", byKey, gerr)
	}
	for what, err := range map[string]error{
		"RemoveHost":           db.RemoveHost(ctx, h.ID, admin.ID, now),
		"SetHostHello":         db.SetHostHello(ctx, h.ID, "", "v0.12.1", 1, ""),
		"SetHostWorkspace":     db.SetHostWorkspace(ctx, h.ID, w.ID, true, admin.ID, now),
		"SetHostMember":        db.SetHostMember(ctx, h.ID, other.ID, true, now),
		"TouchHost of no host": db.TouchHost(ctx, "host-none", now),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s on a removed host = %v, want ErrNotFound", what, err)
		}
	}
	if _, err = db.UpdateHost(ctx, h.ID, domain.HostChange{Mode: &on}, admin.ID, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateHost on a removed host = %v, want ErrNotFound", err)
	}
}

func TestHostAllowLists(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now()
	admin := mustCreateSuperAdmin(t, db)
	other := mustCreateTeammate(t, db)
	w := mustCreateWorkspace(t, db)
	first, second := mustJoinHost(t, db, testKey(t, "")), mustJoinHost(t, db, testKey(t, ""))
	if first.ID > second.ID {
		first, second = second, first
	}

	if err := db.SetHostWorkspace(ctx, first.ID, w.ID, true, other.ID, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("SetHostWorkspace by a collaborator = %v, want ErrConflict", err)
	}
	for range 2 {
		if err := db.SetHostWorkspace(ctx, first.ID, w.ID, false, admin.ID, now); err != nil {
			t.Fatalf("SetHostWorkspace: %v", err)
		}
		if err := db.SetHostMember(ctx, first.ID, other.ID, false, now); err != nil {
			t.Fatalf("SetHostMember: %v", err)
		}
	}
	if err := db.SetHostMember(ctx, second.ID, admin.ID, false, now); err != nil {
		t.Fatal(err)
	}
	takes := func(host domain.HostID, ws domain.WorkspaceID, want bool, members ...domain.MemberID) {
		t.Helper()
		if got, err := db.MachineTakes(ctx, host, ws, members...); err != nil || got != want {
			t.Fatalf("MachineTakes(%s, %q, %v) = %v, %v; want %v", host, ws, members, got, err, want)
		}
	}
	takes(second.ID, w.ID, false, other.ID)
	if err := db.SetHostMember(ctx, second.ID, other.ID, true, now); err != nil {
		t.Fatal(err)
	}
	if err := db.SetHostMember(ctx, first.ID, admin.ID, true, now); err != nil {
		t.Fatal(err)
	}
	takes(second.ID, w.ID, true, other.ID, other.ID)
	takes(first.ID, w.ID, false, admin.ID)
	takes(first.ID, "ws-other", true, admin.ID)
	takes(first.ID, "ws-other", false, admin.ID, other.ID)
	for what, err := range map[string]error{
		"an unknown workspace": db.SetHostWorkspace(ctx, first.ID, "ws-none", true, admin.ID, now),
		"an unknown member":    db.SetHostMember(ctx, first.ID, "mem-none", true, now),
		"an unknown host":      db.SetHostMember(ctx, "host-none", other.ID, true, now),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("allowing %s = %v, want ErrNotFound", what, err)
		}
	}
	ws, err := db.HostWorkspaces(ctx)
	if err != nil || len(ws) != 1 || !slices.Equal(ws[second.ID], []domain.WorkspaceID{w.ID}) {
		t.Fatalf("HostWorkspaces = %v, %v", ws, err)
	}
	if hosts, herr := db.MemberHosts(ctx, other.ID); herr != nil || !slices.Equal(hosts, []domain.HostID{second.ID}) {
		t.Fatalf("MemberHosts = %v, %v", hosts, herr)
	}

	// A merge leaves the survivor's home with what the survivor said: the
	// absorbed member's choices go with their home.
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = mergeRows(ctx, tx, *admin, *other, admin.Role, false, now); err != nil {
		t.Fatalf("mergeRows: %v", err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if hosts, herr := db.MemberHosts(ctx, admin.ID); herr != nil || !slices.Equal(hosts, []domain.HostID{first.ID}) {
		t.Fatalf("the survivor's MemberHosts = %v, %v; want only the host the survivor allowed", hosts, herr)
	}
	for range 2 {
		if err = db.SetHostMember(ctx, second.ID, admin.ID, true, now); err != nil {
			t.Fatalf("allow again: %v", err)
		}
	}
	takes(second.ID, w.ID, true, admin.ID)
	if err = db.DeleteWorkspace(ctx, w.ID); err != nil {
		t.Fatalf("DeleteWorkspace: %v", err)
	}
	if ws, err = db.HostWorkspaces(ctx); err != nil || len(ws) != 0 {
		t.Fatalf("HostWorkspaces after its workspace was deleted = %v, %v; want none", ws, err)
	}
}

func TestMachineNamesKeepSelectorsDistinct(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	h := mustJoinHost(t, db, testKey(t, ""))
	other := mustJoinHost(t, db, testKey(t, ""))
	now := time.Now()
	for _, name := range []string{"server", "Main machine", "Automatic", string(other.ID)} {
		if _, err := db.UpdateHost(ctx, h.ID, domain.HostChange{Name: &name}, "", now); err == nil {
			t.Errorf("renamed a machine to %q", name)
		}
		if err := db.SetHostJoinCode(ctx, testJoinHash, now.Add(time.Minute), 1, ""); err != nil {
			t.Fatal(err)
		}
		if err := db.JoinHost(ctx, testJoinHash, &domain.Host{Name: name, PublicKey: testKey(t, "")}, now); err == nil {
			t.Errorf("joined as %q", name)
		}
	}
}
