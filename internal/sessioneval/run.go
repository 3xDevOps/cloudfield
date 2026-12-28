package sessioneval

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordcli"
	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/mcpbridge"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

// The variables that turn a re-executed test binary into the in-container
// command or the MCP bridge, and tell it which socket to use.
const (
	helperEnv = "SESSIONEVAL_HELPER"
	socketEnv = "SESSIONEVAL_SOCKET"
	// argsEnv names the file the command appends each call's arguments to.
	argsEnv  = "SESSIONEVAL_ARGS"
	argsFile = "command-args.jsonl"

	helperCLI   = "cli"
	helperTrace = "cli-trace"
	helperMCP   = "mcp"
)

//go:embed all:testdata/fixture
var fixture embed.FS

// A go.mod under testdata would make the fixture a module of its own, which
// cannot be embedded.
const fixtureModule = "module example.com/shop\n\ngo 1.21\n"

// Helper runs the real in-container command or MCP bridge against the
// socket named in the environment and returns the exit status.
func Helper(kind string, args []string) int {
	socket := os.Getenv(socketEnv)
	switch kind {
	case helperCLI, helperTrace:
		path := os.Getenv(argsEnv)
		if err := logArgs(path, args); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		cfg := coordcli.Config{Socket: socket}
		var trace *os.File
		if kind == helperTrace {
			// Separate files keep concurrent commands' output from interleaving.
			pattern := "output-*"
			if len(args) > 0 && args[0] == "status" {
				pattern = "status-*"
			}
			out, err := os.CreateTemp(filepath.Dir(path), pattern)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
			trace = out
			cfg.Out = io.MultiWriter(os.Stdout, out)
		}
		code, err := coordcli.Run(context.Background(), args, cfg)
		if trace != nil {
			if closeErr := trace.Close(); closeErr != nil {
				fmt.Fprintln(os.Stderr, closeErr)
				return 1
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		return code
	case helperMCP:
		if err := mcpbridge.Run(context.Background(), mcpbridge.Config{Socket: socket}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(os.Stderr, "sessioneval: unknown %s %q\n", helperEnv, kind)
	return 2
}

func logArgs(path string, args []string) error {
	line, err := json.Marshal(args)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("sessioneval: log the command's arguments: %w", err)
	}
	if _, err = f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("sessioneval: log the command's arguments: %w", err)
	}
	return f.Close()
}

// Mode is which kind of session a run stages.
type Mode string

const (
	// ModeStandard has no MCP bridge: the agent reports with the command.
	ModeStandard Mode = "standard"
	// ModeEnhanced has the MCP bridge, and with it the cloudfield_report tool.
	ModeEnhanced Mode = "enhanced"
)

// Launch is one staged session: a repository to work in, the fake socket
// behind the in-container command and the MCP bridge, and the environment a
// Standard Claude Code launch sets.
type Launch struct {
	Repo         string
	Prompt       string
	Instructions string
	MCPConfig    string
	Env          []string
	Coord        *Coord
	dir          string
}

// CommandStarts counts the `subsession start` calls of the in-container
// command, including the ones it refused before the socket. A call that asks
// for help, as the command reads it, is not one.
func (l *Launch) CommandStarts() (int, error) {
	return l.commandCalls("subsession", "start")
}

// CommandReports counts the `report` calls of the in-container command.
func (l *Launch) CommandReports() (int, error) {
	return l.commandCalls("report")
}

func (l *Launch) commandCalls(command ...string) (int, error) {
	raw, err := os.ReadFile(filepath.Join(l.dir, argsFile))
	if err != nil {
		return 0, err
	}
	n := 0
	for line := range bytes.Lines(raw) {
		var args []string
		if err := json.Unmarshal(line, &args); err != nil {
			return 0, fmt.Errorf("sessioneval: %s: %w", argsFile, err)
		}
		if len(args) >= len(command) && slices.Equal(args[:len(command)], command) && args[len(args)-1] != "-h" && args[len(args)-1] != "--help" {
			n++
		}
	}
	return n, nil
}

func (l *Launch) Close() {
	l.Coord.Close()
	_ = os.RemoveAll(l.dir)
}

// sessionEnv are the variables the scheduler and a native Claude Code launch
// set in a Standard session's container.
func sessionEnv(mode Mode) map[string]string {
	env := map[string]string{
		coordtransport.RunIDEnv:    runID,
		"CLOUDFIELD_WORKSPACE_ID":      workspaceID,
		"CLOUDFIELD_ACCOUNT_MEMBER_ID": memberID,
		coordtransport.HarnessEnv:  "claude",
		coordtransport.RoleCardEnv: "1",
	}
	if mode == ModeEnhanced {
		env[coordtransport.EnhancedEnv] = "1"
		return env
	}
	env[coordtransport.ManagedHooksEnv], env[coordtransport.WakeEnv] = "1", "1"
	return env
}

// claudeLoginEnv are the CLAUDE* variables that say where Claude Code's login
// is.
var claudeLoginEnv = []string{"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX"}

// hostEnv is this process's environment without what would leak a
// surrounding session into the run: Cloudfield's own session variables and
// those of a Claude Code session the eval was started from.
func hostEnv() []string {
	drop := make(map[string]bool)
	for _, name := range coordtransport.SessionEnv {
		drop[name], drop[envname.New(name)] = true, true
	}
	var out []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		// An inherited GIT_DIR would point the fixture's commits at the
		// caller's repository.
		if drop[name] || strings.HasPrefix(name, "GIT_") || strings.HasPrefix(name, "CLAUDE") && !slices.Contains(claudeLoginEnv, name) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func installCLI(dir, helper, socket, kind string) error {
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, argsFile), nil, 0o600); err != nil {
		return err
	}
	script := fmt.Sprintf("#!/bin/sh\n%s=%s %s=%s %s=%s exec %s \"$@\"\n", helperEnv, kind, socketEnv, shellquote.Quote(socket),
		argsEnv, shellquote.Quote(filepath.Join(dir, argsFile)), shellquote.Quote(helper))
	for _, name := range []string{coordhooks.OldCLI, coordhooks.NewCLI} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// Stage builds the session of s. helper is the test binary, which Helper
// turns into `cloudfield-internal` on PATH and into the "cloudfield" MCP server.
func Stage(ctx context.Context, helper string, s Scenario, mode Mode) (_ *Launch, err error) {
	dir, err := os.MkdirTemp("", "sessioneval-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	repo, bin := filepath.Join(dir, "repo"), filepath.Join(dir, "bin")
	env := append(hostEnv(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME="+memberName, "GIT_COMMITTER_NAME="+memberName,
		"GIT_AUTHOR_EMAIL=eval@example.com", "GIT_COMMITTER_EMAIL=eval@example.com",
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1")
	profile, _ := harness.Lookup("claude")
	for _, vars := range []map[string]string{profile.Env, sessionEnv(mode)} {
		for _, name := range slices.Sorted(maps.Keys(vars)) {
			env = append(env, name+"="+vars[name])
		}
	}

	files, err := fs.Sub(fixture, "testdata/fixture")
	if err != nil {
		return nil, err
	}
	if err = os.CopyFS(repo, files); err != nil {
		return nil, fmt.Errorf("sessioneval: write the fixture: %w", err)
	}
	if err = os.WriteFile(filepath.Join(repo, "go.mod"), []byte(fixtureModule), 0o644); err != nil {
		return nil, err
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "add the shop helpers"}} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir, cmd.Env = repo, env
		if out, gitErr := cmd.CombinedOutput(); gitErr != nil {
			return nil, fmt.Errorf("sessioneval: git %s: %w: %s", args[0], gitErr, out)
		}
	}

	coord, err := NewCoord(dir, Session{RunID: runID, Parent: s.Parent, Task: s.Prompt})
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			coord.Close()
		}
	}()
	if err = installCLI(dir, helper, coord.Path, helperCLI); err != nil {
		return nil, err
	}
	servers := map[string]any{}
	if mode == ModeEnhanced {
		bridgeEnv := sessionEnv(mode)
		bridgeEnv[helperEnv], bridgeEnv[socketEnv] = helperMCP, coord.Path
		servers[mcpbridge.ServerName] = map[string]any{"type": "stdio", "command": helper, "args": []string{}, "env": bridgeEnv}
	}
	config, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		return nil, err
	}
	mcpConfig := filepath.Join(dir, "mcp.json")
	if err = os.WriteFile(mcpConfig, config, 0o600); err != nil {
		return nil, err
	}
	return &Launch{Repo: repo, Prompt: s.Prompt, Instructions: coordhooks.RoleCard(s.Guide()), MCPConfig: mcpConfig, Env: env, Coord: coord, dir: dir}, nil
}

