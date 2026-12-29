package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func joinTestHost(t *testing.T, e *testEnv, name string) *domain.Host {
	t.Helper()
	ctx := context.Background()
	if err := e.db.SetHostJoinCode(ctx, "hash-"+name, time.Now().Add(time.Hour), 5, ""); err != nil {
		t.Fatal(err)
	}
	h := &domain.Host{Name: name, PublicKey: string(ssh.MarshalAuthorizedKey(newSigner(t).PublicKey()))}
	if err := e.db.JoinHost(ctx, "hash-"+name, h, time.Now()); err != nil {
		t.Fatal(err)
	}
	return h
}

func hostCall(t *testing.T, caller *Local, method string, params any) (json.RawMessage, *protocol.Error) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return caller.Call(context.Background(), method, raw)
}

func listHostsAs(t *testing.T, caller *Local) []protocol.Host {
	t.Helper()
	raw, perr := hostCall(t, caller, protocol.MethodHostList, struct{}{})
	if perr != nil {
		t.Fatalf("host.list: %v", perr)
	}
	var res protocol.HostListResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	return res.Hosts
}

// A server with no host answers host.list with an empty list, records no
// audit entry for it, and has no host after.
func TestHostListWithNoHost(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	for _, caller := range []*Local{e.srv.Local(e.member.ID), e.srv.Local(bob.ID)} {
		raw, perr := hostCall(t, caller, protocol.MethodHostList, struct{}{})
		if perr != nil || string(raw) != `{"hosts":[]}` {
			t.Fatalf("host.list = %s, %v; want an empty list", raw, perr)
		}
	}
	entries, err := e.db.ListAudit(context.Background(), store.AuditQuery{Limit: 50})
	if err != nil || len(entries) != 0 {
		t.Fatalf("audit = %v, %v; want none", entries, err)
	}
	if hosts, err := e.db.ListHosts(context.Background()); err != nil || len(hosts) != 0 {
		t.Fatalf("hosts = %v, %v", hosts, err)
	}
}

