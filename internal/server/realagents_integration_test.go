//go:build integration

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/coordhooks"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

const (
	realAgentKey     = "cloudfield-mock-model-api-key"
	realAgentCommand = "echo cloudfield-$((40+2))"
	realAgentOutput  = "cloudfield-42"
	realAgentAnswer  = "cloudfield-turn-done"
	// realAgentContract starts the reporting rules an interactive launch
	// carries, and backgroundAgentContract those of a Background one.
	realAgentContract       = "REPORT ONCE A TURN"
	backgroundAgentContract = "END EVERY TURN WITH EXACTLY ONE REPORT"
	// codexCompactLimit is the token count past which the test's Codex
	// compacts; a compaction step claims more than any model's context.
	codexCompactLimit = 100000
	compactingUsage   = 1500000
)

var realAgentModes = map[domain.LaunchMode]string{domain.LaunchTUI: "standard", domain.LaunchHeadless: "background", domain.LaunchACP: "enhanced"}

// realAgents is a server whose run containers reach a mock model, with
// Claude Code, Codex and OpenCode 1 signed in to it in Ada's home, OpenCode
// 2 in Bo's, and a fake run that sends mail.
type realAgents struct {
	e            *coordEnv
	srv          *coordServer
	ctrl         *protocol.Client
	sshClient    *ssh.Client
	boCtrl       *protocol.Client
	boSSH        *ssh.Client
	model        *mockModel
	docker       *runtime.Docker
	senderSocket string
}

// openCode2 is where the agents image installs OpenCode 2; both majors'
// executables are named opencode, so Bo's ~/.local/bin, first on a run's
// PATH, links it there.
const openCode2 = "/opt/opencode-2/bin/opencode"

func startRealAgents(ctx context.Context, t *testing.T, tune func(*Config)) *realAgents {
	t.Helper()
	return startRealAgentsWith(ctx, t, tune, nil)
}