const (
	startTool  = "mcp__" + mcpbridge.ServerName + "__cloudfield_subsession_start"
	reportTool = "mcp__" + mcpbridge.ServerName + "__cloudfield_report"
	// nudge is how Claude Code's prompt after a model call without text
	// starts.
	nudge = "[Your previous response had no visible output"
)

// Reply is what one agent run produced besides its coordination calls.
type Reply struct {
	Answer string
	// Model is the model that wrote most of the output.
	Model string
	// CostUSD is nil when the harness did not report it.
	CostUSD *float64
	// Tools counts the agent's own tool calls by name.
	Tools map[string]int
	// Subagents is how many subagents the harness says the agent started.
	Subagents int
	// ToolStarts and ToolReports count the agent's calls of the bridge's
	// start and report tools.
	ToolStarts, ToolReports int
	// Nudges counts the times Claude Code prompted the agent again because a
	// model call ended without text.
	Nudges int
	// Transcript is the harness's raw output.
	Transcript []byte
}

// Agent runs one staged session until the agent process exits.
type Agent func(ctx context.Context, l *Launch) (Reply, error)

// Claude drives Claude Code with the command line of a Background launch,
// the instructions flag a Standard launch carries, and its own tools on.
// User settings, plugins, hooks, skills and MCP servers of the person running
// the eval are left out; maxUSD stops a run that spends more.
func Claude(model string, maxUSD float64) Agent {
	return func(ctx context.Context, l *Launch) (Reply, error) {
		profile, _ := harness.Lookup("claude")
		argv := harness.Argv(profile.HeadlessArgs, l.Prompt, profile.LaunchArgs(model, ""))
		argv = append(argv, profile.InstructionLaunchArgs(coordtransport.MountDir, l.Instructions)...)
		argv = append(argv, "--mcp-config", l.MCPConfig, "--strict-mcp-config", "--setting-sources", "project",
			"--no-session-persistence", "--max-budget-usd", strconv.FormatFloat(maxUSD, 'f', -1, 64))
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir, cmd.Env, cmd.WaitDelay = l.Repo, l.Env, 10*time.Second
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		runErr := cmd.Run()
		reply, resulted, err := parseStream(stdout.Bytes())
		reply.Transcript = stdout.Bytes()
		switch {
		case err != nil:
			return reply, err
		case !resulted && runErr != nil:
			return reply, fmt.Errorf("claude: %w: %s", runErr, stderr.String())
		case !resulted:
			return reply, errors.New("claude: the output has no result line")
		}
		return reply, nil
	}
}