// Every host method, from every kind of caller: a member and an admin on
// the dashboard, the super admin's assistant, a connector with every
// scope, a member waiting for approval, and a super admin on a device
// signing in at the edge registered.
func TestHostMethodsAuthorization(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	ctx := context.Background()
	_, collab := addMember(t, e, "Cleo", domain.RoleCollaborator, false)
	_, admin := addMember(t, e, "Abe", domain.RoleAdmin, false)
	_, pending := addMember(t, e, "Pat", domain.RoleSuperAdmin, true)
	if err := identities(t, e).BindIdentity(ctx, &domain.Identity{Member: e.member.ID, Provider: "github", Subject: "3003", Login: "sup"}); err != nil {
		t.Fatal(err)
	}
	dev := &domain.Device{Member: e.member.ID, Provider: "github", Subject: "3003",
		Credential: edgeproto.DeviceKeyLine(newSigner(t).PublicKey()), Label: "laptop", Status: domain.DeviceRegistered}
	if err := identities(t, e).RegisterDevice(ctx, dev); err != nil {
		t.Fatal(err)
	}
	h := joinTestHost(t, e, "box")
	id := string(h.ID)
	mode := "named"
	params := map[string]any{
		protocol.MethodHostList:         struct{}{},
		protocol.MethodHostSet:          protocol.HostSetParams{HostID: id, Mode: &mode},
		protocol.MethodHostWorkspaceSet: protocol.HostWorkspaceSetParams{HostID: id, WorkspaceID: string(e.ws.ID), Allowed: true},
		protocol.MethodHostMemberSet:    protocol.HostMemberSetParams{HostID: id, Allowed: true},
		protocol.MethodHostRemove:       protocol.HostRemoveParams{HostID: id},
		protocol.MethodHostJoinCode:     protocol.HostJoinCodeParams{Address: "server.example:2222"},
	}
	// host.remove last: after it the host is gone.
	methods := []string{protocol.MethodHostList, protocol.MethodHostSet, protocol.MethodHostWorkspaceSet,
		protocol.MethodHostMemberSet, protocol.MethodHostJoinCode, protocol.MethodHostRemove}
	const (
		ok          = ""
		superOnly   = "requires the super_admin role"
		noAssistant = "the assistant cannot change a host"
		noConnector = "cannot call this method; no connector can"
		isPending   = "this member is pending, and nobody admitted it"
	)
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	device := func(method string, raw json.RawMessage) *protocol.Error {
		_, perr := e.srv.dispatch(withDevice(e.member.ID, dev), e.member.ID, method, raw)
		return perr
	}
	for _, tc := range []struct {
		name string
		call func(method string, raw json.RawMessage) *protocol.Error
		want map[string]string
	}{
		{"collaborator", localCall(e.srv.Local(collab.ID)), map[string]string{
			protocol.MethodHostSet: superOnly, protocol.MethodHostJoinCode: superOnly, protocol.MethodHostWorkspaceSet: superOnly, protocol.MethodHostRemove: superOnly}},
		{"admin", localCall(e.srv.Local(admin.ID)), map[string]string{
			protocol.MethodHostSet: superOnly, protocol.MethodHostJoinCode: superOnly, protocol.MethodHostWorkspaceSet: superOnly, protocol.MethodHostRemove: superOnly}},
		{"assistant", localCall(e.srv.AssistantLocal(e.member.ID)), map[string]string{
			protocol.MethodHostSet: noAssistant, protocol.MethodHostJoinCode: noAssistant, protocol.MethodHostWorkspaceSet: noAssistant,
			protocol.MethodHostMemberSet: noAssistant, protocol.MethodHostRemove: noAssistant}},
		{"connector", localCall(connector), map[string]string{protocol.MethodHostList: noConnector,
			protocol.MethodHostSet: noConnector, protocol.MethodHostJoinCode: noConnector, protocol.MethodHostWorkspaceSet: noConnector,
			protocol.MethodHostMemberSet: noConnector, protocol.MethodHostRemove: noConnector}},
		{"pending member", localCall(e.srv.Local(pending.ID)), map[string]string{protocol.MethodHostList: isPending,
			protocol.MethodHostSet: isPending, protocol.MethodHostJoinCode: isPending, protocol.MethodHostWorkspaceSet: isPending,
			protocol.MethodHostMemberSet: isPending, protocol.MethodHostRemove: isPending}},
		{"super admin on a registered device", device, map[string]string{}},
	} {
		for _, method := range methods {
			raw, err := json.Marshal(params[method])
			if err != nil {
				t.Fatal(err)
			}
			perr := tc.call(method, raw)
			want := tc.want[method]
			switch {
			case want == ok && perr != nil:
				t.Errorf("%s %s = %v, want success", tc.name, method, perr)
			case want != ok && (perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, want)):
				t.Errorf("%s %s = %v, want CodeDenied %q", tc.name, method, perr, want)
			}
		}
	}
	if got, err := e.db.GetHost(ctx, h.ID); err != nil || got.RemovedAt == nil || got.Mode != domain.HostNamed {
		t.Fatalf("host after the super admin's calls = %+v, %v", got, err)
	}
}

func localCall(l *Local) func(string, json.RawMessage) *protocol.Error {
	return func(method string, raw json.RawMessage) *protocol.Error {
		_, perr := l.Call(context.Background(), method, raw)
		return perr
	}
}

