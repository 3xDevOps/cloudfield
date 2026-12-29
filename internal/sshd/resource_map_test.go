package sshd

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/resourcemap"
)

type fakeResourceMap struct{ vms []resourcemap.VM }

func (f *fakeResourceMap) ResourceMap(context.Context) []resourcemap.VM { return f.vms }

func mapRun(t *testing.T, e *testEnv, owner domain.MemberID, title string) *domain.Run {
	t.Helper()
	r := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: owner, Task: title, Title: title,
		Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/" + strings.ReplaceAll(title, " ", "-"),
	}
	if err := e.store.CreateRun(t.Context(), r); err != nil {
		t.Fatalf("create run: %v", err)
	}
	return r
}

func TestResourceMapShowsAMemberNoTitleTheyMayNotSee(t *testing.T) {
	t.Parallel()
	const gib = float64(1 << 30)
	reader := &fakeResourceMap{}
	e := newScopedTestEnv(t, func(c *Config) {
		c.Services.ResourceMap = reader
		c.Operator = &operator.Policy{Verified: func() (operator.Limits, bool) {
			return operator.Limits{VCPUs: 10, MemoryBytes: 33 << 30, DiskBytes: 250 << 30}, true
		}}
	})
	_, grace := addMember(t, e, "Grace", domain.RoleCollaborator, false)
	_, hopper := addMember(t, e, "Hopper", domain.RoleCollaborator, false)
	access := func(method string, params any) {
		t.Helper()
		if _, perr := callJSON(t, e, e.member.ID, method, params); perr != nil {
			t.Fatalf("%s: %v", method, perr)
		}
	}
	access(protocol.MethodWorkspaceAccessGrant, protocol.WorkspaceAccessGrantParams{WorkspaceID: string(e.ws.ID), MemberIDs: []string{string(hopper.ID)}})
	lead := mapRun(t, e, e.member.ID, "Rotate the signing keys")
	parent := mapRun(t, e, hopper.ID, "Migrate billing tables")
	helper := mapRun(t, e, hopper.ID, "Backfill invoice rows")

	now := time.Now()
	group := func(run domain.RunID, cores, memory float64) []resourcemap.HelperSample {
		var out []resourcemap.HelperSample
		for i := 6; i >= 0; i-- {
			out = append(out, resourcemap.HelperSample{
				Run: run, Incarnation: "1", At: now.Add(-time.Duration(i) * 10 * time.Second),
				CPUUsec: new(uint64(float64(6-i) * 10e6 * cores)), MemoryBytes: new(uint64(memory)), TreeBytes: 1 << 30, TreeAt: now,
			})
		}
		return out
	}
	known := resourcemap.Known
	reader.vms = []resourcemap.VM{
		{Run: lead.ID, State: resourcemap.Paused, CPU: known(0), Memory: known(4 * gib), Disk: known(10 * gib)},
		{
			Run: parent.ID, State: resourcemap.Awake, Held: true, CPU: known(3), Memory: known(8 * gib), Disk: known(20 * gib),
			CPUFrom: now.Add(-time.Minute), CPUTo: now,
			Helpers: append(group(helper.ID, 1, 2*gib), group(parent.ID, 1.5, 3*gib)...),
		},
		{Run: "run-spare", Spare: true, State: resourcemap.Awake, CPU: known(0.5), Memory: known(gib), Disk: resourcemap.Missing(resourcemap.NotMeasured)},
		{Run: "run-gone", State: resourcemap.Awake, CPU: resourcemap.Missing(resourcemap.NotMeasured), Memory: known(2 * gib), Disk: known(gib)},
	}

	read := func(member domain.MemberID) (protocol.ResourceMapResult, string) {
		t.Helper()
		raw, perr := callJSON(t, e, member, protocol.MethodSystemResourceMap, struct{}{})
		if perr != nil {
			t.Fatal(perr)
		}
		var result protocol.ResourceMapResult
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "null") {
			t.Fatalf("an omitted field must be absent, not null: %s", raw)
		}
		return result, string(raw)
	}
	kinds := func(result protocol.ResourceMapResult) []string {
		var out []string
		for _, s := range result.Sessions {
			out = append(out, s.Kind)
		}
		return out
	}
	val := func(a protocol.ResourceMapAmount) float64 {
		t.Helper()
		if a.Value == nil {
			t.Fatalf("amount = %+v, want a value", a)
		}
		return *a.Value
	}
	private := []string{lead.Title, parent.Title, helper.Title, string(lead.ID), string(parent.ID), string(helper.ID), string(e.ws.ID), string(hopper.ID), "run-spare", "run-gone", "held", "state", "parts"}
	hidden := func(when string) {
		t.Helper()
		result, raw := read(grace.ID)
		for _, secret := range private {
			if strings.Contains(raw, secret) {
				t.Errorf("%s: the answer holds %q: %s", when, secret, raw)
			}
		}
		if got := kinds(result); !slices.Equal(got, []string{"hidden", "hidden", "other"}) {
			t.Fatalf("%s: kinds = %v", when, got)
		}
		busy, quiet, other := result.Sessions[0], result.Sessions[1], result.Sessions[2]
		if busy.OwnerID != "" || val(busy.Memory) != 8*gib || val(busy.CPU) != 3 || val(busy.Disk) != 20*gib {
			t.Errorf("%s: a session of a member the caller does not see = %+v, want its size alone", when, busy)
		}
		if quiet.OwnerID != string(e.member.ID) || val(quiet.Memory) != 4*gib {
			t.Errorf("%s: a session of a super admin = %+v, want owner and size", when, quiet)
		}
		if val(other.Memory) != 3*gib || val(other.CPU) != 0.5 || val(other.Disk) != gib || other.OwnerID != "" {
			t.Errorf("%s: other = %+v, want the spare VM and the VM of no session summed, each missing amount left out", when, other)
		}
		if result.Memory.Used != 15*gib || result.Memory.Free != nil || result.CPU.Used != 3.5 || result.CPU.Unavailable != 1 || result.Disk.Unavailable != 1 || result.CPU.Free != nil || result.Disk.Free != nil {
			t.Errorf("%s: totals = %+v cpu, %+v memory, %+v disk, want every VM counted", when, result.CPU, result.Memory, result.Disk)
		}
	}

	hidden("before a grant")

	access(protocol.MethodWorkspaceAccessGrant, protocol.WorkspaceAccessGrantParams{WorkspaceID: string(e.ws.ID), MemberIDs: []string{string(grace.ID)}})
	granted, raw := read(grace.ID)
	if got := kinds(granted); !slices.Equal(got, []string{"session", "session", "other"}) {
		t.Fatalf("after a grant: kinds = %v", got)
	}
	if strings.Contains(raw, "run-spare") || strings.Contains(raw, "run-gone") {
		t.Errorf("after a grant: the answer names a spare VM or a VM of no session: %s", raw)
	}
	busy := granted.Sessions[0]
	if busy.RunID != string(parent.ID) || busy.Title != parent.Title || busy.OwnerID != string(hopper.ID) || busy.WorkspaceID != string(e.ws.ID) || busy.State != "awake" || !busy.Held {
		t.Errorf("after a grant: session = %+v", busy)
	}
	if len(busy.Parts) != 3 || busy.Parts[0].Kind != "helper" || busy.Parts[0].Title != helper.Title || busy.Parts[0].RunID != string(helper.ID) ||
		busy.Parts[1].Kind != "parent" || busy.Parts[1].Title != "" || busy.Parts[2].Kind != "shared" {
		t.Fatalf("after a grant: parts = %+v", busy.Parts)
	}
	if val(busy.Parts[0].CPU) != 1 || val(busy.Parts[1].Memory) != 3*gib || val(busy.Parts[2].CPU) != 0.5 || val(busy.Parts[2].Memory) != 3*gib || val(busy.Parts[2].Disk) != 18*gib {
		t.Errorf("after a grant: parts = %+v, want shared as the VM less its helper and its parent", busy.Parts)
	}
	if quiet := granted.Sessions[1]; quiet.Title != lead.Title || quiet.State != "paused" || quiet.Parts != nil {
		t.Errorf("after a grant: paused session = %+v", quiet)
	}

	privateRepo := &domain.Workspace{Name: "internal", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(t.Context(), privateRepo); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetRunRepos(t.Context(), helper.ID, []domain.RunRepo{{WorkspaceID: privateRepo.ID, Name: "internal", Path: "/repos/internal", Branch: "cloudfield/internal", BaseBranch: "main"}}); err != nil {
		t.Fatal(err)
	}
	restricted, raw := read(grace.ID)
	if strings.Contains(raw, helper.Title) || strings.Contains(raw, string(helper.ID)) || strings.Contains(raw, string(privateRepo.ID)) {
		t.Errorf("unreachable helper disclosed in a visible VM: %s", raw)
	}
	if helperPart := restricted.Sessions[0].Parts[0]; helperPart.Kind != "helper" || val(helperPart.CPU) != 1 {
		t.Errorf("inaccessible helper: %+v, want only its size", helperPart)
	}

	access(protocol.MethodWorkspaceAccessRevoke, protocol.WorkspaceAccessRevokeParams{WorkspaceID: string(e.ws.ID), MemberID: string(grace.ID)})
	hidden("after the grant is revoked")

	all, _ := read(e.member.ID)
	if got := kinds(all); !slices.Equal(got, []string{"session", "session", "other", "spare"}) {
		t.Fatalf("super admin: kinds = %v", got)
	}
	if other, spare := all.Sessions[2], all.Sessions[3]; val(other.Memory) != 2*gib || other.CPU.Unavailable != resourcemap.NotMeasured || val(spare.Memory) != gib || spare.Disk.Unavailable != resourcemap.NotMeasured || spare.RunID != "" {
		t.Errorf("super admin: other = %+v, spare = %+v", other, spare)
	}
}