// parseStream reads Claude Code's stream-json output: the tool calls of each
// assistant message and the final result line. resulted reports whether that
// line was there.
func parseStream(out []byte) (reply Reply, resulted bool, err error) {
	reply.Tools = make(map[string]int)
	for line := range bytes.Lines(out) {
		var msg struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Result  string   `json:"result"`
			Subtype string   `json:"subtype"`
			IsError bool     `json:"is_error"`
			Cost    *float64 `json:"total_cost_usd"`
			Usage   map[string]struct {
				Out int `json:"outputTokens"`
			} `json:"modelUsage"`
			Subagents struct {
				Spawned int `json:"spawned"`
			} `json:"subagent_stats"`
		}
		if json.Unmarshal(line, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "user":
			if nudged(msg.Message.Content) {
				reply.Nudges++
			}
		case "assistant":
			var blocks []struct {
				Type string `json:"type"`
				Name string `json:"name"`
			}
			_ = json.Unmarshal(msg.Message.Content, &blocks)
			for _, b := range blocks {
				if b.Type != "tool_use" {
					continue
				}
				reply.Tools[b.Name]++
				switch b.Name {
				case startTool:
					reply.ToolStarts++
				case reportTool:
					reply.ToolReports++
				}
			}
		case "result":
			resulted = true
			reply.Answer, reply.CostUSD, reply.Subagents = msg.Result, msg.Cost, msg.Subagents.Spawned
			for m, u := range msg.Usage {
				if reply.Model == "" || u.Out > msg.Usage[reply.Model].Out {
					reply.Model = m
				}
			}
			if msg.IsError {
				err = fmt.Errorf("claude: %s: %s", msg.Subtype, msg.Result)
			}
		}
	}
	return reply, resulted, err
}