// A host takes every workspace and member until one is refused. A super
// admin sees each host's allowed workspaces and a member does not; each
// member's own switch is theirs alone, and nobody's call sets another's.
func TestHostListShapesForTheCaller(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	h := joinTestHost(t, e, "box")
	super, member := e.srv.Local(e.member.ID), e.srv.Local(bob.ID)
	if unset := listHostsAs(t, member); len(unset) != 1 || !unset[0].HomeAllowed {
		t.Fatalf("host.list before anyone answered = %+v; want the home allowed", unset)
	}
	for _, allowed := range []bool{false, true} {
		raw, perr := hostCall(t, super, protocol.MethodHostWorkspaceSet,
			protocol.HostWorkspaceSetParams{HostID: string(h.ID), WorkspaceID: string(e.ws.ID), Allowed: allowed})
		if perr != nil {
			t.Fatal(perr)
		}
		var set protocol.Host
		if err := json.Unmarshal(raw, &set); err != nil || slices.Contains(set.Workspaces, string(e.ws.ID)) != allowed {
			t.Fatalf("host.workspace.set to %v = %s, %v", allowed, raw, err)
		}
	}
	// A member_id in the params is not a field: Bob's call sets Bob's.
	if _, perr := member.Call(context.Background(), protocol.MethodHostMemberSet,
		json.RawMessage(`{"host_id":"`+string(h.ID)+`","allowed":false,"member_id":"`+string(e.member.ID)+`"}`)); perr != nil {
		t.Fatal(perr)
	}
	for method, params := range map[string]string{
		protocol.MethodHostMemberSet:    `{"host_id":"` + string(h.ID) + `"}`,
		protocol.MethodHostWorkspaceSet: `{"host_id":"` + string(h.ID) + `","workspace_id":"` + string(e.ws.ID) + `","allowed":null}`,
	} {
		caller := super
		if method == protocol.MethodHostMemberSet {
			caller = member
		}
		if _, perr := caller.Call(context.Background(), method, json.RawMessage(params)); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Fatalf("%s without allowed = %v, want CodeInvalidParams", method, perr)
		}
	}
	mine := listHostsAs(t, member)
	if len(mine) != 1 || mine[0].HomeAllowed || mine[0].Workspaces != nil || mine[0].Link != protocol.HostLinkNever ||
		mine[0].Mode != string(domain.HostJoined) || !strings.HasPrefix(mine[0].Fingerprint, "SHA256:") {
		t.Fatalf("member's host.list = %+v", mine)
	}
	theirs := listHostsAs(t, super)
	if len(theirs) != 1 || !theirs[0].HomeAllowed || !slices.Equal(theirs[0].Workspaces, []string{string(e.ws.ID)}) {
		t.Fatalf("super admin's host.list = %+v", theirs)
	}
	// A member's own "no" is theirs alone, and a workspace's "no" leaves the list.
	for caller, c := range map[*Local][2]string{
		member: {protocol.MethodHostMemberSet, `{"host_id":"` + string(h.ID) + `","allowed":false}`},
		super:  {protocol.MethodHostWorkspaceSet, `{"host_id":"` + string(h.ID) + `","workspace_id":"` + string(e.ws.ID) + `","allowed":false}`},
	} {
		if _, perr := caller.Call(context.Background(), c[0], json.RawMessage(c[1])); perr != nil {
			t.Fatalf("%s: %v", c[0], perr)
		}
	}
	if mine, theirs = listHostsAs(t, member), listHostsAs(t, super); mine[0].HomeAllowed || !theirs[0].HomeAllowed || len(theirs[0].Workspaces) != 0 {
		t.Fatalf("after both refusals: member %+v, super admin %+v", mine, theirs)
	}
	mode := "joined"
	if _, perr := hostCall(t, super, protocol.MethodHostSet, protocol.HostSetParams{HostID: string(h.ID), Mode: &mode}); perr == nil ||
		perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("host.set back to joined = %v, want CodeInvalidParams", perr)
	}
	if _, perr := hostCall(t, super, protocol.MethodHostSet, protocol.HostSetParams{HostID: "host-none", Mode: new("off")}); perr == nil ||
		perr.Code != protocol.CodeNotFound {
		t.Fatalf("host.set of no host = %v, want CodeNotFound", perr)
	}
}

