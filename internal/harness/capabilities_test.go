package harness

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestCapabilityTable(t *testing.T) {
	status := map[Reporter]string{ReporterFull: "turn start and end", ReporterTurnEnd: "turn end only", ReporterNone: "none"}
	hooks := map[Hooks]string{HooksManaged: "hooks", HooksByHand: "hooks you install"}
	enhanced := map[Enhanced]string{EnhancedAdapter: "adapter", EnhancedNative: "built in", EnhancedNone: "none"}
	yes := map[bool]string{true: "yes", false: "no"}
	suggests := map[bool]string{true: "Enhanced", false: "Standard"}
	var want strings.Builder
	want.WriteString("| `--agent` | Standard status | Standard mail | Enhanced | Mode switch | Background tasks | Idle sleep | Reopens after release | Side questions | Unwind | Set up suggests |\n")
	want.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, p := range Profiles() {
		if p.Name == "custom" {
			continue
		}
		c := p.Capabilities
		var mail []string
		if c.Hooks != HooksNone {
			mail = append(mail, hooks[c.Hooks])
		}
		if c.IdleWake {
			mail = append(mail, map[bool]string{true: "typed idle wake", false: "idle wake"}[c.TypedWake])
		}
		if c.Steer {
			mail = append(mail, "mid-turn steer")
		}
		if len(mail) == 0 {
			mail = []string{"none"}
		}
		fmt.Fprintf(&want, "| `%s` | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", p.Name, status[c.Status], strings.Join(mail, " and "),
			enhanced[p.EnhancedSupport()], yes[c.ModeSwitch], yes[c.BackgroundTasks], yes[c.Sleep], yes[c.Reopens], yes[len(p.SideQuestionArgs) > 0], yes[c.Unwind], suggests[c.EnhancedDefault])
	}
	doc, err := os.ReadFile("../../docs/harnesses.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), "\n"+want.String()+"\n") {
		t.Fatalf("docs/harnesses.md's capability table does not match the registry; replace it with:\n\n%s", want.String())
	}
}

func TestCapabilitiesNeedTheirLaunch(t *testing.T) {
	for _, p := range Profiles() {
		c := p.Capabilities
		if c.IdleWake && c.Hooks != HooksManaged && !c.Steer && !c.TypedWake {
			t.Errorf("%s: idle wake rides on the managed hooks, the app-server or a typed line", p.Name)
		}
		if c.TypedWake != slices.Contains([]string{"copilot", "cursor", "gemini"}, p.Name) || c.TypedWake && !c.IdleWake {
			t.Errorf("%s: only Copilot, Gemini and Cursor are woken by a typed line, which is their idle wake", p.Name)
		}
		if !c.IdleWake && p.EnhancedSupport() != EnhancedNone {
			t.Errorf("%s: WakeRefusal tells an agent with no idle wake that it has no Enhanced mode", p.Name)
		}
		if (c.EnhancedDefault || c.BackgroundACP || c.ModeSwitch || c.BackgroundTasks || c.Sleep || c.Reopens || c.Unwind) && p.EnhancedSupport() == EnhancedNone {
			t.Errorf("%s: declares an Enhanced capability with no ACP command", p.Name)
		}
		// codex-acp 2.13.0 sends child sessions to a client that declares
		// them (src/subagents/AcpSubagents.ts subagentProtocol), which
		// Cloudfield does not read for Codex yet; every other agent keeps
		// declaring them.
		if c.HiddenSubagents != (p.Name == "codex") {
			t.Errorf("%s: hides its subagents %v, want only Codex to", p.Name, c.HiddenSubagents)
		}
		if c.ModeSwitch && len(p.ResumeArgs) == 0 {
			t.Errorf("%s: switches modes but its terminal cannot resume a session", p.Name)
		}
	}
}
