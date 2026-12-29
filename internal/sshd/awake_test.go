package sshd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Without the awake-settings option the server serves neither method.
func TestAwakeMethodsNeedTheServerOption(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	for _, method := range []string{protocol.MethodServerAwakeSettings, protocol.MethodServerAwake} {
		_, perr := callJSON(t, e, e.member.ID, method, struct{}{})
		if perr == nil || perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, "config set awake-settings true") {
			t.Fatalf("%s on a server without the option = %v; want CodeInvalidState with the command that turns it on", method, perr)
		}
	}
}

func TestServerAwakeSettings(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.AwakeSettings = true })
	set := protocol.ServerAwakeSettingsParams{Settings: &protocol.AwakeSettings{
		MaxAwakeSessions: 2, StartWaitSeconds: 3600, CPUFloor: 0.5, SessionSliceWeight: 200, StartBrakes: true,
	}}

	// The seeded member is an admin, not a super admin.
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodServerAwakeSettings, struct{}{}); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("read as an admin = %v; want CodeDenied", perr)
	}
	asSuperAdmin(t, e)
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodServerAwakeSettings, struct{}{})
	var got protocol.ServerAwakeSettings
	if perr != nil || json.Unmarshal(raw, &got) != nil || got.Settings != (protocol.AwakeSettings{}) ||
		got.Effective != (protocol.AwakeSettings{MaxWaitingStarts: 8, StartWaitSeconds: 86400, MaxSpares: 16}) {
		t.Fatalf("read on a new server = %s, %v; want every setting off and the three defaults", raw, perr)
	}
	for _, bad := range []protocol.AwakeSettings{{MaxAwakeSessions: -1}, {CPUFloor: -0.5}, {SessionSliceWeight: 10001}, {StartWaitSeconds: 9223372037}} {
		if _, perr = callJSON(t, e, e.member.ID, protocol.MethodServerAwakeSettings, protocol.ServerAwakeSettingsParams{Settings: &bad}); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Fatalf("set %+v = %v; want CodeInvalidParams", bad, perr)
		}
	}
	// The longest wait is the most whole seconds the server can count, and
	// a fraction of a second is refused, not rounded.
	longest := protocol.ServerAwakeSettingsParams{Settings: &protocol.AwakeSettings{StartWaitSeconds: 9223372036}}
	if raw, perr = callJSON(t, e, e.member.ID, protocol.MethodServerAwakeSettings, longest); perr != nil || json.Unmarshal(raw, &got) != nil ||
		got.Effective.StartWaitSeconds != 9223372036 {
		t.Fatalf("set of the longest wait = %s, %v; want it kept", raw, perr)
	}
	fraction := json.RawMessage(`{"settings":{"max_awake_sessions":0,"max_waiting_starts":0,"start_wait_seconds":1.5,"cpu_floor":0,"host_cpu_reserve":0,"session_slice_weight":0,"max_spares":0,"start_brakes":false}}`)
	if _, perr = callJSON(t, e, e.member.ID, protocol.MethodServerAwakeSettings, fraction); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("set of 1.5 seconds = %v; want it refused", perr)
	}
	if raw, perr = callJSON(t, e, e.member.ID, protocol.MethodServerAwakeSettings, struct{}{}); perr != nil || json.Unmarshal(raw, &got) != nil ||
		got.Settings.StartWaitSeconds != 9223372036 {
		t.Fatalf("settings after the refused fraction = %s, %v; want the longest wait kept", raw, perr)
	}
	if raw, perr = callJSON(t, e, e.member.ID, protocol.MethodServerAwakeSettings, set); perr != nil || json.Unmarshal(raw, &got) != nil || got.Settings != *set.Settings ||
		got.Defaults != (protocol.AwakeSettings{MaxWaitingStarts: 8, StartWaitSeconds: 86400, MaxSpares: 16}) {
		t.Fatalf("set as a super admin = %s, %v; want %+v", raw, perr, *set.Settings)
	}
	if got.Effective.MaxWaitingStarts != 8 || got.Effective.StartWaitSeconds != 3600 {
		t.Fatalf("effective after the set = %+v; want the default 8 waiting and the 3600 s set", got.Effective)
	}

	// A setting the server cannot put in force is saved and says so.
	e.runs.applyAwakeErr = errors.New("scheduler: no slice")
	if _, perr = callJSON(t, e, e.member.ID, protocol.MethodServerAwakeSettings, set); perr == nil || perr.Code != protocol.CodeInternal {
		t.Fatalf("set the server cannot apply = %v; want CodeInternal with the reason", perr)
	}
}