// Each change is audited whoever makes it, as a security entry naming the
// host; host.list is not.
func TestHostChangesAreAudited(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	h := joinTestHost(t, e, "box")
	id := string(h.ID)
	super := e.srv.Local(e.member.ID)
	calls := []struct {
		method string
		params any
	}{
		{protocol.MethodHostList, struct{}{}},
		{protocol.MethodHostSet, protocol.HostSetParams{HostID: id, SessionCap: new(3)}},
		{protocol.MethodHostWorkspaceSet, protocol.HostWorkspaceSetParams{HostID: id, WorkspaceID: string(e.ws.ID), Allowed: true}},
		{protocol.MethodHostMemberSet, protocol.HostMemberSetParams{HostID: id, Allowed: true}},
		{protocol.MethodHostRemove, protocol.HostRemoveParams{HostID: id}},
	}
	for _, c := range calls {
		if _, perr := hostCall(t, super, c.method, c.params); perr != nil {
			t.Fatalf("%s: %v", c.method, perr)
		}
	}
	entries, err := e.db.ListAudit(context.Background(), store.AuditQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range entries {
		if a.Target != id || !a.Security || a.Member != e.member.ID || a.Via != ViaDashboard {
			t.Errorf("audit entry = %+v", a)
		}
		if a.Method == protocol.MethodHostWorkspaceSet && a.WorkspaceID != string(e.ws.ID) {
			t.Errorf("host.workspace.set entry workspace = %q", a.WorkspaceID)
		}
		got = append(got, a.Method)
	}
	slices.Sort(got)
	want := []string{protocol.MethodHostMemberSet, protocol.MethodHostRemove, protocol.MethodHostSet, protocol.MethodHostWorkspaceSet}
	if !slices.Equal(got, want) {
		t.Fatalf("audited %v, want %v", got, want)
	}
}

// No host method is open to a connector: connectorMethodScopes is an
// allow list.
func TestNoHostMethodIsAConnectorScope(t *testing.T) {
	for _, method := range []string{protocol.MethodHostList, protocol.MethodHostSet, protocol.MethodHostRemove,
		protocol.MethodHostWorkspaceSet, protocol.MethodHostMemberSet} {
		if _, listed := connectorMethodScopes[method]; listed {
			t.Errorf("connectorMethodScopes lists %s", method)
		}
	}
}

// A connected host's link state reaches every member, but only a super
// admin reads why it cannot run session VMs, which can name a path.
func TestHostWireShapesTheLinkState(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 3, 4, 0, 0, 0, time.UTC)
	h := &domain.Host{ID: "host-a", Name: "box", Mode: domain.HostOn, JoinedAt: at}
	link := HostLinkState{Link: protocol.HostLinkConnected, Since: at, RoundTrip: 1500 * time.Microsecond,
		Report: &protocol.HostReport{MemTotalBytes: 8 << 30, VMHostError: "open /dev/kvm: permission denied"}, ReportAt: at,
		Refusal: "another machine is connected with this host's key", RefusalAt: at}
	member := hostView{home: []domain.HostID{"host-a"}}.wire(h, link)
	if member.Link != protocol.HostLinkConnected || member.RoundTripMillis != 1.5 || !member.HomeAllowed ||
		member.Refusal != link.Refusal || member.Report.MemTotalBytes != 8<<30 ||
		strings.Contains(member.Report.VMHostError, "/dev/kvm") || member.Report.VMHostError == "" {
		t.Fatalf("member's host = %+v, report %+v", member, member.Report)
	}
	super := hostView{superAdmin: true, workspaces: map[domain.HostID][]domain.WorkspaceID{"host-a": {"ws-1"}}}.wire(h, link)
	if super.Report.VMHostError != link.Report.VMHostError || !slices.Equal(super.Workspaces, []string{"ws-1"}) || super.HomeAllowed {
		t.Fatalf("super admin's host = %+v, report %+v", super, super.Report)
	}
	if link.Report.VMHostError != "open /dev/kvm: permission denied" {
		t.Fatal("wire changed the link's own report")
	}
}

