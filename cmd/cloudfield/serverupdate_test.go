package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestServerRequiresUpdateSubcommand(t *testing.T) {
	for _, args := range [][]string{nil, {"status"}, {"rollback"}} {
		err := runServer(args)
		if err == nil {
			t.Fatalf("runServer(%v) succeeded, want a usage error", args)
		}
		if got := err.Error(); got != named("usage: cloudfield server <update>") {
			t.Fatalf("runServer(%v) error = %q, want the exact usage line", args, got)
		}
	}
}

func TestParseServerUpdateDefaults(t *testing.T) {
	opts, err := parseServerUpdate(nil)
	if err != nil {
		t.Fatalf("parse with no flags: %v", err)
	}
	want := serverUpdateOptions{when: protocol.ServerUpdateNow}
	if opts != want {
		t.Fatalf("defaults = %+v, want %+v", opts, want)
	}
}

func TestParseServerUpdateVersionAndWhenIdle(t *testing.T) {
	opts, err := parseServerUpdate([]string{"--version", "v0.2.0", "--when", "idle"})
	if err != nil {
		t.Fatalf("parse version+idle: %v", err)
	}
	want := serverUpdateOptions{version: "v0.2.0", when: protocol.ServerUpdateIdle}
	if opts != want {
		t.Fatalf("options = %+v, want %+v", opts, want)
	}
}

func TestParseServerUpdateRejectsBadWhen(t *testing.T) {
	if _, err := parseServerUpdate([]string{"--when", "soon"}); err == nil {
		t.Fatal("bad --when value accepted")
	}
}

func TestParseServerUpdateRejectsStrayPositional(t *testing.T) {
	if _, err := parseServerUpdate([]string{"now"}); err == nil {
		t.Fatal("stray positional argument accepted")
	}
}

func TestParseServerUpdateCancel(t *testing.T) {
	opts, err := parseServerUpdate([]string{"--cancel"})
	if err != nil {
		t.Fatalf("parse --cancel: %v", err)
	}
	if opts.when != protocol.ServerUpdateCancel {
		t.Fatalf("when = %q, want cancel", opts.when)
	}
}

func TestParseServerUpdateCancelConflictsWithWhen(t *testing.T) {
	_, err := parseServerUpdate([]string{"--cancel", "--when", "idle"})
	if err == nil || !strings.Contains(err.Error(), "--when") {
		t.Fatalf("error = %v, want it to name --when", err)
	}
}

func TestParseServerUpdateCancelConflictsWithVersion(t *testing.T) {
	_, err := parseServerUpdate([]string{"--cancel", "--version", "v0.2.0"})
	if err == nil || !strings.Contains(err.Error(), "--version") {
		t.Fatalf("error = %v, want it to name --version", err)
	}
}

func TestParseServerUpdateStatus(t *testing.T) {
	opts, err := parseServerUpdate([]string{"--status"})
	if err != nil {
		t.Fatalf("parse --status: %v", err)
	}
	if !opts.status {
		t.Fatal("status not set")
	}
}

func TestParseServerUpdateStatusConflictsWithOtherFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--status", "--version", "v0.2.0"},
		{"--status", "--when", "idle"},
		{"--status", "--cancel"},
		{"--status", "--yes"},
	} {
		if _, err := parseServerUpdate(args); err == nil {
			t.Fatalf("parseServerUpdate(%v) succeeded, want a conflict error", args)
		}
	}
}

func TestServerUpdateRequiresTerminalOrYes(t *testing.T) {
	for _, tc := range []struct {
		name        string
		yes         bool
		interactive bool
		wantErr     bool
	}{
		{"no terminal", false, false, true},
		{"terminal", false, true, false},
		{"yes", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := requireServerUpdateConfirmation(tc.yes, tc.interactive, "cloudfield server update restarts the server")
			if (err != nil) != tc.wantErr {
				t.Fatalf("confirmation error = %v, want an error: %v", err, tc.wantErr)
			}
			if tc.wantErr && (!strings.Contains(err.Error(), "--yes is required without a terminal") || !strings.Contains(err.Error(), "run the same command again with --yes")) {
				t.Fatalf("error = %q, want it to require --yes", err)
			}
		})
	}
}

