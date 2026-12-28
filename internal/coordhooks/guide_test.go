package coordhooks

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestRoleCardRespectsSelectedBranchAndPR(t *testing.T) {
	card := RoleCard(Guide{BranchFixed: true, ReviewBase: "release/2.4", PullRequest: 42, Role: RoleInteractive})
	if strings.Contains(card, "name your git branch") || !strings.Contains(card, "pull request #42") || !strings.Contains(card, "release/2.4") {
		t.Fatalf("the launch context was lost: %s", card)
	}
}

// A Background run ends with its turn, so whatever its role it is never
// offered needs-input, waiting or answered; a run nothing resumes while idle
// waits inside its turn instead of reporting waiting. Every other run ends
// each turn with a report, answered when nothing is pending.
func TestGuidanceOffersOnlyUsableOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name         string
		g            Guide
		want, refuse []string
	}{
		{"background", Guide{Role: RoleBackground, Background: true},
			[]string{"never report needs-input, waiting or answered", "inbox --wait 30"}, []string{"- needs-input", "- waiting", "- answered"}},
		{"standard interactive", Guide{Role: RoleInteractive},
			[]string{"REPORT ONCE A TURN", "- answered: ", "- needs-input: only", "use needs-input", "never report waiting"},
			[]string{"- waiting", "--for"}},
		{"enhanced interactive", Guide{Role: RoleInteractive, Wake: true},
			[]string{"- answered: ", "- waiting: ", "use needs-input", "Not while cloudfield_status shows protected", "Then give the result as text and stop", "Report again only if a refusal, `resolved` or new input changes it."},
			[]string{"without a report", "before the report", "as your last action"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			card := RoleCard(tc.g)
			for _, want := range tc.want {
				if !strings.Contains(card, want) {
					t.Errorf("card lacks %q: %s", want, card)
				}
			}
			for _, refuse := range tc.refuse {
				if strings.Contains(card, refuse) {
					t.Errorf("card carries %q: %s", refuse, card)
				}
			}
		})
	}
}

// The MCP brief must stand alone in the first 448 bytes of instructions, and
// the role card's reporting contract stays short enough to read every turn.
func TestBriefFitsEveryLaunch(t *testing.T) {
	for _, role := range []string{RoleInteractive, RoleBackground} {
		for _, background := range []bool{false, true} {
			for _, wake := range []bool{false, true} {
				for _, cli := range []string{OldCLI, NewCLI} {
					g := Guide{Role: role, Background: background, Wake: wake && !background, Questions: wake, CLI: cli}
					brief := Brief(g)
					rule := "Report once a turn with cloudfield_report"
					if background {
						rule = "End every turn with exactly one cloudfield_report"
					}
					if len(brief) > 448 || !strings.Contains(brief, rule) ||
						(background && strings.Contains(brief, "needs-input =")) || background == strings.Contains(brief, "answered =") {
						t.Errorf("Brief(%+v) is %d bytes: %s", g, len(brief), brief)
					}
					if guide := ReportGuide(g); len(guide) > 1408 {
						t.Errorf("ReportGuide(%+v) is %d bytes: %s", g, len(guide), guide)
					}
				}
			}
		}
	}
}

// Budget the complete recurring prompt, not just its reporting section. A
// child needs extra room for the parent handoff. User-supplied text (issue,
// repository list, etc.) is not truncated to meet these budgets.
func TestRoleCardContextBudget(t *testing.T) {
	for _, tc := range []struct {
		g     Guide
		limit int
	}{
		{Guide{Role: RoleInteractive, Wake: true, Questions: true, DiskLimit: true}, 2944},
		{Guide{Role: RoleInteractive}, 2688},
		{Guide{Role: RoleBackground, Background: true}, 2368},
		{Guide{Role: RoleInteractive, Wake: true, Parent: "run-parent"}, 3200},
	} {
		g := tc.g
		g.CLI, g.RunID = NewCLI, "run-0123456789abcdef"
		if card := RoleCard(g); len(card) > tc.limit {
			t.Errorf("RoleCard(%+v): %d bytes, budget %d", g, len(card), tc.limit)
		}
	}
}