func TestResourceMapDoesNotTreatStartCapsAsTeamCapacity(t *testing.T) {
	t.Parallel()
	const gib = float64(1 << 30)
	reader := &fakeResourceMap{}
	e := newScopedTestEnv(t, func(c *Config) {
		c.Services.ResourceMap = reader
		c.Operator = &operator.Policy{Verified: func() (operator.Limits, bool) {
			return operator.Limits{VCPUs: 4, MemoryBytes: 8 << 30, DiskBytes: 20 << 30}, true
		}}
	})
	for _, title := range []string{"Build", "Test", "Package"} {
		r := mapRun(t, e, e.member.ID, title)
		reader.vms = append(reader.vms, resourcemap.VM{
			Run: r.ID, State: resourcemap.Awake, CPU: resourcemap.Known(2), Memory: resourcemap.Known(4 * gib), Disk: resourcemap.Known(gib),
		})
	}
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodSystemResourceMap, struct{}{})
	if perr != nil {
		t.Fatal(perr)
	}
	var result protocol.ResourceMapResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if result.CPU.Used != 6 || result.Memory.Used != 12*gib || result.Disk.Used != 3*gib {
		t.Fatalf("want all three VMs counted: %s", raw)
	}
	for _, total := range []protocol.ResourceMapTotal{result.CPU, result.Memory, result.Disk} {
		if total.Limit != nil || total.Free != nil || total.Unavailable != 0 {
			t.Errorf("complete readings without an aggregate limit: %+v", total)
		}
	}
}