func TestServerAwakeNamesTheSessionsTheMemberMayRead(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.AwakeSettings = true })
	if err := e.store.SetAwakeSettings(t.Context(), "", domain.AwakeSettings{MaxAwakeSessions: 2}); err != nil {
		t.Fatal(err)
	}
	e.runs.awake = []domain.AwakeSession{{Run: e.run.ID, Member: e.member.ID, Working: true}, {Run: "run-admitted", Member: e.member.ID}}

	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodServerAwake, struct{}{})
	var got protocol.ServerAwake
	want := protocol.ServerAwake{
		Awake: 2, Limit: 2,
		Holding: []protocol.AwakeHolder{{RunID: string(e.run.ID), Title: e.run.Task, Owner: e.member.DisplayName, Working: true, MayPause: true}},
		Others:  []protocol.AwakeOthers{{Owner: e.member.DisplayName, Count: 1}},
	}
	if perr != nil || json.Unmarshal(raw, &got) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("server.awake = %s, %v; want %+v", raw, perr, want)
	}
}

func TestServerAwakeSettingsUnderAnOperator(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := `{"seq":1,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{"awake_sessions":2},"settings":{"cpu_floor_millicores":500,"wait_seconds":60}}`
	if err := os.WriteFile(filepath.Join(dir, "operator.last.json"), []byte(file), 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := operator.Open(filepath.Join(dir, "missing"), dir)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(cfg *Config) { cfg.AwakeSettings, cfg.Operator = true, policy })
	asSuperAdmin(t, e)
	stored := domain.AwakeSettings{MaxAwakeSessions: 8, CPUFloor: 1}
	if err = e.store.SetAwakeSettings(t.Context(), "", stored); err != nil {
		t.Fatal(err)
	}

	set := protocol.ServerAwakeSettingsParams{Settings: &protocol.AwakeSettings{MaxAwakeSessions: 9}}
	if _, perr := callJSON(t, e, e.member.ID, protocol.MethodServerAwakeSettings, set); perr == nil || perr.Code != protocol.CodeDenied ||
		perr.Message != "server.awake_settings: set by your operator" {
		t.Fatalf("set under an operator who owns the settings = %v; want it refused", perr)
	}
	if got, readErr := e.store.AwakeSettings(t.Context()); readErr != nil || got != stored {
		t.Fatalf("stored settings after the refused set = %+v, %v; want them kept", got, readErr)
	}
	raw, perr := callJSON(t, e, e.member.ID, protocol.MethodServerAwakeSettings, struct{}{})
	var got protocol.ServerAwakeSettings
	want := protocol.AwakeSettings{MaxAwakeSessions: 2, CPUFloor: 0.5, MaxWaitingStarts: 8, StartWaitSeconds: 60, MaxSpares: 16}
	if perr != nil || json.Unmarshal(raw, &got) != nil || !got.Managed || got.Effective != want || got.Settings.MaxAwakeSessions != 8 ||
		got.StartLimits != (protocol.StartLimits{Minute: 6, Hour: 30, Day: 120}) ||
		got.Defaults != (protocol.AwakeSettings{MaxAwakeSessions: 2, CPUFloor: 0.5, MaxWaitingStarts: 8, StartWaitSeconds: 60, MaxSpares: 16}) {
		t.Fatalf("settings under an operator = %s, %v; want %+v in force and the stored 8 kept", raw, perr, want)
	}
	var awake protocol.ServerAwake
	if raw, perr = callJSON(t, e, e.member.ID, protocol.MethodServerAwake, struct{}{}); perr != nil || json.Unmarshal(raw, &awake) != nil || awake.Limit != 2 {
		t.Fatalf("server.awake under an operator = %s, %v; want the limit of 2", raw, perr)
	}
}