func TestServerUpdateRefusesWithoutATerminalOrYes(t *testing.T) {
	if err := serverUpdateNow(serverUpdateOptions{when: protocol.ServerUpdateNow}, false); err == nil || !strings.Contains(err.Error(), "--yes is required") {
		t.Fatalf("server update --when now = %v, want --yes required", err)
	}
	if err := serverUpdateAuto(serverUpdateOptions{auto: protocol.AutoUpdateAvailable}, false); err == nil || !strings.Contains(err.Error(), "--yes is required") {
		t.Fatalf("server update --auto available = %v, want --yes required", err)
	}
}

func TestConfirmServerUpdateNowAcceptsY(t *testing.T) {
	var out bytes.Buffer
	ok, err := confirmServerUpdateNow(strings.NewReader("y\n"), &out, "v0.2.0", 2)
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if !ok {
		t.Fatal("\"y\" was not accepted")
	}
	got := out.String()
	for _, want := range []string{"v0.2.0", "2 sessions are active", "reattaches", "ssh connections into sessions", "is refused until it is back; one already starting gets up to 2 minutes"} {
		if !strings.Contains(got, want) {
			t.Fatalf("prompt %q is missing %q", got, want)
		}
	}
}

func TestConfirmServerUpdateNowAcceptsYesCaseInsensitive(t *testing.T) {
	ok, err := confirmServerUpdateNow(strings.NewReader("YES\n"), &bytes.Buffer{}, "v0.2.0", 0)
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if !ok {
		t.Fatal("\"YES\" was not accepted")
	}
}

func TestConfirmServerUpdateNowRejectsAnythingElse(t *testing.T) {
	for _, input := range []string{"n\n", "\n", "sure\n"} {
		ok, err := confirmServerUpdateNow(strings.NewReader(input), &bytes.Buffer{}, "v0.2.0", 1)
		if err != nil {
			t.Fatalf("confirm(%q): %v", input, err)
		}
		if ok {
			t.Fatalf("input %q was accepted", input)
		}
	}
}

func TestConfirmServerUpdateNowUnresolvedVersion(t *testing.T) {
	var out bytes.Buffer
	if _, err := confirmServerUpdateNow(strings.NewReader("n\n"), &out, "", 0); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if !strings.Contains(out.String(), "the latest release") {
		t.Fatalf("prompt %q does not name the latest release when no tag was given", out.String())
	}
}

// serverUpdateEventLine encodes one server.update event as the NDJSON the
// event subsystem emits, the same shape env_test.go's helper builds.
func serverUpdateEventLine(t *testing.T, payload events.ServerUpdatePayload) []byte {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	line, err := json.Marshal(protocol.Event{Type: string(events.TypeServerUpdate), Payload: raw})
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	return append(line, '\n')
}

func TestFollowServerUpdateDedupesRepeatedPhases(t *testing.T) {
	var stream bytes.Buffer
	// The event is published once per workspace with no workspace filter,
	// so the same phase legitimately arrives more than once.
	stream.Write(serverUpdateEventLine(t, events.ServerUpdatePayload{Phase: events.ServerUpdateApplying, Version: "v0.2.0"}))
	stream.Write(serverUpdateEventLine(t, events.ServerUpdatePayload{Phase: events.ServerUpdateApplying, Version: "v0.2.0"}))
	stream.Write(serverUpdateEventLine(t, events.ServerUpdatePayload{Phase: events.ServerUpdateRestarting, Version: "v0.2.0"}))
	stream.Write(serverUpdateEventLine(t, events.ServerUpdatePayload{Phase: events.ServerUpdateRestarting, Version: "v0.2.0"}))
	var out bytes.Buffer
	err := followServerUpdate(&stream, &out, "v0.2.0")
	if err != nil {
		t.Fatalf("follow: %v", err)
	}
	got := out.String()
	if n := strings.Count(got, "applying v0.2.0"); n != 1 {
		t.Fatalf("applying printed %d times, want 1: %q", n, got)
	}
	// "restarting on v0.2.0\n" is the deduped phase line; the stream-end
	// message also mentions restarting but with different punctuation, so
	// matching the newline keeps the two counts apart.
	if n := strings.Count(got, "restarting on v0.2.0\n"); n != 1 {
		t.Fatalf("restarting printed %d times, want 1: %q", n, got)
	}
}

