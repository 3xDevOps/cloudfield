package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
	"golang.org/x/term"
)

func init() {
	register(command{
		name:  "agent",
		short: "manage agents: add, list, models, login, logins, remove",
		usage: "cloudfield agent list [--json]\n" +
			"cloudfield agent models <name> [--account <member-id>] [--refresh] [--json]\n" +
			"cloudfield agent login <name> [--console] [--as <login>]\n" +
			"cloudfield agent login codex [--with-api-key [--replace]]\ncloudfield agent login codex --as <login> [--with-api-key] [--replace]\n" +
			"  Use a ChatGPT device code by default. For API billing, enter the key at the hidden prompt or pipe it on stdin.\n" +
			"  " + codexExecBilling + "\n" +
			"  Sharing your account later can expose a default key. Named logins are private.\n" +
			"  Choose one with cloudfield session --agent codex --login <login> on Docker at Default or Root.\n" +
			"  A named ChatGPT login allows one session at a time. Free its sandbox or choose another login.\n" +
			"cloudfield agent login <name> --attach <login-id>\n" +
			"cloudfield agent logins [<agent>] [--json]\n" +
			"cloudfield agent logins rename <login> <new-name>\n" +
			"cloudfield agent logins remove <login> [--agent codex] [--yes]\n" +
			"cloudfield agent logins order <login> [<login> ...]\n" +
			"cloudfield agent logins auto <login> on|off\n" +
			"cloudfield agent logins share <login> on|off\n" +
			"cloudfield agent logins credits <login> on|off\n" +
			"cloudfield agent logins limit <login> <percent>\n" +
			"cloudfield agent add <name> [--enhanced] [--standard <argv>] [--background <argv>] [--acp <argv>] [--acp-mode <id>] [--login <path>]\n" +
			"cloudfield agent remove <name>",
		example: "cloudfield agent list --json\n" +
			"cloudfield agent models claude --refresh\n" +
			"cloudfield agent login codex\n" +
			"cloudfield agent login codex --with-api-key\n" +
			"cloudfield agent login claude\n" +
			"cloudfield agent login claude --as work\n" +
			"cloudfield agent login claude --console\n" +
			"cloudfield agent logins\n" +
			"cloudfield agent logins order work default\n" +
			"cloudfield agent add codex --enhanced\n" +
			"cloudfield agent remove codex",
		guides: map[string]string{
			"agent login":  "docs/agents.md#sign-in-from-the-dashboard",
			"agent logins": "docs/agents.md#several-logins",
		},
		run: runAgent,
	})
}

func runAgent(args []string) error {
	if len(args) < 1 {
		return errors.New(named("usage: cloudfield agent <add|list|models|login|logins|remove>"))
	}
	switch args[0] {
	case "add":
		return agentAdd(args[1:])
	case "list":
		return agentList(args[1:])
	case "models":
		return agentModels(args[1:])
	case "login":
		return serverWords(agentLogin(args[1:]))
	case "logins":
		return serverWords(agentLogins(args[1:]))
	case "remove":
		return agentRemove(args[1:])
	default:
		return fmt.Errorf("unknown agent command %q", args[0])
	}
}

// serverWords prints a server's refusal in err as its message alone, without
// the "rpc error <code>: " in front; err stays in the chain for the exit
// status.
func serverWords(err error) error {
	var refusal *protocol.Error
	if !errors.As(err, &refusal) {
		return err
	}
	return &reworded{err: err, text: strings.Replace(err.Error(), refusal.Error(), refusal.Message, 1)}
}

type reworded struct {
	err  error
	text string
}

func (e *reworded) Error() string { return e.text }
func (e *reworded) Unwrap() error { return e.err }

func agentRemove(args []string) error {
	if len(args) != 1 || args[0] == "" {
		return errors.New(named("usage: cloudfield agent remove <name>"))
	}
	return withControl(func(c *protocol.Client) error {
		var result protocol.AgentRemoveResult
		if err := c.Call(protocol.MethodAgentRemove, protocol.AgentRemoveParams{Name: args[0]}, &result); err != nil {
			return err
		}
		if len(result.Removed) == 0 {
			_, err := fmt.Fprintf(os.Stdout, "removed agent %s\n", args[0])
			return err
		}
		for _, path := range result.Removed {
			if _, err := fmt.Fprintf(os.Stdout, "removed %s\n", path); err != nil {
				return err
			}
		}
		return nil
	})
}

