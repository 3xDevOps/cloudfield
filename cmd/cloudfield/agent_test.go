package main

import (
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestPrintAgents(t *testing.T) {
	found, missing := true, false
	var b strings.Builder
	err := printAgents(&b, []protocol.AgentInfo{
		{Name: "claude", Source: "shipped", Installed: true, Enhanced: "adapter", LoginFound: &missing},
		{Name: "codex", Source: "shipped", Installed: true, Enhanced: "adapter", EnhancedInstalled: true, LoginFound: &found, SavedLoginKind: "ChatGPT sign-in"},
		{Name: "myagent", Source: "member", Enhanced: "none"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "AGENT    SOURCE   INSTALLED  ENHANCED       LOGIN\n" +
		"claude   shipped  yes        not installed  not found\n" +
		"codex    shipped  yes        installed      ChatGPT sign-in\n" +
		"myagent  member   no         none           -\n"
	if b.String() != want {
		t.Fatalf("output =\n%s\nwant\n%s", b.String(), want)
	}
}

func TestPrintAgentsNamesASignedOutLoginAndTheWayBackIn(t *testing.T) {
	found := true
	var b strings.Builder
	err := printAgents(&b, []protocol.AgentInfo{
		{Name: "claude", Source: "shipped", Installed: true, Enhanced: "adapter", EnhancedInstalled: true, LoginFound: &found,
			LoginProblem: "~/.claude/.credentials.json: Claude OAuth access token is missing or invalid", LoginCommand: "claude auth login", LoginKind: "interactive"},
		{Name: "codex", Source: "shipped", Installed: true, Enhanced: "adapter", LoginFound: &found},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "AGENT   SOURCE   INSTALLED  ENHANCED       LOGIN\n" +
		"claude  shipped  yes        installed      signed out\n" +
		"codex   shipped  yes        not installed  found\n" +
		"claude is signed out: ~/.claude/.credentials.json: Claude OAuth access token is missing or invalid\n" +
		"  sign in again: a human runs in a terminal: cloudfield agent login claude\n"
	if b.String() != want {
		t.Fatalf("output =\n%s\nwant\n%s", b.String(), want)
	}
}

// loginTab stands in for a terminal tab: it records what is typed and
// answers with what a PTY sends back.
type loginTab struct {
	io.Reader
	typed strings.Builder
}

func (l *loginTab) Write(p []byte) (int, error) { return l.typed.Write(p) }

func TestFollowLoginPassesPlainLinesAndTheExitStatus(t *testing.T) {
	const command = "codex login --device-auth"
	pty := "\x1b]0;root@env: ~\x07\x1b[?2004hroot@env:~# codex login --device-auth; echo cloudfield-login-exit $?; exit\r\n\x1b[?2004l\r" +
		"\x1b[1mWelcome to Codex\x1b[0m\r\n" +
		"1. Open this link in your browser\r\n   \x1b[94mhttps://auth.openai.com/codex/device\x1b[0m\r\n" +
		"2. Enter this one-time code \x1b[90m(expires in 15 minutes)\x1b[0m\r\n   \x1b[94mABCD-EFGH\x1b[0m\r\n" +
		"⠋ Waiting\r⠙ Waiting\r\x1b[2K\x1b[1GSuccessfully logged in\r\n"
	want := "root@env:~# codex login --device-auth; echo cloudfield-login-exit $?; exit\n" +
		"Welcome to Codex\n" +
		"1. Open this link in your browser\n" +
		"   https://auth.openai.com/codex/device\n" +
		"2. Enter this one-time code (expires in 15 minutes)\n" +
		"   ABCD-EFGH\n" +
		"Successfully logged in\n" +
		"logout\n"
	typed := command + "; echo cloudfield-login-exit $?; exit\n"
	for _, tc := range []struct {
		name string
		tail string
		exit int
	}{
		{name: "new sign-in", tail: "cloudfield-login-exit 0\r\nlogout\r\n", exit: 0},
		{name: "legacy marker", tail: "cloudfield-login-exit 0\r\nlogout\r\n", exit: 0},
		{name: "failed sign-in", tail: "cloudfield-login-exit 1\r\nlogout\r\n", exit: 1},
		{name: "tab ended early", tail: "logout", exit: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tab := &loginTab{Reader: strings.NewReader(pty + tc.tail)}
			var out strings.Builder
			exit, err := followLogin(tab, command, &out)
			if err != nil {
				t.Fatal(err)
			}
			if exit != tc.exit || tab.typed.String() != typed {
				t.Fatalf("exit %d, typed %q; want %d, %q", exit, tab.typed.String(), tc.exit, typed)
			}
			if out.String() != want {
				t.Fatalf("output =\n%s\nwant\n%s", out.String(), want)
			}
		})
	}
}

func TestPrintAgentsEmpty(t *testing.T) {
	var b strings.Builder
	if err := printAgents(&b, nil); err != nil {
		t.Fatal(err)
	}
	if b.String() != "no agents\n" {
		t.Fatalf("output = %q, want a no-agents notice", b.String())
	}
}

// At the tab limit, an install from a terminal asks the server for a new
// tab of its own, never the main tab, and stops with the server's error and
// the command that retries it.
func TestInstallInOwnTabAtTheTabLimit(t *testing.T) {
	var asked []protocol.TerminalRequest
	var mu sync.Mutex
	fakeLinkedTerminal(t, nil, func(req protocol.TerminalRequest) protocol.TerminalResponse {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, req)
		return protocol.TerminalResponse{Code: protocol.CodeInvalidState, Error: "terminal: at most 6 tabs"}
	})
	codex := protocol.AgentInfo{Name: "codex", InstallScript: "npm install codex", EnhancedInstallScript: "npm install codex && npm install codex-acp"}
	var out strings.Builder
	err := installInOwnTab(&out, codex, true)
	want := "at most 6 terminal tabs are open; close one and try again\nthe install runs in a terminal tab of its own, never in one already open. " +
		named("Close a tab other than main that you no longer need: cloudfield terminal status lists them; in cloudfield terminal --tab <name>, quit the program it runs, and if you are still in that tab, type exit at its shell prompt. Exiting main stops every tab. ") +
		named("Then run cloudfield agent add codex --enhanced again")
	if err == nil || err.Error() != want || out.Len() != 0 {
		t.Fatalf("installInOwnTab at the tab limit = %v, printed %q; want\n%s", err, out.String(), want)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 1 || !regexp.MustCompile(`^install-codex-[a-z0-9]{6}$`).MatchString(asked[0].Tab) {
		t.Fatalf("terminal requests = %+v; want one for a new tab install-codex-<six letters or digits>", asked)
	}
}

func TestAgentInstallScriptPrefersTheEnhancedOne(t *testing.T) {
	for _, tc := range []struct {
		name     string
		script   string
		enhanced string
		want     string
	}{
		{name: "claude", script: "curl https://example.test/install | sh", want: "curl https://example.test/install | sh"},
		{name: "codex", script: "npm install codex", enhanced: "npm install codex && npm install codex-acp", want: "npm install codex && npm install codex-acp"},
		{name: "omp", script: "curl https://example.test/omp | sh", want: "curl https://example.test/omp | sh"},
		{name: "myagent", want: "install myagent into ~/.local/bin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := protocol.AgentInfo{Name: tc.name, InstallScript: tc.script, EnhancedInstallScript: tc.enhanced}
			if got := agentInstallScript(agent, true); got != tc.want {
				t.Fatalf("agentInstallScript = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestEnhancedHint(t *testing.T) {
	want := "Enhanced is recommended: " + cli.SelfCommand() + " agent add claude --enhanced"
	if got := enhancedHint(protocol.AgentInfo{Name: "claude", EnhancedDefault: true}, false); got != want {
		t.Errorf("hint after agent add claude = %q, want %q", got, want)
	}
	for name, got := range map[string]string{
		"with --enhanced":             enhancedHint(protocol.AgentInfo{Name: "claude", EnhancedDefault: true}, true),
		"with the adapter installed":  enhancedHint(protocol.AgentInfo{Name: "claude", EnhancedDefault: true, EnhancedInstalled: true}, false),
		"for an overridden claude":    enhancedHint(protocol.AgentInfo{Name: "claude"}, false),
		"for an agent besides Claude": enhancedHint(protocol.AgentInfo{Name: "codex", EnhancedDefault: true}, false),
	} {
		if got != "" {
			t.Errorf("hint %s = %q, want none", name, got)
		}
	}
}

func TestResolveAgentArgs(t *testing.T) {
	tests := []struct {
		name           string
		agent          string
		standardFlag   string
		backgroundFlag string
		shipped        bool
		input          string
		wantStandard   []string
		wantBackground []string
	}{
		{
			name:    "shipped name sends no proposal even with input available",
			agent:   "claude",
			shipped: true,
			input:   "ignored\nignored\n",
		},
		{
			name:           "flags win without prompting",
			agent:          "myagent",
			standardFlag:   "myagent --interactive {task}",
			backgroundFlag: "myagent run -p {task}",
			wantStandard:   []string{"myagent", "--interactive", "{task}"},
			wantBackground: []string{"myagent", "run", "-p", "{task}"},
		},
		{
			name:           "empty prompt input accepts defaults",
			agent:          "myagent",
			input:          "\n\n",
			wantStandard:   []string{"myagent", "{task}"},
			wantBackground: []string{"myagent", "-p", "{task}"},
		},
		{
			name:           "prompt input overrides defaults",
			agent:          "myagent",
			input:          "myagent go {task}\nmyagent quiet {task}\n",
			wantStandard:   []string{"myagent", "go", "{task}"},
			wantBackground: []string{"myagent", "quiet", "{task}"},
		},
		{
			name:           "only the missing flag is prompted",
			agent:          "myagent",
			standardFlag:   "myagent std {task}",
			input:          "myagent bg {task}\n",
			wantStandard:   []string{"myagent", "std", "{task}"},
			wantBackground: []string{"myagent", "bg", "{task}"},
		},
		{
			name:           "background default follows the standard command",
			agent:          "mycursor",
			standardFlag:   "agent {task}",
			wantStandard:   []string{"agent", "{task}"},
			wantBackground: []string{"agent", "-p", "{task}"},
		},
		{
			name:           "nil reader takes defaults without prompting",
			agent:          "myagent",
			wantStandard:   []string{"myagent", "{task}"},
			wantBackground: []string{"myagent", "-p", "{task}"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var in io.Reader
			if tt.input != "" {
				in = strings.NewReader(tt.input)
			}
			standard, background, err := resolveAgentArgs(tt.agent, tt.standardFlag, tt.backgroundFlag, tt.shipped, in)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(standard, tt.wantStandard) {
				t.Errorf("standard = %v, want %v", standard, tt.wantStandard)
			}
			if !reflect.DeepEqual(background, tt.wantBackground) {
				t.Errorf("background = %v, want %v", background, tt.wantBackground)
			}
		})
	}
	if _, _, err := resolveAgentArgs("myagent", "   ", "", false, nil); err == nil || err.Error() != "--standard is blank" {
		t.Fatalf("blank --standard error = %v, want --standard is blank", err)
	}
}

func TestParseAgentAdd(t *testing.T) {
	opts, err := parseAgentAdd([]string{"myagent", "--standard", "myagent {task}"})
	if err != nil {
		t.Fatal(err)
	}
	if opts.name != "myagent" || opts.standard != "myagent {task}" || opts.background != "" {
		t.Fatalf("opts = %+v", opts)
	}
	if _, err := parseAgentAdd(nil); err == nil || !strings.Contains(err.Error(), named("usage: cloudfield agent add")) {
		t.Fatalf("missing name error = %v, want usage", err)
	}
	if _, err := parseAgentAdd([]string{"myagent", "--workspace", "ws"}); err == nil {
		t.Fatal("removed --workspace flag was accepted")
	}
}

func TestAgentRemoveUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"remove"}, {"remove", "a", "b"}} {
		if err := runAgent(args); err == nil || !strings.Contains(err.Error(), named("usage: cloudfield agent ")) {
			t.Fatalf("runAgent(%v) error = %v, want usage", args, err)
		}
	}
}

func TestParseAgentAddLoginUnderLocalHome(t *testing.T) {
	t.Setenv("HOME", "/home/alice")
	t.Setenv("USERPROFILE", "/home/alice")
	opts, err := parseAgentAdd([]string{"mycursor", "--login", "/home/alice/.cursor/auth.json", "--login", "~/.config/x.json"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"~/.cursor/auth.json", "~/.config/x.json"}; !slices.Equal(opts.login, want) {
		t.Fatalf("login = %v, want %v: a shell-expanded local home goes back to ~/", opts.login, want)
	}
}

func TestAgentModelsPrintsTheListAndTheError(t *testing.T) {
	result := protocol.AgentModelsResult{
		Models: []protocol.AgentModel{
			{ID: "fable", Name: "Fable 5.2", Description: "For your toughest challenges"},
			{ID: "claude-fable-5-1", Name: "Fable 5.1"},
		},
		DefaultLabel: "Fable 5.2", Source: protocol.ModelSourceAgent, FetchedAt: "2026-11-10T07:06:00Z",
		Error: "claude models: run in the environment terminal: context deadline exceeded",
	}
	var out, errOut strings.Builder
	if err := printModels(&out, &errOut, "claude", result); err != nil {
		t.Fatal(err)
	}
	want := "claude models (agent, listed 2026-11-10T07:06:00Z)\n" +
		"without --model: Fable 5.2\n" +
		"MODEL             NAME       DESCRIPTION\n" +
		"fable             Fable 5.2  For your toughest challenges\n" +
		"claude-fable-5-1  Fable 5.1  \n"
	if out.String() != want {
		t.Fatalf("output =\n%q\nwant\n%q", out.String(), want)
	}
	if errOut.String() != "could not list claude's models: claude models: run in the environment terminal: context deadline exceeded\n" {
		t.Fatalf("stderr = %q", errOut.String())
	}

	out.Reset()
	if err := printModels(&out, io.Discard, "claude", protocol.AgentModelsResult{Source: protocol.ModelSourceNone, Error: "x"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "claude listed no models; --model passes any id to it as is\n" {
		t.Fatalf("no models = %q", out.String())
	}
}

func TestAgentModelsUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"--refresh"}, {"claude", "extra"}} {
		if err := agentModels(args); err == nil || !strings.Contains(err.Error(), named("usage: cloudfield agent models")) {
			t.Fatalf("agentModels(%q) = %v, want the usage", args, err)
		}
	}
}
