package sshd

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/resourcemap"
)

type fakeResourceMap struct{ vms []resourcemap.VM }

func (f *fakeResourceMap) ResourceMap(context.Context) []resourcemap.VM { return f.vms }

func mapRun(t *testing.T, e *testEnv, owner domain.MemberID, title string) *domain.Run {
	t.Helper()
	r := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: owner, Task: title, Title: title,
		Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "aether/" + strings.ReplaceAll(title, " ", "-"),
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
		c.Services.TeamLimits = func() resourcemap.Limits {
			return resourcemap.Limits{CPUCores: 10, MemoryBytes: 33 * gib, DiskBytes: 250 * gib}
		}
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
				CPUUsec: uint64(float64(6-i) * 10e6 * cores), MemoryBytes: uint64(memory), TreeBytes: 1 << 30, TreeAt: now,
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
		if result.Memory.Used != 15*gib || val(protocol.ResourceMapAmount{Value: result.Memory.Free}) != 18*gib || result.CPU.Used != 3.5 || result.CPU.Unavailable != 1 || result.Disk.Unavailable != 1 {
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

func TestResourceMapIsOffWithoutItsServerOption(t *testing.T) {
	t.Parallel()
	feature := func(e *testEnv) bool {
		t.Helper()
		var info protocol.ServerInfoResult
		if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodServerInfo, struct{}{}, &info); err != nil {
			t.Fatal(err)
		}
		return slices.Contains(info.Features, protocol.FeatureResourceMap)
	}
	off := newScopedTestEnv(t, nil)
	_, perr := callJSON(t, off, off.member.ID, protocol.MethodSystemResourceMap, struct{}{})
	if perr == nil || perr.Code != protocol.CodeUnavailable || !strings.Contains(perr.Message, "-resource-map") || feature(off) {
		t.Fatalf("off: error = %v, feature = %v, want the call refused and no feature", perr, feature(off))
	}

	on := newScopedTestEnv(t, func(c *Config) { c.Services.ResourceMap = &fakeResourceMap{} })
	raw, perr := callJSON(t, on, on.member.ID, protocol.MethodSystemResourceMap, struct{}{})
	if perr != nil || !feature(on) {
		t.Fatalf("on: error = %v, feature = %v", perr, feature(on))
	}
	var result protocol.ResourceMapResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"sessions":[]`) || result.Memory.Limit != nil || result.Memory.Free != nil || strings.Contains(string(raw), "limit") || result.IntervalMS != 10000 {
		t.Fatalf("on with no session and no limit = %s, want an empty list and no limit or free amount", raw)
	}
}