func TestAHostShowsHowManySessionsItHolds(t *testing.T) {
	t.Parallel()
	v := hostView{sessions: map[domain.HostID]int{"host-a": 5}}
	if a, b := v.wire(&domain.Host{ID: "host-a"}, HostLinkState{}), v.wire(&domain.Host{ID: "host-b"}, HostLinkState{}); a.Sessions != 5 || b.Sessions != 0 {
		t.Fatalf("sessions = %d and %d; want 5 and 0", a.Sessions, b.Sessions)
	}
}

// A code the dashboard made joins a machine as one the console printed
// does, a second code replaces the first, and neither reaches the audit
// history.
func TestHostJoinCode(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	ctx := context.Background()
	super := e.srv.Local(e.member.ID)
	var info protocol.ServerInfoResult
	if err := controlClient(t, e).Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil || !slices.Contains(info.Features, protocol.FeatureMachineManagement) {
		t.Fatalf("machine management: %v, %v", info.Features, err)
	}
	newCode := func(address string) (protocol.HostJoinCodeResult, *protocol.Error) {
		t.Helper()
		raw, perr := hostCall(t, super, protocol.MethodHostJoinCode, protocol.HostJoinCodeParams{Address: address})
		var res protocol.HostJoinCodeResult
		if perr == nil {
			if err := json.Unmarshal(raw, &res); err != nil {
				t.Fatal(err)
			}
		}
		return res, perr
	}
	for _, bad := range []string{"server.example", ":2222", "server.example:0", "a b:2222", "$(id):2222"} {
		if _, perr := newCode(bad); perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "want the host:port") {
			t.Errorf("host.join_code %q = %v", bad, perr)
		}
	}
	want, addressErr := hostproto.DefaultJoinAddress(e.addr)
	if addressErr != nil {
		t.Fatal(addressErr)
	}
	first, perr := newCode("")
	if perr != nil || first.Address != want {
		t.Fatalf("join address = %q, %v; want %q", first.Address, perr, want)
	}
	second, perr := newCode("server.example:2222")
	if perr != nil || second.Address != "server.example:2222" || time.Until(second.ExpiresAt) <= 0 {
		t.Fatalf("join address %q expires at %v, %v", second.Address, second.ExpiresAt, perr)
	}
	if _, id, err := hostproto.ParseJoinCode(second.Code); err != nil || id != edgeproto.ServerID(e.srv.HostKey().PublicKey()) {
		t.Fatalf("code names server %q, %v", id, err)
	}
	join := func(code string) error {
		h := &domain.Host{Name: "box", PublicKey: string(ssh.MarshalAuthorizedKey(newSigner(t).PublicKey()))}
		return e.db.JoinHost(ctx, hostproto.HashJoinCode(code), h, time.Now())
	}
	if err := join(first.Code); !errors.Is(err, store.ErrJoinCodeWrong) {
		t.Fatalf("join with the replaced code = %v", err)
	}
	if err := join(second.Code); err != nil {
		t.Fatalf("join with the code = %v", err)
	}
	entries, err := e.db.ListAudit(ctx, store.AuditQuery{Limit: 50})
	if err != nil || len(entries) == 0 {
		t.Fatalf("audit = %v, %v", entries, err)
	}
	for _, entry := range entries {
		if entry.Method != protocol.MethodHostJoinCode || strings.Contains(entry.Target, "-") {
			t.Errorf("audit entry %+v", entry)
		}
	}
}