func TestFollowServerUpdateFailedReturnsDetail(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(serverUpdateEventLine(t, events.ServerUpdatePayload{Phase: events.ServerUpdateApplying, Version: "v0.2.0"}))
	stream.Write(serverUpdateEventLine(t, events.ServerUpdatePayload{Phase: events.ServerUpdateFailed, Version: "v0.2.0", Detail: "checksum mismatch for cloudfield-server"}))
	err := followServerUpdate(&stream, &bytes.Buffer{}, "v0.2.0")
	if err == nil {
		t.Fatal("failed phase reported success")
	}
	if !strings.Contains(err.Error(), "checksum mismatch for cloudfield-server") {
		t.Fatalf("error %q is missing the detail verbatim", err.Error())
	}
}

func TestFollowServerUpdateStreamEndWaitsForTheServer(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(serverUpdateEventLine(t, events.ServerUpdatePayload{Phase: events.ServerUpdateApplying, Version: "v0.2.0"}))
	// No restarting event: the connection just drops, which is how a real
	// restart ends the stream.
	var out bytes.Buffer
	if err := followServerUpdate(&stream, &out, "v0.2.0"); err != nil {
		t.Fatalf("stream end returned an error: %v", err)
	}
	if got := out.String(); !strings.Contains(got, "waiting for the server to come back on v0.2.0") {
		t.Fatalf("stream-end message = %q, want it to say it waits for v0.2.0", got)
	}
}

func TestFollowServerUpdateRolledBackReturnsDetail(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(serverUpdateEventLine(t, events.ServerUpdatePayload{
		Phase: events.ServerUpdateRolledBack, Version: "v0.2.0", Detail: "v0.2.0 started 2 times without finishing its boot",
	}))
	err := followServerUpdate(&stream, &bytes.Buffer{}, "v0.2.0")
	if err == nil || !strings.Contains(err.Error(), "started 2 times without finishing its boot") {
		t.Fatalf("err = %v, want the rollback detail", err)
	}
}

// A stream that drops while the server keeps answering on the old version
// is a failed update, never a success.
func TestAwaitServerVersionFailsWhenTheVersionNeverChanges(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	probe := func(context.Context) (string, protocol.ServerUpdateStatusResult, error) {
		return "v0.1.0", protocol.ServerUpdateStatusResult{Phase: protocol.ServerUpdatePhaseRestarting, ToVersion: "v0.2.0"}, nil
	}
	err := awaitServerVersion(ctx, &bytes.Buffer{}, "v0.2.0", probe, time.Millisecond)
	if err == nil {
		t.Fatal("an unchanged server version was reported as success")
	}
	if !strings.Contains(err.Error(), "did not come back on v0.2.0") || !strings.Contains(err.Error(), "runs v0.1.0") {
		t.Fatalf("err = %q, want it to name the target and what the server runs", err)
	}
}

func TestAwaitServerVersionReportsARollback(t *testing.T) {
	probe := func(context.Context) (string, protocol.ServerUpdateStatusResult, error) {
		return "v0.1.0", protocol.ServerUpdateStatusResult{
			Phase: protocol.ServerUpdatePhaseRolledBack, ToVersion: "v0.2.0", Error: "store: apply migration 90: boom",
		}, nil
	}
	err := awaitServerVersion(context.Background(), &bytes.Buffer{}, "v0.2.0", probe, time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "rolled back") || !strings.Contains(err.Error(), "store: apply migration 90: boom") {
		t.Fatalf("err = %v, want the rollback and its real error", err)
	}
}