// A run's guide names asking the owner only where its workspace has
// questions on and mail wakes it; otherwise the text is the golden's.
func TestAskOwnerLineNeedsQuestionsAndWake(t *testing.T) {
	for _, g := range []Guide{
		{RunID: "run-self", Role: RoleInteractive, Wake: true},
		{RunID: "run-self", Role: RoleInteractive, Questions: true},
		{RunID: "run-self", Role: RoleInteractive, Wake: true, Questions: true},
	} {
		card, report := RoleCard(g), ReportGuide(g)
		on := g.Wake && g.Questions
		if strings.Count(card, AskOwnerLine) > 1 || strings.Contains(card, AskOwnerLine) != on || strings.Contains(report, "ask --owner") != on {
			t.Errorf("Guide%+v: card names the line = %t, report guide = %t; want %t", g, strings.Contains(card, AskOwnerLine), strings.Contains(report, "ask --owner"), on)
		}
	}
}

// The card lists a feature only where the session has it: every feature
// its role can have where its capabilities are not known, and no subsession
// line for a subsession or a Background session, and the disk line only
// where its launch held it to a disk limit. The untrusted-mail rule goes
// with the inbox.
func TestTheCardNamesOnlyFeaturesTheSessionHas(t *testing.T) {
	all := []string{protocol.MethodDevTerminalStart, protocol.MethodDevBrowserOpen, protocol.MethodChildOptions, protocol.MethodChildStart,
		protocol.MethodCoordSend, protocol.MethodCoordInbox, protocol.MethodMemorySearch}
	every := []string{TerminalLine, BrowserLine, GitLine, SubsessionLine, PeerLine, InboxLine, MemoryLine}
	noSubsession := slices.DeleteFunc(slices.Clone(every), func(line string) bool { return line == SubsessionLine })
	for _, tc := range []struct {
		name string
		g    Guide
		want []string
	}{
		{"unknown", Guide{Role: RoleInteractive}, every},
		{"unknown without reports", Guide{}, []string{TerminalLine, BrowserLine, GitLine, SubsessionLine, MemoryLine}},
		{"all known", Guide{Role: RoleInteractive, Capabilities: all}, every},
		{"browser and inbox", Guide{Role: RoleInteractive, Capabilities: []string{protocol.MethodDevBrowserOpen, protocol.MethodCoordInbox}}, []string{BrowserLine, InboxLine}},
		{"copies", Guide{Role: RoleInteractive, Capabilities: []string{protocol.MethodDevTerminalStart, protocol.CapabilityRunCopy}}, []string{TerminalLine, GitLine, CopyLine}},
		{"subsessions off", Guide{Role: RoleInteractive, Capabilities: []string{protocol.MethodChildOptions}}, []string{NoSubsessionLine}},
		{"none", Guide{Role: RoleInteractive, Capabilities: []string{protocol.MethodCoordReport}}, nil},
		{"disk limit only", Guide{Role: RoleInteractive, Capabilities: []string{protocol.MethodCoordReport}, DiskLimit: true}, []string{DiskLine}},
		{"all known with a disk limit", Guide{Role: RoleInteractive, Capabilities: all, DiskLimit: true}, append(slices.Clone(every), DiskLine)},
		{"subsession", Guide{Role: RoleInteractive, Parent: "run-parent", Capabilities: all}, noSubsession},
		{"background", Guide{Role: RoleBackground, Background: true}, noSubsession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			card := RoleCard(tc.g)
			const header = "Commands:\n"
			if tc.want == nil && strings.Contains(card, header) || tc.want != nil && !strings.HasSuffix(card, header+"- "+strings.Join(tc.want, "\n- ")) {
				t.Errorf("card features are not %q:\n%s", tc.want, card)
			}
			if strings.Contains(card, UntrustedRule) != slices.Contains(tc.want, InboxLine) {
				t.Errorf("card carries the untrusted-mail rule = %t without the inbox line agreeing:\n%s", strings.Contains(card, UntrustedRule), card)
			}
		})
	}
}