// Removing a machine puts each open session on it in its owner's Needs you,
// once, paused or not, and in nobody else's; one that is only out of reach
// asks nothing of anybody.
func TestAttentionListsASessionWhoseMachineWasRemoved(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	ctx := context.Background()
	h := joinTestHost(t, e, "old-box")
	run := *e.run
	run.ID, run.Branch, run.ChosenMachine = "", "on-a-machine", h.ID
	if err := e.db.CreateRun(ctx, &run); err != nil {
		t.Fatal(err)
	}
	listed := func(member domain.MemberID) (protocol.AttentionItem, bool) {
		t.Helper()
		it, ok := attentionItems(t, e, member, protocol.AttentionListParams{})[run.ID]
		return it, ok
	}
	if it, ok := listed(e.member.ID); ok {
		t.Fatalf("a session on an unreachable machine is listed: %+v", it)
	}
	if err := e.db.RemoveHost(ctx, h.ID, e.member.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	it, ok := listed(e.member.ID)
	if !ok || it.Kind != protocol.AttentionKindMachineGone || it.Reason != "old-box is gone. Start again to go on from the last save." || it.Since == "" {
		t.Fatalf("the owner's item = %+v, %t", it, ok)
	}
	if it, ok := listed(bob.ID); ok {
		t.Fatalf("another member's item = %+v", it)
	}
}

type demoteAfterHostCheck struct {
	store.Store
	demote func()
}

func (s demoteAfterHostCheck) GetMember(ctx context.Context, id domain.MemberID) (*domain.Member, error) {
	m, err := s.Store.GetMember(ctx, id)
	s.demote()
	return m, err
}

func TestHostJoinCodeRequiresTheRoleAtWrite(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	_, other := addMember(t, e, "Lee", domain.RoleSuperAdmin, false)
	ctx := t.Context()
	if err := e.db.SetHostJoinCode(ctx, "original", time.Now().Add(time.Minute), 1, ""); err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: e.srv.cfg, hostKey: e.srv.hostKey}
	s.cfg.Store = demoteAfterHostCheck{s.cfg.Store, func() {
		if _, err := e.db.SetMemberRole(ctx, e.member.ID, domain.RoleAdmin, other.ID); err != nil {
			t.Fatal(err)
		}
	}}
	if _, perr := s.hostJoinCode(ctx, e.member.ID, json.RawMessage(`{"address":"server.example:2222"}`)); perr == nil {
		t.Error("join code replaced after the role changed")
	}
	if err := e.db.JoinHost(ctx, "original", &domain.Host{Name: "studio", PublicKey: string(ssh.MarshalAuthorizedKey(newSigner(t).PublicKey()))}, time.Now()); err != nil {
		t.Fatalf("original code: %v", err)
	}
}

func TestHostJoinCodeChecksTheDefaultAddress(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	s := &Server{cfg: e.srv.cfg, hostKey: e.srv.hostKey}
	s.cfg.Addr = ":0"
	if _, perr := s.hostJoinCode(t.Context(), e.member.ID, json.RawMessage(`{}`)); perr == nil || !strings.Contains(perr.Message, "want the host:port") {
		t.Fatalf("default address: %v", perr)
	}
}

func TestHostListTracksTheSessionLinkBetweenHeartbeats(t *testing.T) {
	t.Parallel()
	s := &Server{hosts: newHostRegistry()}
	h := &domain.Host{ID: "host-a", Mode: domain.HostOn}
	at := time.Now()
	s.hosts.hosts[h.ID] = &hostLink{control: &hostConn{}, heard: at, up: at}
	for _, reached := range []bool{true, false, true} {
		s.cfg.MachineReached = func(context.Context, domain.HostID) bool { return reached }
		got := s.hostWire(t.Context(), hostView{}, h)
		raw, err := json.Marshal(got)
		var state struct {
			Down bool `json:"session_link_down"`
		}
		if err != nil || json.Unmarshal(raw, &state) != nil || got.Link != protocol.HostLinkConnected || state.Down == reached {
			t.Fatalf("session link reachable %v, host link %s, session link down %v, %v", reached, got.Link, state.Down, err)
		}
	}
}