func TestAwaitServerVersionRetriesUntilTheTargetAnswers(t *testing.T) {
	calls := 0
	probe := func(context.Context) (string, protocol.ServerUpdateStatusResult, error) {
		calls++
		if calls < 3 {
			return "", protocol.ServerUpdateStatusResult{}, errors.New("connection refused")
		}
		return "v0.2.0", protocol.ServerUpdateStatusResult{Phase: protocol.ServerUpdatePhaseApplied}, nil
	}
	var out bytes.Buffer
	if err := awaitServerVersion(context.Background(), &out, "v0.2.0", probe, time.Millisecond); err != nil {
		t.Fatalf("await: %v", err)
	}
	if !strings.Contains(out.String(), "the server is running v0.2.0") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestParseServerUpdateAllowDowngrade(t *testing.T) {
	opts, err := parseServerUpdate([]string{"--version", "v0.1.0", "--allow-downgrade"})
	if err != nil || !opts.allowDowngrade || opts.when != protocol.ServerUpdateNow {
		t.Fatalf("opts = %+v, err = %v", opts, err)
	}
	if _, err := parseServerUpdate([]string{"--allow-downgrade", "--when", "idle"}); err == nil {
		t.Fatal("--allow-downgrade with --when idle was accepted")
	}
}

func TestWaitingLine(t *testing.T) {
	const retryAt = "2026-11-30T12:05:00Z"
	tookBack := "the server took the last attempt back and tries again no earlier than " + shortTime(retryAt)
	for _, tc := range []struct {
		name string
		rule string
		in   *protocol.ServerUpdateWaiting
		want string
	}{
		{
			name: "a member's update paused after an attempt was taken back",
			in:   &protocol.ServerUpdateWaiting{RetryAt: retryAt},
			want: "waiting: " + tookBack,
		},
		{
			name: "paused under the idle rule with a session working",
			rule: protocol.AutoUpdateIdle,
			in:   &protocol.ServerUpdateWaiting{Runs: 1, RetryAt: retryAt},
			want: "waiting: 1 session is still working, " + tookBack,
		},
		{
			name: "paused under the available rule",
			rule: protocol.AutoUpdateAvailable,
			in:   &protocol.ServerUpdateWaiting{RetryAt: retryAt},
			want: "waiting: " + tookBack,
		},
		{
			name: "the available rule waits for no working session",
			rule: protocol.AutoUpdateAvailable,
			in:   &protocol.ServerUpdateWaiting{Runs: 4, Shells: 2, Starting: 1},
			want: "waiting: 1 session is still starting",
		},
		{
			name: "the available rule with an unknown hold",
			rule: protocol.AutoUpdateAvailable,
			in:   &protocol.ServerUpdateWaiting{},
			want: "waiting: the server could not tell whether a session is starting",
		},
		{
			name: "nothing holding it back",
			in:   nil,
			want: "nothing is holding it back; it applies on the next poll",
		},
		{
			name: "one session",
			in:   &protocol.ServerUpdateWaiting{Runs: 1},
			want: "waiting: 1 session is still working",
		},
		{
			name: "a launching session is named once",
			in:   &protocol.ServerUpdateWaiting{Runs: 2, Starting: 1},
			want: "waiting: 1 session is still starting, 1 session is still working",
		},
		{
			name: "sessions and shells",
			in:   &protocol.ServerUpdateWaiting{Runs: 2, Shells: 3},
			want: "waiting: 2 sessions are still working, 3 attached terminals are open",
		},
		{
			// A paused run looks running in `cloudfield sessions`, so it is named
			// even though it holds nothing back.
			name: "paused sessions are named but excused",
			in:   &protocol.ServerUpdateWaiting{Runs: 1, Paused: 2},
			want: "waiting: 1 session is still working, 2 paused sessions are not holding it back",
		},
		{
			name: "a newer server reporting something this client cannot name",
			in:   &protocol.ServerUpdateWaiting{},
			want: "waiting: the server did not say what for",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := waitingLine(tc.in, tc.rule); got != tc.want {
				t.Fatalf("waitingLine = %q, want %q", got, tc.want)
			}
		})
	}
}

// An incapable server prints the real reason and the exact commands, not a
// friendlier summary of them.
func TestPrintServerUpdateStatusIncapable(t *testing.T) {
	var out bytes.Buffer
	err := printServerUpdateStatus(&out, protocol.ServerUpdateStatusResult{
		ServerVersion:  "v0.1.0",
		Capable:        false,
		Incapable:      "its binary directory is not writable by the server process",
		ManualCommands: []string{"sudo cloudfield update", "sudo systemctl restart cloudfield-server"},
	})
	if err != nil {
		t.Fatalf("print: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"its binary directory is not writable by the server process",
		"sudo cloudfield update",
		"sudo systemctl restart cloudfield-server",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("status %q is missing %q", got, want)
		}
	}
}

