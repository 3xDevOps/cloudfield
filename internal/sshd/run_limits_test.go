package sshd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestServerRunLimits(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.RunLimits = domain.RunLimits{CPUs: 4, MemoryBytes: 8 << 30, Pids: 4096} })
	asSuperAdmin(t, e)
	bob, _ := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	cpus, mem := 2.0, int64(1<<30)

	wantDenied(t, controlAs(t, e, bob).Call(protocol.MethodServerRunLimits, protocol.ServerRunLimitsParams{CPUs: &cpus}, nil), "set as a collaborator")
	var got protocol.ServerRunLimits
	if err := controlClient(t, e).Call(protocol.MethodServerRunLimits, protocol.ServerRunLimitsParams{CPUs: &cpus, MemoryBytes: &mem}, &got); err != nil {
		t.Fatalf("set as an admin: %v", err)
	}
	want := protocol.ServerRunLimits{
		Limits:    protocol.RunLimits{CPUs: 2, MemoryBytes: 1 << 30},
		Default:   protocol.RunLimits{CPUs: 4, MemoryBytes: 8 << 30, Pids: 4096},
		Effective: protocol.RunLimits{CPUs: 2, MemoryBytes: 1 << 30, Pids: 4096},
	}
	if got != want {
		t.Fatalf("after set = %+v, want %+v", got, want)
	}
	if err := controlAs(t, e, bob).Call(protocol.MethodServerRunLimits, struct{}{}, &got); err != nil || got != want {
		t.Fatalf("read as a collaborator = %+v, %v; want %+v", got, err, want)
	}
	negative := int64(-1)
	if err := controlClient(t, e).Call(protocol.MethodServerRunLimits, protocol.ServerRunLimitsParams{Pids: &negative}, nil); err == nil {
		t.Fatal("a negative pid limit was accepted")
	}
}

func TestOperatorManagedSuperAdmin(t *testing.T) {
	dir := t.TempDir()
	data := []byte(`{"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","seq":1,"limits":{"awake_sessions":2,"memory_bytes":2147483648},"settings":{"usage_reads":"off","added_logins":"keys_only"}}`)
	if err := os.WriteFile(filepath.Join(dir, "operator.last.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := operator.Open(filepath.Join(dir, "missing"), dir)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) { c.Operator = policy })
	asSuperAdmin(t, e)
	var info protocol.ServerInfoResult
	if err := controlClient(t, e).Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil || slices.Contains(info.Features, protocol.FeatureMachineManagement) {
		t.Fatalf("managed machine controls: %v, %v", info.Features, err)
	}
	memory := int64(4 << 30)
	cap := 100
	for method, params := range map[string]any{
		protocol.MethodAccountUsage:            struct{}{},
		protocol.MethodAgentLoginAdd:           protocol.AgentLoginAddParams{Agent: "claude"},
		protocol.MethodServerRunLimits:         protocol.ServerRunLimitsParams{MemoryBytes: &memory},
		protocol.MethodServerLiveSessionLimit:  protocol.ServerLiveSessionLimitParams{MaxLiveSessionsPerMember: &cap},
		protocol.MethodServerUpdate:            struct{}{},
		protocol.MethodServerAutoUpdateSet:     struct{}{},
		protocol.MethodServerReleaseChannelSet: struct{}{},
		protocol.MethodHostSet:                 struct{}{},
		protocol.MethodHostJoinCode:            struct{}{},
	} {
		err := controlClient(t, e).Call(method, params, nil)
		if err == nil || !strings.Contains(err.Error(), "set by your operator") {
			t.Errorf("%s: %v", method, err)
		}
	}
	var got protocol.ServerRunLimits
	if err := controlClient(t, e).Call(protocol.MethodServerRunLimits, struct{}{}, &got); err != nil || got.Limits.MemoryBytes != 0 {
		t.Fatalf("read: %+v %v", got, err)
	}
}

func TestOperatorBootCeilingsOnLaunch(t *testing.T) {
	dir := t.TempDir()
	data := []byte(`{"seq":1,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{"vcpus":2},"settings":{"boot_vcpus":4,"boot_memory_bytes":17179869184}}`)
	if err := os.WriteFile(filepath.Join(dir, "operator.last.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := operator.Open(filepath.Join(dir, "missing"), dir)
	if err != nil {
		t.Fatal(err)
	}
	env := newTestEnv(t, func(c *Config) {
		c.Operator = policy
		c.SessionVMs = true
		c.RunLimits = domain.RunLimits{CPUs: 8, MemoryBytes: 8 << 30, Pids: 4096}
	})
	asSuperAdmin(t, env)
	env.runs.admitInto = env.store
	e := waitEnv{env, t}
	var got protocol.ServerRunLimits
	if err := controlClient(t, env).Call(protocol.MethodServerRunLimits, struct{}{}, &got); err != nil {
		t.Fatal(err)
	}
	want := protocol.RunLimits{CPUs: 2, MemoryBytes: 16 << 30, Pids: 4096}
	if got.Effective != want || got.Default != want {
		t.Fatalf("reported %+v, want %+v", got, want)
	}
	asked := protocol.RunLimits{CPUs: 8, MemoryBytes: 24 << 30}
	res, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "build", Limits: &asked})
	if perr != nil {
		t.Fatal(perr)
	}
	want.Pids = 0
	if res.Limits == nil || *res.Limits != want || res.LimitsAsked == nil || *res.LimitsAsked != asked {
		t.Fatalf("given %+v, asked %+v", res.Limits, res.LimitsAsked)
	}
}

func TestOperatorCeilingForSuperAdmin(t *testing.T) {
	dir := t.TempDir()
	data := []byte(`{"team_id":"tabcdefghijkl","operator-owns":false,"compute":"active","seq":1,"limits":{"vcpus":2,"memory_bytes":2147483648}}`)
	if err := os.WriteFile(filepath.Join(dir, "operator.last.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	p, err := operator.Open(filepath.Join(dir, "missing"), dir)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) { c.Operator = p; c.RunLimits = domain.RunLimits{CPUs: 4, MemoryBytes: 8 << 30} })
	asSuperAdmin(t, e)
	asked := protocol.RunLimits{CPUs: 8, MemoryBytes: 6 << 30}
	got, err := e.srv.grantedLimits(t.Context(), e.member.ID, nil, &asked)
	if err != nil || got.CPUs != 2 || got.MemoryBytes != 2<<30 {
		t.Fatalf("granted %+v: %v", got, err)
	}
	wantDenied(t, controlClient(t, e).Call(protocol.MethodServerRunLimits, protocol.ServerRunLimitsParams{CPUs: &asked.CPUs}, nil), "raise CPU limit")
	var reported protocol.ServerRunLimits
	if err := controlClient(t, e).Call(protocol.MethodServerRunLimits, struct{}{}, &reported); err != nil || reported.Effective.CPUs != 2 || reported.Effective.MemoryBytes != 2<<30 {
		t.Fatalf("reported %+v: %v", reported, err)
	}
}