func TestResourceMapTitle(t *testing.T) {
	actor := permissions.Actor{Access: domain.WorkspaceAccess{Granted: map[domain.WorkspaceID]bool{"a": true}}}
	a := &domain.Run{WorkspaceID: "a", Title: "visible"}
	b := &domain.Run{WorkspaceID: "b", Title: "hidden"}
	if resourceMapTitle(actor, a, a) != a.Title || resourceMapTitle(actor, a, b) != "" || resourceMapTitle(actor, b, a) != "" || resourceMapTitle(actor, a, nil) != "" {
		t.Fatal("unexpected title visibility")
	}
}

func TestResourceMapAppliesCarriedTitleRulesToVMAndHelper(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	child := newCarryChild(t, c.testEnv, c.run, c.member.ID, "helper")
	for _, r := range []*domain.Run{c.run, child} {
		if err := c.db.SetRunTitle(ctx, r.ID, "private title"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{c.run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatal(err)
	}
	c.srv.cfg.Services.ResourceMap = &fakeResourceMap{vms: []resourcemap.VM{{
		Run: c.run.ID, State: resourcemap.Awake, Helpers: []resourcemap.HelperSample{{Run: child.ID}},
	}}}
	di := carryOutsiders(t, c, c.run.ID)["a member who controls the session"]
	for client, want := range map[*Local]int{c.srv.Local(di): 2, c.srv.AssistantLocal(di): 0} {
		raw, perr := client.Call(ctx, protocol.MethodSystemResourceMap, json.RawMessage(`{}`))
		if perr != nil || strings.Count(string(raw), "private title") != want {
			t.Errorf("map = %s, %v, want %d original titles", raw, perr, want)
		}
	}
}