// A pending update always says what it is waiting for.
func TestPrintServerUpdateStatusPendingSaysWhatItWaitsFor(t *testing.T) {
	var out bytes.Buffer
	err := printServerUpdateStatus(&out, protocol.ServerUpdateStatusResult{
		ServerVersion: "v0.1.0",
		Capable:       true,
		Pending:       &protocol.PendingServerUpdate{Version: "v0.2.0", RequestedBy: "mem_1", RequestedAt: "2026-09-03T12:00:00Z"},
		Waiting:       &protocol.ServerUpdateWaiting{Runs: 1, Paused: 1},
	})
	if err != nil {
		t.Fatalf("print: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "pending update: v0.2.0") {
		t.Fatalf("status %q does not name the pending update", got)
	}
	if !strings.Contains(got, "1 session is still working") || !strings.Contains(got, "1 paused session is not holding it back") {
		t.Fatalf("status %q does not say what it is waiting for", got)
	}
}

func TestParseServerUpdateAuto(t *testing.T) {
	for _, mode := range []string{"off", "idle", "available"} {
		opts, err := parseServerUpdate([]string{"--auto", mode})
		if err != nil || opts.auto != mode {
			t.Fatalf("parse --auto %s = %+v, %v", mode, opts, err)
		}
	}
	if opts, err := parseServerUpdate([]string{"--auto", "available", "--yes"}); err != nil || !opts.yes || opts.auto != "available" {
		t.Fatalf("parse --auto available --yes = %+v, %v", opts, err)
	}
	var out bytes.Buffer
	if ok, err := confirmAutoUpdateAvailable(strings.NewReader("\n"), &out); err != nil || ok {
		t.Fatalf("an empty answer confirmed: %v, %v", ok, err)
	}
	for _, want := range []string{"ssh connections into sessions are cut", "a launch or wake that arrives while the server restarts is refused until it is back", "looks for a release every 5 minutes", "so on nightly the server restarts up to about once an hour, more when a nightly is built by hand or a release is rolled back", "continue? [y/N]"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the confirmation lacks %q:\n%s", want, out.String())
		}
	}
	if ok, err := confirmAutoUpdateAvailable(strings.NewReader("y\n"), &out); err != nil || !ok {
		t.Fatalf("y did not confirm: %v, %v", ok, err)
	}
	for _, args := range [][]string{{"--auto", "nightly"}, {"--auto", ""}, {"--auto", "idle", "--version", "v0.2.0"}, {"--auto", "idle", "--status"}} {
		if _, err := parseServerUpdate(args); err == nil {
			t.Errorf("parse %v succeeded, want it refused", args)
		}
	}
}

// The status names the setting, the note an upgraded server keeps, the
// release an off server prompts for, and the rule a pending or applied
// update of the server's own ran under.
func TestServerUpdateStatusSaysWhichRuleApplies(t *testing.T) {
	var out bytes.Buffer
	if err := printServerUpdateStatus(&out, protocol.ServerUpdateStatusResult{
		ServerVersion: "v0.9.0-nightly.12", Latest: "v0.9.0-nightly.13", UpdateAvailable: true, Capable: true,
		AutoUpdate: protocol.AutoUpdateOff, AutoUpdateNote: protocol.AutoUpdateNoteDropped, Prompt: "v0.9.0-nightly.13",
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"automatic updates  off",
		"automatic updates are now a choice and are off",
		"the update this server had scheduled itself was cancelled",
		"cloudfield server update --auto idle",
		"v0.9.0-nightly.13 is out and automatic updates are off",
		"cloudfield server update --version v0.9.0-nightly.13 --when idle",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := printServerUpdateStatus(&out, protocol.ServerUpdateStatusResult{
		ServerVersion: "v0.9.0-nightly.12", Latest: "v0.9.0-nightly.13", UpdateAvailable: true, Capable: true,
		AutoUpdate: protocol.AutoUpdateAvailable,
		Pending:    &protocol.PendingServerUpdate{Version: "v0.9.0-nightly.13", RequestedBy: "server", RequestedAt: "2026-11-29T03:00:00Z", ByServer: true, Rule: protocol.AutoUpdateAvailable},
		Waiting:    &protocol.ServerUpdateWaiting{Runs: 4, Shells: 2, Starting: 1},
		Last:       &protocol.ServerUpdateAttempt{Version: "v0.9.0-nightly.12", Outcome: "applied", Rule: protocol.AutoUpdateIdle, At: "2026-11-28T03:00:00Z"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"requested by server at", "(automatic updates: available)",
		"waiting: 1 session is still starting",
		"v0.9.0-nightly.12 applied at", "(automatic updates: idle)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "still working") {
		t.Errorf("an update under the available rule says it waits for working sessions:\n%s", out.String())
	}
}