// startRealAgentsWith also lets prepare set the built server up before it runs.
func startRealAgentsWith(ctx context.Context, t *testing.T, tune func(*Config), prepare func(*Server)) *realAgents {
	t.Helper()
	image := os.Getenv("CLOUDFIELD_AGENTS_IMAGE")
	if image == "" {
		t.Skip("CLOUDFIELD_AGENTS_IMAGE unset; build the image with make agents-image, then run make test-agents (docs/testing.md)")
	}
	if !dockerReachable(t) {
		t.Fatal("CLOUDFIELD_AGENTS_IMAGE is set but the Docker daemon is unreachable")
	}

	// dockerRuntime's containers have no network, and these must reach the
	// mock model. The network is internal, so the agents reach the host,
	// where the mock listens on its gateway, and nothing else: an agent that
	// picks a model the test did not configure fails instead of reaching it.
	cli := newDockerCLI(t)
	label := "cloudfield.test=" + t.Name()
	// A run that was killed left its containers and network; Docker's
	// address pools run out after a few dozen such networks.
	removeLabeledContainers(t, cli, label)
	removeLabeledNetworks(ctx, t, cli, label)
	agentNet := fmt.Sprintf("cloudfield-test-agents-%d", time.Now().UnixNano())
	if _, err := cli.NetworkCreate(ctx, agentNet, client.NetworkCreateOptions{
		Driver: "bridge", Internal: true,
		Options: map[string]string{"com.docker.network.bridge.enable_icc": "false"},
		Labels:  map[string]string{"cloudfield.test": t.Name()},
	}); err != nil {
		t.Fatalf("create %s: %v", agentNet, err)
	}
	t.Cleanup(func() {
		if _, err := cli.NetworkRemove(context.WithoutCancel(ctx), agentNet, client.NetworkRemoveOptions{}); err != nil {
			t.Logf("remove %s: %v", agentNet, err)
		}
	})
	docker, err := runtime.NewDocker(runtime.WithLabels(map[string]string{"cloudfield.test": t.Name()}), runtime.WithNetworkMode(agentNet))
	if err != nil {
		t.Fatalf("NewDocker: %v", err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	t.Cleanup(func() { removeLabeledContainers(t, cli, label) })

	t.Setenv("CLOUDFIELD_FAKE_AGENT", "sleep 600")
	e := &coordEnv{
		rt:           docker,
		image:        image,
		serverBinary: buildServerBinary(t),
		dataDir:      filepath.Join(shortTempDir(t), "data"),
		tune:         tune,
		prepare:      prepare,
	}
	srv := e.seed(ctx, t, false)
	ctrl, sshClient := srv.control(t, e.ada.key)
	sender := e.launch(t, ctrl, "send mail to the agents under test", "fake")
	senderSocket := waitCoordSocket(t, e.coordDir(sender.ID))

	// The network's gateway is the host as run containers reach it.
	network, err := cli.NetworkInspect(ctx, agentNet, client.NetworkInspectOptions{})
	if err != nil {
		t.Fatalf("inspect %s: %v", agentNet, err)
	}
	if len(network.Network.IPAM.Config) == 0 {
		t.Fatalf("%s has no IPAM config", agentNet)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(network.Network.IPAM.Config[0].Gateway.String(), "0"))
	if err != nil {
		t.Fatalf("listen for the mock model: %v", err)
	}
	model := &mockModel{answer: realAgentAnswer}
	modelServer := &httptest.Server{Listener: ln, Config: &http.Server{Handler: model}}
	modelServer.Start()
	t.Cleanup(modelServer.Close)
	e.signInAgents(t, modelServer.URL)
	boCtrl, boSSH := srv.control(t, e.bo.key)

	return &realAgents{e: e, srv: srv, ctrl: ctrl, sshClient: sshClient, boCtrl: boCtrl, boSSH: boSSH, model: model, docker: docker, senderSocket: senderSocket}
}

// signInAgents points Claude Code, Codex and OpenCode 1 in Ada's home, and
// OpenCode 2 in Bo's, at the mock model at modelURL.
func (e *coordEnv) signInAgents(t *testing.T, modelURL string) {
	t.Helper()
	t.Setenv("ANTHROPIC_API_KEY", realAgentKey)
	t.Setenv("ANTHROPIC_BASE_URL", modelURL)

	claudeState, err := json.Marshal(map[string]any{
		"hasCompletedOnboarding": true,
		"customApiKeyResponses":  map[string][]string{"approved": {realAgentKey[len(realAgentKey)-20:]}},
		"projects":               map[string]any{domain.PrimaryRepoPath: map[string]bool{"hasTrustDialogAccepted": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for member, files := range map[domain.MemberID]map[string]string{
		e.ada.id: {
			".claude.json":          string(claudeState),
			".claude/settings.json": `{"skipDangerousModePermissionPrompt": true}`,
			".codex/auth.json":      `{"auth_mode": "apikey", "OPENAI_API_KEY": "` + realAgentKey + `"}`,
			".codex/config.toml": fmt.Sprintf("openai_base_url = %q\nmodel = \"mock-model\"\ndeveloper_instructions = \"Keep the member's coding rules.\"\ncheck_for_update_on_startup = false\nmodel_auto_compact_token_limit = %d\n\n[projects.%q]\ntrust_level = \"trusted\"\n",
				modelURL+"/v1", codexCompactLimit, domain.PrimaryRepoPath),
			".config/opencode/opencode.json": openCodeConfig(t, modelURL, nil),
		},
		e.bo.id: {
			// OpenCode 2 summarizes in the background by default, so the
			// request after a compacting step could still miss the summary, and
			// it keeps recent turns out of the summary, which would then name
			// the turn before the compacting one.
			".config/opencode/opencode.json": openCodeConfig(t, modelURL, map[string]any{"compaction": map[string]any{"background": false, "keep": map[string]int{"tokens": 0}}}),
		},
	} {
		for name, body := range files {
			path := filepath.Join(e.dataDir, "homes", string(member), name)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	link := filepath.Join(e.dataDir, "homes", string(e.bo.id), ".local", "bin", "opencode")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(openCode2, link); err != nil {
		t.Fatal(err)
	}
}

// openCodeConfig points OpenCode's Anthropic provider at the mock, with a
// context small enough that a compacting step's usage overflows it.
func openCodeConfig(t *testing.T, modelURL string, extra map[string]any) string {
	t.Helper()
	config := map[string]any{
		"model":       "anthropic/mock-model",
		"small_model": "anthropic/mock-model",
		"autoupdate":  false,
		"share":       "disabled",
		"provider": map[string]any{"anthropic": map[string]any{
			"options": map[string]any{"baseURL": modelURL + "/v1", "apiKey": realAgentKey},
			"models": map[string]any{"mock-model": map[string]any{
				"name": "mock-model", "limit": map[string]int{"context": codexCompactLimit, "output": 8192},
			}},
		}},
	}
	maps.Copy(config, extra)
	body, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// realAgent is one agent the suite runs: a harness, and for OpenCode a
// major, with the member whose home holds that major.
type realAgent struct {
	name    string
	harness string
	ctrl    *protocol.Client
	ssh     *ssh.Client
	// home is the host path of the member home the agent runs in.
	home string
}

func (r *realAgents) agents() []realAgent {
	return []realAgent{
		{name: "claude", harness: "claude", ctrl: r.ctrl, ssh: r.sshClient},
		{name: "codex", harness: "codex", ctrl: r.ctrl, ssh: r.sshClient},
		{name: "opencode-1", harness: "opencode", ctrl: r.ctrl, ssh: r.sshClient},
		{name: "opencode-2", harness: "opencode", ctrl: r.boCtrl, ssh: r.boSSH, home: filepath.Join(r.e.dataDir, "homes", string(r.e.bo.id))},
	}
}

func (r *realAgents) launch(t *testing.T, a *realAgentRun, task string) {
	t.Helper()
	var launched protocol.RunLaunchResult
	if err := a.ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(r.e.ws.ID), Task: task, Harness: a.agent, Mode: string(a.mode),
	}, &launched); err != nil {
		t.Fatalf("run.launch %s %s: %v", a.agent, a.mode, err)
	}
	a.run = launched.Run
	if a.mode == domain.LaunchTUI {
		client := r.sshClient
		if a.ssh != nil {
			client = a.ssh
		}
		a.observer = openObserver(t, client, a.run.ID)
	}
}

func TestIntegrationRealAgents(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	r := startRealAgents(ctx, t, nil)
	e, srv, model, senderSocket, launch := r.e, r.srv, r.model, r.senderSocket, r.launch

	t.Run("agents", func(t *testing.T) {
		for _, ag := range r.agents() {
			for mode, modeName := range realAgentModes {
				if mode == domain.LaunchHeadless {
					continue
				}
				t.Run(ag.name+"-"+modeName, func(t *testing.T) {
					t.Parallel()
					agent := ag.harness
					a := &realAgentRun{srv: srv, ctrl: ag.ctrl, ssh: ag.ssh, model: model, workspace: string(e.ws.ID), agent: agent, mode: mode, marker: "real-agent-" + ag.name + "-" + modeName}
					// Cloudfield asks a turn that ended without a report for one: a
					// Standard Claude Code stop is held, and an Enhanced session
					// and a Standard Codex one are prompted. A Standard OpenCode
					// session is not asked (docs/harnesses.md), so its turn ends
					// waiting.
					asked := agent != "opencode" || mode != domain.LaunchTUI
					unreported := func(turn string) turnWant {
						if asked {
							return turnWant{activity: domain.ActivityAnswered, cause: events.CauseReport, outcome: protocol.CoordOutcomeAnswered, summary: remindedPrefix + turn, reminders: 1}
						}
						return turnWant{activity: domain.ActivityWaiting, cause: events.CauseTurnEnd}
					}
					gate := a.marker + "/gate"
					model.script(gate, step{command: realAgentCommand})
					refused := openCodeFirstModelRefusals(ag.home)
					launch(t, a, tagged(gate)+" run the command, then stop.")
					if ag.name == "opencode-2" && mode == domain.LaunchTUI && a.firstTurnRefused(ctx, ag.home, refused) {
						t.Logf("known gap (#2120): OpenCode 2 started the first turn on one of its own models before the configured one was listed, and the provider pin refused it with ModelUnavailableError; launching the session again")
						launch(t, a, tagged(gate)+" run the command, then stop.")
					}

					if ag.name == "opencode-1" && mode == domain.LaunchTUI && !a.started(ctx, 2*time.Minute) {
						// The case still requires what Cloudfield controls: the
						// launch recorded its instructions, and the session is
						// live and working, not exited or parked.
						if r := a.get(t); !stillStarting(r) {
							t.Fatalf("OpenCode 1 sent the model no request in 2m and the session is %s/%s (%q), not running and working: not the #2097 slow start", r.Status, r.Activity, r.Reason)
						}
						t.Logf("known gap: OpenCode 1 takes minutes to start while any plugin is configured, and a Standard launch loads two; the model got no request in 2m (#2097)")
						a.noted(t)
						return
					}

					if !t.Run("turn", func(t *testing.T) {
						a.waitFor(ctx, t, "the tool call's output", func() bool { return model.saw(tagged(gate), realAgentOutput) })
						a.instructed(t)
						a.waitIdle(ctx, t, 0)
						a.waitFor(ctx, t, "the model's answer in the run", func() bool { return strings.Contains(a.transcript(), realAgentAnswer) })
						a.check(ctx, t, gate, 0, unreported(gate))
					}) {
						return
					}

					t.Run("wake", func(t *testing.T) {
						if err := harness.WakeRefusal(agent, mode); err != nil {
							t.Skipf("Cloudfield cannot wake this run: %v", err)
						}
						seq := a.get(t).StatusSeq
						// One sender wakes every case at once, more than its
						// send burst.
						if err := sendAsLead(ctx, t, senderSocket, protocol.CoordSendParams{
							ToRunID: a.run.ID, Body: "this mail only has to wake you", IdempotencyKey: "wake-" + a.marker,
						}); err != nil {
							t.Fatalf("coord.send to %s: %v", a.run.ID, err)
						}
						prompt, _, _ := strings.Cut(protocol.CoordInboxContext(1), ".")
						a.waitFor(ctx, t, "a turn prompted by the mail", func() bool { return model.saw(a.marker, prompt) })
						a.waitIdle(ctx, t, seq)
					})

					// Every turn below reports, or is reminded to, so a failure
					// says which link broke.
					turns := []struct {
						name  string
						steps func(turn string) []step
						want  func(turn string) turnWant
					}{{
						name: "waiting",
						steps: func(turn string) []step {
							return []step{{command: reportCommand("waiting --for ci --until time:1h", turn)}}
						},
						want: func(turn string) turnWant {
							return turnWant{activity: domain.ActivityWaitingCI, cause: events.CauseReport, outcome: protocol.CoordOutcomeWaiting, waitingFor: protocol.CoordWaitingForCI, summary: turn}
						},
					}, {
						name:  "answered",
						steps: func(turn string) []step { return []step{{command: reportCommand("answered", turn)}} },
						want: func(turn string) turnWant {
							return turnWant{activity: domain.ActivityAnswered, cause: events.CauseReport, outcome: protocol.CoordOutcomeAnswered, summary: turn}
						},
					}, {
						// The report lands after the turn ended, which a
						// reminder may race.
						name: "late-report",
						steps: func(turn string) []step {
							// A reminder gets the same report, so whichever lands
							// last leaves the run where the late one should.
							model.remind(turn, "waiting --for process --until time:1h")
							// Codex kills a command's process group once it exits,
							// so the command waits for the report's line, printed
							// only after setsid has left that group.
							return []step{{command: "{ setsid sh -c \"echo; exec >/dev/null 2>&1; sleep 15; " + reportCommand("waiting --for process --until time:1h", turn) + "\" & } | read -r _"}}
						},
						want: func(turn string) turnWant {
							return turnWant{activity: domain.ActivityWaitingTools, cause: events.CauseReport, outcome: protocol.CoordOutcomeWaiting, waitingFor: protocol.CoordWaitingForProcess, summary: turn, reminders: -1, late: true}
						},
					}, {
						name: "compaction",
						steps: func(turn string) []step {
							model.script(compacted(turn), step{command: reportCommand("answered", turn)})
							return []step{{command: realAgentCommand, usage: compactingUsage}}
						},
						want: func(turn string) turnWant {
							// Claude Code may compact only after a held stop, so
							// the reminder can come first.
							return turnWant{activity: domain.ActivityAnswered, cause: events.CauseReport, outcome: protocol.CoordOutcomeAnswered, summary: turn, reminders: -1, compacted: true}
						},
					}, {
						name: "subagent",
						steps: func(turn string) []step {
							model.script(turn+"/sub", step{command: "sleep 8"})
							return []step{{subagent: subagentTagged(turn+"/sub") + " run the subagent's step."}}
						},
						want: func(turn string) turnWant {
							want := unreported(turn)
							want.subagent = turn + "/sub"
							// Enhanced OpenCode 2 answers the subagent's result in a
							// turn of its own and sends nothing when it ends.
							want.quietEnd = ag.name == "opencode-2" && mode == domain.LaunchACP
							return want
						},
					}, {
						name:  "needs-input",
						steps: func(turn string) []step { return []step{{command: reportCommand("needs-input", turn)}} },
						want: func(turn string) turnWant {
							return turnWant{activity: domain.ActivityNeedsYou, cause: events.CauseHuman, outcome: protocol.CoordOutcomeNeedsInput, summary: turn, needsYou: true}
						},
					}}
					compacted := false
					for i, tc := range turns {
						stalled := false
						if !t.Run(tc.name, func(t *testing.T) {
							turn := a.marker + "/" + tc.name
							steps := tc.steps(turn)
							model.script(turn, steps...)
							want := tc.want(turn)
							seq := a.get(t).StatusSeq
							if err := a.ctrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
								RunID: a.run.ID, Message: tagged(turn) + " do the scripted step.", IdempotencyKey: fmt.Sprintf("%s-%d", a.marker, i),
							}, nil); err != nil {
								t.Fatalf("run.inject: %v", err)
							}
							compacted = compacted || want.compacted
							if ag.name == "opencode-1" && mode == domain.LaunchACP && compacted && !a.settles(ctx, seq, 2*time.Minute) {
								if r := a.get(t); stoppedAfterCompacting(r, a.askedToCompact(), a.sawFinalRequest(turn, steps, want)) {
									t.Logf("known gap: Enhanced OpenCode 1 stops working after it compacts; the run stayed %s/%s for 2m (#2092)", r.Status, r.Activity)
									stalled = true
									return
								}
							}
							if want.subagent != "" {
								// Its answer is its last request. Standard Claude Code
								// runs it in the background, so the main turn can end
								// waiting on it. Cloudfield misses a Codex subagent, and a
								// Standard Claude Code Stop can omit its background one.
								gapAllowed := agent == "codex" || mode == domain.LaunchTUI
								var gaps, wrong []string
								a.waitFor(ctx, t, "the subagent's answer", func() bool {
									if len(a.subagentBodies(want.subagent)) == 0 {
										return false
									}
									// A state read after the subagent answered may be
									// the turn's end.
									r := a.get(t)
									if len(a.subagentBodies(want.subagent)) >= 2 {
										return true
									}
									state := fmt.Sprintf("%s/%s (%s: %q)", r.Status, r.Activity, r.Cause, r.Reason)
									held := domain.RunActivity(r.Activity) == domain.ActivityWaitingAgents
									switch {
									case needsYou(r), !gapAllowed && (r.Status != string(domain.RunRunning) || domain.RunActivity(r.Activity) != domain.ActivityWorking && !held):
										wrong = append(wrong, state)
									case r.Status == string(domain.RunRunning) && (domain.RunActivity(r.Activity) == domain.ActivityWorking || held):
									default:
										gaps = append(gaps, state)
									}
									return false
								})
								if len(gaps) > 0 {
									t.Logf("known gap: Cloudfield misses this agent's subagent, so the run showed %s while it worked", strings.Join(slices.Compact(gaps), ", "))
								}
								if len(wrong) > 0 {
									t.Errorf("while the subagent ran the run was %s, want running and working, or waiting on its task, and never needing you", strings.Join(slices.Compact(wrong), ", "))
								}
							}
							a.check(ctx, t, turn, seq, want)
							if want.subagent != "" && mode == domain.LaunchACP {
								a.subagentPrompt(ctx, t, subagentTagged(want.subagent), subagentTagged(want.subagent)+" run the subagent's step."+stepMark(turn, 0))
							}
						}) || stalled {
							return
						}
					}
				})
			}
		}

		// A Background run ends with its turn: it is never reminded, cannot
		// ask its user, and finishes on its report.
		for _, ag := range r.agents() {
			agent := ag.harness
			t.Run(ag.name+"-background", func(t *testing.T) {
				t.Parallel()
				for _, tc := range []struct {
					name    string
					steps   func(turn string) []step
					outcome string
				}{{
					name:    "success",
					steps:   func(turn string) []step { return []step{{command: reportCommand("success", turn)}} },
					outcome: protocol.CoordOutcomeSuccess,
				}, {
					name: "silent",
					steps: func(turn string) []step {
						return []step{{command: realAgentCommand}, {command: reportCommand("needs-input", turn)}}
					},
				}} {
					t.Run(tc.name, func(t *testing.T) {
						t.Parallel()
						a := &realAgentRun{srv: srv, ctrl: ag.ctrl, model: model, workspace: string(e.ws.ID), agent: agent, mode: domain.LaunchHeadless, marker: "real-agent-" + ag.name + "-background-" + tc.name}
						turn := a.marker + "/turn"
						model.script(turn, tc.steps(turn)...)
						launch(t, a, tagged(turn)+" do the scripted steps.")
						a.waitFor(ctx, t, "the run to finish", func() bool { return domain.RunStatus(a.get(t).Status).Terminal() })
						a.instructed(t)
						r := a.get(t)
						if got := domain.RunStatus(r.Status); got != domain.RunCompleted {
							t.Errorf("finished %s (%q), want %s", got, r.Reason, domain.RunCompleted)
						}
						if n := a.reminders(turn); n != 0 {
							t.Errorf("a Background run was reminded %d times", n)
						}
						receipts := a.receipts(t, turn)
						switch {
						case tc.outcome == "" && len(receipts) != 0:
							t.Errorf("unexpected report receipts %+v", receipts)
						case tc.outcome != "" && (len(receipts) != 1 || receipts[0].Outcome != tc.outcome):
							t.Errorf("report receipts %+v, want one %s", receipts, tc.outcome)
						}
						if tc.outcome == "" && !model.saw(tagged(turn), coord.ErrCannotAsk.Error()) {
							t.Errorf("the agent was not told it cannot ask:%s", model.tails(tagged(turn)))
						}
						// A Background run never needs a member; its success awaits review.
						if needsYou(r) {
							t.Errorf("needs you (review %q), want not", r.Review)
						}
						if got, want := domainRun(r).AwaitsReview(r.Paused), tc.outcome == protocol.CoordOutcomeSuccess; got != want {
							t.Errorf("awaits review = %v (review %q), want %v", got, r.Review, want)
						}
					})
				}
			})
		}

		r.restoreCases(ctx, t)
		r.keepCases(ctx, t)
		r.terminalCases(ctx, t)
		r.resumeCases(ctx, t)
	})
}

func reportCommand(outcome, turn string) string {
	return coordtransport.CLIPath + " report --outcome " + outcome + " --summary '" + turn + "'"
}

// turnWant is where a turn must leave the run. Reminders is how many
// report reminders the turn's conversation may hold, -1 for at most one.
type turnWant struct {
	activity   domain.RunActivity
	cause      events.RunStatusCause
	outcome    string
	waitingFor string
	summary    string
	needsYou   bool
	reminders  int
	compacted  bool
	subagent   string
	// quietEnd is set when the turn the agent starts on its own ends only
	// after the two minutes of quiet acphost waits for an agent that sends
	// no end for it (autonomousQuiet), so the reminder comes after them.
	quietEnd bool
	// late is set when the turn's report lands after the turn ended.
	late bool
}

type realAgentRun struct {
	srv       *coordServer
	ctrl      *protocol.Client
	model     *mockModel
	workspace string
	agent     string
	mode      domain.LaunchMode
	marker    string
	// ssh attaches to a Standard run; nil is the suite's first member's.
	ssh *ssh.Client

	run      protocol.Run
	observer *attachConn
}

func (a *realAgentRun) get(t *testing.T) protocol.Run {
	t.Helper()
	var res protocol.RunResult
	if err := a.ctrl.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: a.run.ID}, &res); err != nil {
		t.Fatalf("run.get %s: %v", a.run.ID, err)
	}
	return res.Run
}

// needsYou is the rule the dashboard's Needs you list applies.
func needsYou(r protocol.Run) bool {
	return domainRun(r).NeedsAttention(r.Paused)
}

func domainRun(r protocol.Run) *domain.Run {
	return &domain.Run{
		Status: domain.RunStatus(r.Status), Activity: domain.RunActivity(r.Activity), Reason: r.Reason,
		OutcomeUnseen: r.OutcomeUnseen, Review: domain.RunReview(r.Review),
	}
}

// noted fails unless the launch recorded where the run instructions went.
func (a *realAgentRun) noted(t *testing.T) {
	t.Helper()
	noted := false
	a.events(t, func(_ protocol.Event, p events.TimelinePayload) {
		noted = noted || (p.Kind == events.TimelineNote && strings.HasPrefix(p.Message, "session instructions: "))
	})
	if !noted {
		t.Errorf("instruction missing: no run instructions note on the timeline")
	}
}

// started reports whether the model got a request of the run's within limit.
func (a *realAgentRun) started(ctx context.Context, limit time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for len(a.model.bodies(a.marker)) == 0 {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
	return true
}

// removeLabeledNetworks removes the Docker networks carrying label, which a
// killed run of the test leaves behind.
func removeLabeledNetworks(ctx context.Context, t *testing.T, cli *client.Client, label string) {
	t.Helper()
	list, err := cli.NetworkList(ctx, client.NetworkListOptions{Filters: make(client.Filters).Add("label", label)})
	if err != nil {
		t.Fatalf("list networks labelled %s: %v", label, err)
	}
	for _, n := range list.Items {
		t.Logf("removing leaked network %s (label %s)", n.Name, label)
		if _, err := cli.NetworkRemove(ctx, n.ID, client.NetworkRemoveOptions{}); err != nil {
			t.Fatalf("remove leaked network %s: %v", n.Name, err)
		}
	}
}

// stillStarting is whether a run the #2097 gap may excuse is still live and
// working: an agent that exited or parked is a failure, not a slow start.
func stillStarting(r protocol.Run) bool {
	return r.Status == string(domain.RunRunning) && domain.RunActivity(r.Activity) == domain.ActivityWorking
}

// stoppedAfterCompacting is whether a run the #2092 gap may excuse is the
// stall it names: still live and working, after the model was asked for a
// compaction summary, and the turn's final request never reached the model.
// A crash, a run that never compacted, or a turn the agent finished but
// Cloudfield did not settle is a failure.
func stoppedAfterCompacting(r protocol.Run, compacted, finished bool) bool {
	return compacted && !finished && stillStarting(r)
}

// sawFinalRequest is whether the model got turn's final request: the one
// carrying its report, or its last step's output when the turn reports
// nothing.
func (a *realAgentRun) sawFinalRequest(turn string, steps []step, want turnWant) bool {
	if want.outcome != "" {
		return a.model.saw(a.marker, `\"summary\":\"`+want.summary+`\"`)
	}
	return a.model.saw(tagged(turn), stepMark(turn, len(steps)-1))
}

// askedToCompact is whether the model got a compaction summary request in
// the run's conversation.
func (a *realAgentRun) askedToCompact() bool {
	return slices.ContainsFunc(messagesCompactPrompts, func(prompt string) bool { return a.model.saw(a.marker, prompt) })
}

// openCodeFirstModelRefusal is the error OpenCode 2 logs when Cloudfield's
// provider pin refuses a turn its terminal started on one of OpenCode's own
// models (#2120).
var openCodeFirstModelRefusal = regexp.MustCompile(`ModelUnavailableError: Model unavailable: opencode/`)

// openCodeFirstModelRefusals counts that error in the OpenCode logs of home,
// 0 for no home.
func openCodeFirstModelRefusals(home string) int {
	if home == "" {
		return 0
	}
	logs, _ := filepath.Glob(filepath.Join(home, ".local", "share", "opencode", "log", "*.log"))
	n := 0
	for _, file := range logs {
		if data, err := os.ReadFile(file); err == nil {
			n += len(openCodeFirstModelRefusal.FindAll(data, -1))
		}
	}
	return n
}

// firstTurnRefused reports whether the run's first turn ended as "agent
// failed" before any agent request reached the model, with a new
// openCodeFirstModelRefusal in home's OpenCode logs since there were
// before. Any other end of the first turn is not this gap.
func (a *realAgentRun) firstTurnRefused(ctx context.Context, home string, before int) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	for len(a.model.bodies(a.marker)) == 0 {
		var res protocol.RunResult
		if err := a.ctrl.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: a.run.ID}, &res); err == nil &&
			res.Run.Status == string(domain.RunNeedsAttention) && domain.RunActivity(res.Run.Activity) == domain.ActivityFailed && res.Run.Reason == "agent failed" {
			return openCodeFirstModelRefusals(home) > before
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
	return false
}

// settles reports whether the run parks after status seq after within limit.
func (a *realAgentRun) settles(ctx context.Context, after int64, limit time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		var res protocol.RunResult
		if err := a.ctrl.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: a.run.ID}, &res); err == nil &&
			res.Run.StatusSeq > after && res.Run.Status == string(domain.RunNeedsAttention) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// instructed fails unless the launch recorded where the run instructions
// went and the agent's first request carries the reporting rules.
func (a *realAgentRun) instructed(t *testing.T) {
	t.Helper()
	a.noted(t)
	contract := realAgentContract
	if a.mode == domain.LaunchHeadless {
		contract = backgroundAgentContract
	}
	bodies := a.model.bodies(a.marker)
	if len(bodies) == 0 || !strings.Contains(bodies[0], contract) {
		t.Errorf("instruction missing: the first request does not carry %q", contract)
	} else if a.mode == domain.LaunchACP {
		a.checkInstructions(t, bodies[0])
	}
}

func (a *realAgentRun) checkInstructions(t *testing.T, body string) {
	t.Helper()
	// OpenCode can quote a few lines of the original card in a
	// <system-update> diff when the branch is fixed on resume.
	var req struct {
		System json.RawMessage `json:"system"`
		Input  []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"input"`
	}
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	instructions := string(req.System)
	for _, in := range req.Input {
		if in.Role == "developer" || in.Role == "system" {
			instructions += string(in.Content)
		}
	}
	if n := strings.Count(instructions, "You are Cloudfield session "); n != 1 {
		t.Errorf("model request carries %d system or developer role cards, want one", n)
	}
	if a.agent == "codex" && !strings.Contains(instructions, "Keep the member's coding rules.") {
		t.Error("model request lost the member's developer_instructions")
	}
}

// check waits for turn to leave the run as want says, then names the
// broken link when it does not: the reporting rules missing from the
// requests, a report never made, a report made but lost, or a report
// recorded but misclassified.
func (a *realAgentRun) check(ctx context.Context, t *testing.T, turn string, after int64, want turnWant) {
	t.Helper()
	// A reminder's summary names its turn, so only a turn that may be
	// reminded may settle on it.
	reason := func(r protocol.Run) bool {
		return want.summary == "" || strings.Contains(r.Reason, want.summary) &&
			(strings.HasPrefix(want.summary, remindedPrefix) || want.reminders < 0 || !strings.Contains(r.Reason, remindedPrefix))
	}
	// A report settles the run as its command returns, which can be before
	// the agent sends the command's output to the model.
	accepted := func() bool {
		return want.outcome == "" || want.late || a.model.saw(a.marker, `\"summary\":\"`+want.summary+`\"`)
	}
	settled := func(r protocol.Run) bool {
		return r.StatusSeq > after && r.Status == string(domain.RunNeedsAttention) && domain.RunActivity(r.Activity) == want.activity &&
			events.RunStatusCause(r.Cause) == want.cause && reason(r) && (!want.late || len(a.receipts(t, want.summary)) > 0) && accepted()
	}
	limit := 2 * time.Minute
	if want.quietEnd {
		limit += 2 * time.Minute
	}
	deadline, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	r := a.get(t)
	for !settled(r) && deadline.Err() == nil {
		select {
		case <-deadline.Done():
		case <-time.After(250 * time.Millisecond):
		}
		r = a.get(t)
	}
	receipts := a.receipts(t, want.summary)
	bodies := a.turnBodies(turn)
	var problems []string
	switch {
	case len(bodies) == 0:
		problems = append(problems, "the model never saw the turn")
	case !strings.Contains(bodies[len(bodies)-1], realAgentContract):
		problems = append(problems, "instruction missing: the turn's last request does not carry the reporting rules")
	}
	if want.compacted {
		compactedBodies := a.model.bodies(tagged(compacted(turn)))
		switch {
		case len(compactedBodies) == 0:
			problems = append(problems, "the agent never compacted")
		case !strings.Contains(compactedBodies[0], realAgentContract):
			problems = append(problems, "instruction missing: the first request after compaction does not carry the reporting rules")
		case a.mode == domain.LaunchACP:
			a.checkInstructions(t, compactedBodies[0])
		}
	}
	if want.subagent != "" {
		// The subagent answered before check, so a reminder held for its
		// stop would show.
		for _, body := range a.subagentBodies(want.subagent) {
			if strings.Contains(body, coordhooks.ReportReminderLead) {
				problems = append(problems, "the subagent was reminded to report")
				break
			}
		}
	}
	switch n := a.reminders(turn); {
	case want.reminders < 0 && n > 1:
		problems = append(problems, fmt.Sprintf("the turn was reminded %d times, want at most 1", n))
	case want.reminders >= 0 && n != want.reminders:
		problems = append(problems, fmt.Sprintf("the turn was reminded %d times, want %d", n, want.reminders))
	}
	if want.outcome != "" {
		// The report's output, as a tool output inside a request. A late
		// report's output goes nowhere.
		reached := accepted()
		switch {
		case len(receipts) == 0 && !reached:
			problems = append(problems, "report never made: no report output reached the model")
		case len(receipts) == 0:
			problems = append(problems, "report lost: no timeline receipt for the report")
		case !reached:
			problems = append(problems, "report lost: the timeline has the report but its output never reached the model")
		case len(receipts) != 1:
			problems = append(problems, fmt.Sprintf("%d report receipts, want 1", len(receipts)))
		case receipts[0].Outcome != want.outcome || receipts[0].WaitingFor != want.waitingFor:
			problems = append(problems, fmt.Sprintf("report recorded as %s/%s, want %s/%s", receipts[0].Outcome, receipts[0].WaitingFor, want.outcome, want.waitingFor))
		case want.late && !a.parkedBefore(t, after, want.summary):
			problems = append(problems, "the late report landed before the turn ended")
		}
	}
	if !settled(r) {
		problems = append(problems, fmt.Sprintf("misclassified: the run is %s/%s (cause %q, reason %q), want needs-attention/%s (cause %q, reason with %q)",
			r.Status, r.Activity, r.Cause, r.Reason, want.activity, want.cause, want.summary))
	}
	if got := needsYou(r); got != want.needsYou {
		problems = append(problems, fmt.Sprintf("Needs you = %v, want %v", got, want.needsYou))
	}
	if len(problems) > 0 {
		shown := a.transcript()
		t.Fatalf("%s %s %s:\n  %s\nreceipts: %+v\nmodel requests:%s\nshown:\n%s", a.agent, realAgentModes[a.mode], turn,
			strings.Join(problems, "\n  "), receipts, a.model.tails(a.marker), shown[max(0, len(shown)-4000):])
	}
}

// turnBodies are the requests that play turn: its tag is their last.
func (a *realAgentRun) turnBodies(turn string) []string {
	var out []string
	for _, body := range a.model.bodies(tagged(turn)) {
		body = teamMemory.ReplaceAllString(body, "")
		if strings.LastIndex(body, scriptTag) == strings.LastIndex(body, tagged(turn)) {
			out = append(out, body)
		}
	}
	return out
}

// subagentPrompt waits for the call that launched the subagent, the one call
// whose input ever carried tag, to hold the whole prompt that started it in its
// newest snapshot: Claude Code's subagent launch call, and for Codex, which
// Cloudfield does not ask for subagent sessions
// (harness.Capabilities.HiddenSubagents), the spawnAgent tool call codex-acp
// renders through CollabAgentReporter.
func (a *realAgentRun) subagentPrompt(ctx context.Context, t *testing.T, tag, prompt string) {
	t.Helper()
	a.waitFor(ctx, t, "the subagent's prompt on the call that launched it", func() bool {
		page, err := a.srv.srv.sched.ACPHistory(domain.RunID(a.run.ID), 0, 0)
		if err != nil {
			t.Fatalf("ACP history: %v", err)
		}
		last := map[string]json.RawMessage{}
		var tagged []string
		for _, it := range page.Items {
			tc := it.ToolCall
			if tc == nil {
				continue
			}
			last[tc.ID] = tc.RawInput
			if strings.Contains(string(tc.RawInput), tag) && !slices.Contains(tagged, tc.ID) {
				tagged = append(tagged, tc.ID)
			}
		}
		if len(tagged) != 1 {
			return false
		}
		var in struct {
			Prompt string `json:"prompt"`
		}
		return json.Unmarshal(last[tagged[0]], &in) == nil && in.Prompt == prompt
	})
}

func (a *realAgentRun) subagentBodies(script string) []string {
	var out []string
	for _, body := range a.model.bodies(subagentTagged(script)) {
		if !strings.Contains(body, scriptTag) {
			out = append(out, body)
		}
	}
	return out
}

// reminders is how many report reminders the mock answered in turn,
// before or after compaction.
func (a *realAgentRun) reminders(turn string) int {
	n := 0
	for _, script := range []string{turn, compacted(turn)} {
		most := 0
		for _, body := range a.model.bodies(remindedMark(script)) {
			most = max(most, strings.Count(body, remindedMark(script)))
		}
		n += most
	}
	return n
}

func (a *realAgentRun) receipts(t *testing.T, summary string) []events.TimelinePayload {
	t.Helper()
	var out []events.TimelinePayload
	a.events(t, func(_ protocol.Event, p events.TimelinePayload) {
		if p.Kind == events.TimelineReport && p.Summary == summary {
			out = append(out, p)
		}
	})
	return out
}

// parkedBefore reports whether the run parked after status seq after and
// before its report with summary reached the timeline.
func (a *realAgentRun) parkedBefore(t *testing.T, after int64, summary string) bool {
	t.Helper()
	parked := false
	landed := false
	a.events(t, func(ev protocol.Event, p events.TimelinePayload) {
		if ev.Type == string(events.TypeRunStatus) {
			var status events.RunStatusPayload
			if err := json.Unmarshal(ev.Payload, &status); err != nil {
				t.Fatal(err)
			}
			parked = parked || (!landed && status.StatusSeq > after && status.To == domain.RunNeedsAttention)
		}
		landed = landed || (p.Kind == events.TimelineReport && p.Summary == summary)
	})
	return parked && landed
}

// events visits the run's timeline and status events, oldest first; p is
// zero for a status event.
func (a *realAgentRun) events(t *testing.T, visit func(ev protocol.Event, p events.TimelinePayload)) {
	t.Helper()
	var after uint64
	for {
		var page protocol.WorkspaceTimelineResult
		if err := a.ctrl.Call(protocol.MethodWorkspaceTimeline, protocol.WorkspaceTimelineParams{
			WorkspaceID: a.workspace, RunID: a.run.ID, Types: []string{string(events.TypeTimeline), string(events.TypeRunStatus)}, AfterSeq: after,
		}, &page); err != nil {
			t.Fatalf("workspace.timeline: %v", err)
		}
		for _, ev := range page.Events {
			var p events.TimelinePayload
			if ev.Type == string(events.TypeTimeline) {
				if err := json.Unmarshal(ev.Payload, &p); err != nil {
					t.Fatal(err)
				}
			}
			visit(ev, p)
		}
		if !page.More {
			return
		}
		after = page.NextSeq
	}
}

func (a *realAgentRun) waitIdle(ctx context.Context, t *testing.T, after int64) {
	t.Helper()
	a.waitFor(ctx, t, "the run to settle idle", func() bool {
		r := a.get(t)
		activity := domain.RunActivity(r.Activity)
		return r.StatusSeq > after && r.Status == string(domain.RunNeedsAttention) && (activity == domain.ActivityWaiting || activity == domain.ActivityAnswered)
	})
}

func (a *realAgentRun) waitFor(ctx context.Context, t *testing.T, what string, done func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	for !done() {
		select {
		case <-ctx.Done():
			shown := a.transcript()
			t.Fatalf("%s %s: no %s: %v\nrun: %+v\nmodel requests:%s\nshown:\n%s", a.agent, realAgentModes[a.mode], what, ctx.Err(),
				a.get(t), a.model.tails(a.marker), shown[max(0, len(shown)-4000):])
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// A TUI moves the cursor between words instead of printing spaces, so
// whitespace goes with the control sequences.
var terminalControl = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b[()][0-9A-Za-z]|\x1b[=>78]|\s`)

func (a *realAgentRun) transcript() string {
	switch a.mode {
	case domain.LaunchTUI:
		return terminalControl.ReplaceAllString(a.observer.output(), "")
	case domain.LaunchHeadless:
		return ""
	}
	page, err := a.srv.srv.sched.ACPHistory(domain.RunID(a.run.ID), 0, 0)
	if err != nil {
		return "ACP history: " + err.Error()
	}
	var b strings.Builder
	for _, it := range page.Items {
		fmt.Fprintf(&b, "%s %s", it.Kind, it.StopReason)
		if it.Message != nil {
			b.WriteString(" " + it.Message.Text)
		}
		b.WriteByte('\n')
	}
	return b.String()
}