// guideTexts renders every guide text for the runs launches make.
func guideTexts(cli string) string {
	var b strings.Builder
	for _, g := range []Guide{
		{RunID: "run-self"},
		{RunID: "run-self", Role: RoleInteractive},
		{RunID: "run-self", Role: RoleInteractive, Wake: true},
		{RunID: "run-self", Role: RoleBackground, Background: true},
		{RunID: "run-self", Role: RoleInteractive, Wake: true, Parent: "run-parent", Repos: "docs at /workspace/docs"},
	} {
		g.CLI = cli
		fmt.Fprintf(&b, "=== role=%q background=%t wake=%t parent=%q\n--- brief\n%s\n--- reminder\n%s\n--- card\n%s\n", g.Role, g.Background, g.Wake, g.Parent, Brief(g), ReportReminder(g), RoleCard(g))
	}
	return b.String()
}

// Containers without the new command and callers naming no command must
// receive the same complete guidance using only the old command.
func TestOldNameTextIsUnchanged(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("testdata", "old-name.golden"))
	if err != nil {
		t.Fatal(err)
	}
	for _, cli := range []string{"", OldCLI} {
		if got := guideTexts(cli); got != string(want) {
			t.Errorf("guide texts for CLI %q differ from testdata/old-name.golden:\n%s", cli, got)
		}
	}
}

// A container with the new path is told the new name everywhere but in the
// turn-end reminder's lead, which released dashboards match, and in text
// the guide quotes.
func TestNewNameText(t *testing.T) {
	g := Guide{RunID: "run-self", Role: RoleInteractive, Parent: "run-parent", Repos: "cloudfield-internal at /workspace/cloudfield-internal", CLI: NewCLI}
	for name, text := range map[string]string{"brief": Brief(g), "guide": ReportGuide(g), "wait": WaitRule(g)} {
		if !strings.Contains(text, NewCLI) || strings.Contains(text, OldCLI) {
			t.Errorf("%s names the old command or not the new one:\n%s", name, text)
		}
	}
	card := RoleCard(g)
	if quoted := strings.ReplaceAll(card, g.Repos, ""); !strings.Contains(card, g.Repos) || strings.Contains(quoted, OldCLI) ||
		!strings.Contains(card, "`cloudfield-internal ask --to run-parent`") || !strings.Contains(card, "`cloudfield-internal skill`") {
		t.Errorf("role card does not name the new command outside the repositories it quotes:\n%s", card)
	}
	if reminder := ReportReminder(g); !strings.HasPrefix(reminder, ReportReminderLead) {
		t.Errorf("report reminder lost its lead: %s", reminder)
	}
}

// Only an executable file at the new path makes text name it.
func TestLocalCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows files carry no executable bit; the session CLI runs in linux containers only")
	}
	dir := t.TempDir()
	exe, plain := filepath.Join(dir, "exe"), filepath.Join(dir, "plain")
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plain, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{exe: NewCLI, plain: OldCLI, dir: OldCLI, filepath.Join(dir, "missing"): OldCLI} {
		if got := LocalCLI(path); got != want {
			t.Errorf("LocalCLI(%s) = %s, want %s", path, got, want)
		}
	}
}

// Mail never wakes a protected run, so it waits in its turn instead.
func TestProtectedRunWaitsInItsTurn(t *testing.T) {
	t.Setenv(coordtransport.EnhancedEnv, "1")
	t.Setenv(coordtransport.BackgroundEnv, "")
	for _, protected := range []bool{false, true} {
		g := StatusGuide(protocol.CoordStatusResult{RunID: "run-1", Capabilities: []string{protocol.MethodCoordReport}, Protected: protected})
		if card := RoleCard(g); strings.Contains(card, "- waiting:") == protected || strings.Contains(card, "never report waiting") != protected {
			t.Errorf("protected %v: card %s", protected, card)
		}
	}
}

// Only the skill's last line knows whether mail is announced to a session,
// so the card must not tell every session to poll.
func TestTheCardSendsASessionToTheSkillForHowMailArrives(t *testing.T) {
	card := RoleCard(Guide{Role: RoleInteractive, Wake: true})
	if !strings.Contains(card, "read between steps if `cloudfield-internal skill` says mail is not announced") {
		t.Errorf("the mail line does not say where to learn how mail arrives: %s", card)
	}
}