func agentList(args []string) error {
	jsonOut := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !jsonOut {
		return errors.New(named("usage: cloudfield agent list [--json]"))
	}
	return withControl(func(c *protocol.Client) error {
		var list protocol.AgentListResult
		if err := c.Call(protocol.MethodAgentList, struct{}{}, &list); err != nil {
			return err
		}
		if jsonOut {
			if list.Agents == nil {
				list.Agents = []protocol.AgentInfo{}
			}
			return json.NewEncoder(os.Stdout).Encode(list.Agents)
		}
		return printAgents(os.Stdout, list.Agents)
	})
}

// printAgents labels the login column for what agent.list checks: a login
// in the home, not whether the vendor accepts it. A login the server
// knows cannot sign the agent in is listed under the table with the way
// back in.
func printAgents(w io.Writer, agents []protocol.AgentInfo) error {
	if len(agents) == 0 {
		_, err := fmt.Fprintln(w, "no agents")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "AGENT\tSOURCE\tINSTALLED\tENHANCED\tLOGIN")
	for _, a := range agents {
		installed, enhanced, login := "no", "none", "-"
		if a.Installed {
			installed = "yes"
		}
		if a.Enhanced != "none" {
			enhanced = "not installed"
			if a.EnhancedInstalled {
				enhanced = "installed"
			}
		}
		if a.LoginFound != nil {
			login = "not found"
			if *a.LoginFound {
				login = "found"
				if a.SavedLoginKind == "API key" || a.SavedLoginKind == "ChatGPT sign-in" {
					login = a.SavedLoginKind
				}
			}
		}
		if a.LoginProblem != "" {
			login = "signed out"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", a.Name, a.Source, installed, enhanced, login)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, a := range agents {
		if a.LoginProblem != "" {
			if _, err := fmt.Fprintf(w, "%s is signed out: %s\n  sign in again: %s\n", a.Name, a.LoginProblem, signInStep(a)); err != nil {
				return err
			}
		}
	}
	return nil
}

func agentModels(args []string) error {
	const usage = "usage: cloudfield agent models <name> [--account <member-id>] [--refresh] [--json]"
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New(named(usage))
	}
	params := protocol.AgentModelsParams{Name: args[0]}
	fs := newFlagSet("agent models")
	fs.StringVar(&params.AccountMemberID, "account", "", "member ID whose shared agent account to list (default: your own)")
	fs.BoolVar(&params.Refresh, "refresh", false, "ask the agent again instead of the list the server cached")
	jsonOut := fs.Bool("json", false, "print the server's answer as JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(named(usage))
	}
	return withControl(func(c *protocol.Client) error {
		var result protocol.AgentModelsResult
		if err := c.Call(protocol.MethodAgentModels, params, &result); err != nil {
			return err
		}
		if *jsonOut {
			return json.NewEncoder(os.Stdout).Encode(result)
		}
		return printModels(os.Stdout, os.Stderr, params.Name, result)
	})
}

// printModels prints the ids a launch takes as --model, and the failed
// discovery's error on errw, also when an older list is shown.
func printModels(w, errw io.Writer, name string, result protocol.AgentModelsResult) error {
	if result.Error != "" {
		if _, err := fmt.Fprintf(errw, "could not list %s's models: %s\n", name, result.Error); err != nil {
			return err
		}
	}
	if len(result.Models) == 0 {
		_, err := fmt.Fprintf(w, "%s listed no models; --model passes any id to it as is\n", name)
		return err
	}
	source := result.Source
	if result.FetchedAt != "" {
		source += ", listed " + result.FetchedAt
	}
	if _, err := fmt.Fprintf(w, "%s models (%s)\n", name, source); err != nil {
		return err
	}
	if result.DefaultLabel != "" {
		if _, err := fmt.Fprintf(w, "without --model: %s\n", result.DefaultLabel); err != nil {
			return err
		}
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "MODEL\tNAME\tDESCRIPTION")
	for _, m := range result.Models {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", m.ID, m.Name, m.Description)
	}
	return tw.Flush()
}

func lookupAgent(c *protocol.Client, name string) (protocol.AgentInfo, bool, error) {
	var list protocol.AgentListResult
	if err := c.Call(protocol.MethodAgentList, struct{}{}, &list); err != nil {
		return protocol.AgentInfo{}, false, err
	}
	for _, agent := range list.Agents {
		if agent.Name == name {
			return agent, true, nil
		}
	}
	return protocol.AgentInfo{}, false, nil
}

type agentAddOptions struct {
	name       string
	standard   string
	background string
	acp        string
	acpMode    string
	login      stringList
	enhanced   bool
}