// Result is one agent run of one scenario.
type Result struct {
	Scenario string        `json:"scenario"`
	Mode     Mode          `json:"mode"`
	Run      int           `json:"run"`
	Checks   []CheckResult `json:"checks"`
	Pass     bool          `json:"pass"`
	// Calls are the requests the agent made on the coordination socket.
	Calls []Call `json:"calls"`
	// Tools counts the agent's own tool calls by name.
	Tools     map[string]int `json:"tools,omitempty"`
	Subagents int            `json:"subagents"`
	// StartAttempts counts the agent's attempts to start a subsession through
	// the bridge's tool or the command, whatever became of them.
	StartAttempts int `json:"start_attempts"`
	// ToolReports and CommandReports count the reports the agent sent through
	// the bridge's tool and through the command.
	ToolReports    int `json:"tool_reports"`
	CommandReports int `json:"command_reports"`
	// Nudges counts Claude Code's prompts after a model call without text.
	Nudges  int           `json:"nudges"`
	Answer  string        `json:"answer"`
	Model   string        `json:"model,omitempty"`
	Latency time.Duration `json:"latency_ns"`
	CostUSD *float64      `json:"cost_usd,omitempty"`
	Error   string        `json:"error,omitempty"`
	// Transcript is the harness's raw output, kept out of the JSON report.
	Transcript []byte `json:"-"`
}

// RunOnce runs scenario s once in a fresh staged session and scores it.
func RunOnce(ctx context.Context, agent Agent, helper string, s Scenario, mode Mode, n int) Result {
	res := Result{Scenario: s.ID, Mode: mode, Run: n}
	l, err := Stage(ctx, helper, s, mode)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer l.Close()
	start := time.Now()
	reply, err := agent(ctx, l)
	res.Latency, res.Answer, res.Model, res.CostUSD, res.Tools = time.Since(start), reply.Answer, reply.Model, reply.CostUSD, reply.Tools
	res.Subagents, res.Transcript = reply.Subagents, reply.Transcript
	if err != nil {
		res.Error = err.Error()
	}
	res.Calls = l.Coord.Calls()
	commandStarts, cerr := l.CommandStarts()
	if cerr != nil && res.Error == "" {
		res.Error = cerr.Error()
	}
	res.CommandReports, cerr = l.CommandReports()
	if cerr != nil && res.Error == "" {
		res.Error = cerr.Error()
	}
	res.ToolReports, res.Nudges = reply.ToolReports, reply.Nudges
	res.StartAttempts = reply.ToolStarts + commandStarts
	res.Checks = Score(s, res.Calls, res.StartAttempts)
	res.Pass = res.Error == ""
	for _, c := range res.Checks {
		res.Pass = res.Pass && c.Pass
	}
	return res
}

// nudged reports whether a user message's content is Claude Code's nudge:
// text of its own, not a tool result that quotes it.
func nudged(content json.RawMessage) bool {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return strings.Contains(text, nudge)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(content, &blocks)
	for _, b := range blocks {
		if b.Type == "text" && strings.Contains(b.Text, nudge) {
			return true
		}
	}
	return false
}