func parseAgentAdd(args []string) (agentAddOptions, error) {
	fs := newFlagSet("agent add")
	standard := fs.String("standard", "", "Standard mode command template")
	background := fs.String("background", "", "Background mode command template")
	acp := fs.String("acp", "", "Agent Client Protocol server command")
	acpMode := fs.String("acp-mode", "", "ACP mode an Enhanced session starts in")
	var login stringList
	fs.Var(&login, "login", "file whose presence shows the agent is logged in, such as ~/.cursor/auth.json (repeatable)")
	enhanced := fs.Bool("enhanced", false, "also install the shipped agent's enhanced-mode adapter")
	const usage = "usage: cloudfield agent add <name> [--enhanced] [--standard <argv>] [--background <argv>] [--acp <argv>] [--acp-mode <id>] [--login <path>]"
	name, err := parseLeadingArg(fs, args)
	if err != nil {
		return agentAddOptions{}, fmt.Errorf("%w\n%s", err, named(usage))
	}
	if name == "" {
		return agentAddOptions{}, errors.New(named(usage))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for i, path := range login {
			// The caller's shell expands ~ to its own home, which no run has.
			if rest, ok := strings.CutPrefix(path, home+"/"); ok {
				login[i] = "~/" + rest
			}
		}
	}
	return agentAddOptions{name: name, standard: *standard, background: *background, acp: *acp, acpMode: *acpMode, login: login, enhanced: *enhanced}, nil
}

// resolveAgentArgs turns flag values into argv templates. Shipped names send
// no proposal; the server already knows their argv. For custom names a missing
// flag prompts on promptInput with the default shown, and a nil promptInput
// (no terminal) takes the default silently.
func resolveAgentArgs(name, standardFlag, backgroundFlag string, shipped bool, promptInput io.Reader) (standard, background []string, err error) {
	if shipped {
		return nil, nil, nil
	}
	var lines *bufio.Reader
	if promptInput != nil {
		lines = bufio.NewReader(promptInput)
	}
	resolve := func(flagValue, label, def string) ([]string, error) {
		if flagValue != "" {
			fields := strings.Fields(flagValue)
			if len(fields) == 0 {
				return nil, fmt.Errorf("--%s is blank", strings.ToLower(label))
			}
			return fields, nil
		}
		if lines != nil {
			fmt.Fprintf(os.Stderr, "%s command [%s]: ", label, def)
			line, readErr := lines.ReadString('\n')
			if readErr != nil && readErr != io.EOF {
				return nil, readErr
			}
			if line = strings.TrimSpace(line); line != "" {
				return strings.Fields(line), nil
			}
		}
		return strings.Fields(def), nil
	}
	if standard, err = resolve(standardFlag, "Standard", name+" {task}"); err != nil {
		return nil, nil, err
	}
	if background, err = resolve(backgroundFlag, "Background", standard[0]+" -p {task}"); err != nil {
		return nil, nil, err
	}
	return standard, background, nil
}

func agentAdd(args []string) error {
	opts, err := parseAgentAdd(args)
	if err != nil {
		return err
	}
	var selected protocol.AgentInfo
	found := false
	if listErr := withControl(func(c *protocol.Client) error {
		var lookupErr error
		selected, found, lookupErr = lookupAgent(c, opts.name)
		return lookupErr
	}); listErr != nil {
		return listErr
	}
	interactive := term.IsTerminal(int(os.Stdin.Fd()))
	if found && selected.Source == "shipped" {
		if opts.acp != "" {
			return fmt.Errorf("agent %s is shipped; its ACP server is fixed, so --acp applies only to your own agent", opts.name)
		}
		if opts.enhanced && selected.Enhanced == "none" {
			return fmt.Errorf("agent %s has no enhanced mode", opts.name)
		}
		if interactive {
			err = installInOwnTab(os.Stdout, selected, opts.enhanced)
		} else {
			err = installShippedAgent(os.Stdout, selected, opts.enhanced)
		}
		if err != nil {
			return err
		}
		if selected.Name == "codex" {
			if _, err = fmt.Fprintln(os.Stdout, codexHookNote); err != nil {
				return err
			}
		}
		if !interactive {
			_, err = fmt.Fprintf(os.Stdout, named("sign in with: cloudfield agent login %s\n"), selected.Name)
		}
		if hint := loginHint(selected); err == nil && hint != "" {
			_, err = fmt.Fprintln(os.Stderr, hint)
		}
		if hint := enhancedHint(selected, opts.enhanced); err == nil && hint != "" {
			_, err = fmt.Fprintln(os.Stderr, hint)
		}
		return err
	}
	if opts.enhanced {
		return fmt.Errorf("--enhanced installs a shipped agent's adapter; name your agent's ACP server command with --acp")
	}
	var promptInput io.Reader
	if interactive {
		promptInput = os.Stdin
	}
	standardArgs, backgroundArgs, err := resolveAgentArgs(opts.name, opts.standard, opts.background, false, promptInput)
	if err != nil {
		return err
	}
	return withControl(func(c *protocol.Client) error {
		var result protocol.AgentRegisterResult
		if err := c.Call(protocol.MethodAgentRegister, protocol.AgentRegisterParams{
			Definition: protocol.AgentDefinition{
				Name:            opts.name,
				Executable:      standardArgs[0],
				TUIArgs:         standardArgs,
				HeadlessArgs:    backgroundArgs,
				ACPArgs:         strings.Fields(opts.acp),
				ACPMode:         opts.acpMode,
				CredentialPaths: opts.login,
			},
		}, &result); err != nil {
			return err
		}
		_, err := fmt.Fprintf(os.Stdout, "agent %s registered\n", opts.name)
		return err
	})
}

// enhancedHint points an install of Claude Code alone to its Enhanced adapter.
func enhancedHint(agent protocol.AgentInfo, enhanced bool) string {
	if agent.Name != "claude" || !agent.EnhancedDefault || enhanced || agent.EnhancedInstalled {
		return ""
	}
	return named("Enhanced is recommended: cloudfield agent add claude --enhanced")
}

const codexHookNote = `Trust Cloudfield's hooks once. Standard Codex sessions load Cloudfield's inbox hooks.
Codex runs a hook only after you trust it, so your first Standard session opens "Hooks need
review": choose "Trust all and continue". Codex remembers this in ~/.codex/config.toml for
every workspace and asks again only if Cloudfield's hooks change. If a subsession is your first
Standard Codex session, open its terminal to answer. If the list shows hooks you don't
recognize, choose "Review hooks" instead.`

func installShippedAgent(w io.Writer, agent protocol.AgentInfo, enhanced bool) error {
	var result protocol.AgentInstallResult
	if err := withControl(func(c *protocol.Client) error {
		return c.Call(protocol.MethodAgentInstall, protocol.AgentInstallParams{Name: agent.Name, Enhanced: enhanced}, &result)
	}); err != nil {
		return err
	}
	if tail := strings.TrimRight(result.LogTail, "\n"); tail != "" {
		if _, err := fmt.Fprintln(w, tail); err != nil {
			return err
		}
	}
	switch {
	case result.Error != "":
		return fmt.Errorf("agent %s: %s; its output is above", agent.Name, result.Error)
	case !result.Installed:
		return fmt.Errorf("agent %s: the install command succeeded, but ~/.local/bin/%s is missing; its output is above", agent.Name, agent.Executable)
	case enhanced && !result.EnhancedInstalled:
		return fmt.Errorf("agent %s: installed, but its Enhanced adapter is missing from ~/.local/bin; its output is above", agent.Name)
	case enhanced:
		_, err := fmt.Fprintf(w, "installed %s and its Enhanced adapter\n", agent.Name)
		return err
	}
	_, err := fmt.Fprintf(w, "installed %s\n", agent.Name)
	return err
}

// installInOwnTab runs the install script in a terminal tab of its own and
// attaches this terminal to it until the tab closes. sh -c runs it as the
// server's agent.install does. Only a successful install exits the tab: the
// server reports every closed tab as exit status 0, so a failed one stays at
// its shell with the error on screen.
func installInOwnTab(out io.Writer, agent protocol.AgentInfo, enhanced bool) error {
	script := agentInstallScript(agent, enhanced)
	again := cli.SelfCommand() + " agent add " + shellquote.Quote(agent.Name)
	if enhanced {
		again += " --enhanced"
	}
	return runInOwnTab(out, newAgentTab("install", agent.Name), "install", script, "sh -c "+shellquote.Quote(script)+" && exit",
		". The tab closes when the install succeeds; if it fails, the tab stays open at its shell with the error, and exit closes it", again)
}

func agentInstallScript(agent protocol.AgentInfo, enhanced bool) string {
	switch {
	case enhanced && agent.EnhancedInstallScript != "":
		return agent.EnhancedInstallScript
	case agent.InstallScript != "":
		return agent.InstallScript
	}
	return fmt.Sprintf("install %s into ~/.local/bin", agent.Name)
}
