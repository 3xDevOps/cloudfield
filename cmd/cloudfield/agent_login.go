package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
	"golang.org/x/term"
)

const loginExitMark = "cloudfield-login-exit"

// followLogin writes and reads the marker itself; the old spelling is still
// accepted only because the rename plan keeps every old name working.
var loginExitLine = regexp.MustCompile(`^(?:` + loginExitMark + `|cloudfield-login-exit) ([0-9]+)$`)

func agentLogin(args []string) error {
	const usage = "usage: cloudfield agent login <name> [--console] [--as <login>]\n       cloudfield agent login codex --with-api-key [--replace]\n       cloudfield agent login codex --as <login> [--with-api-key] [--replace]\n       cloudfield agent login <name> --attach <login-id>"
	fs := newFlagSet("agent login")
	apiKey := fs.Bool("with-api-key", false, "save an OpenAI API key for API billing. Enter it at the hidden prompt or pipe it on stdin, never as an argument. "+codexExecBilling)
	replace := fs.Bool("replace", false, "replace the named Codex login, or the default with --with-api-key")
	console := fs.Bool("console", false, "sign in with an Anthropic Console account (API usage billing) instead of a Claude subscription (Claude Code only)")
	as := fs.String("as", "", "add another login of the agent under this name instead of signing in its default login (Claude Code or Codex; cloudfield agent logins <agent> lists them)")
	attach := fs.String("attach", "", "return to the sign-in of a login --as started and did not finish, by the login id it printed")
	name, err := parseLeadingArg(fs, args)
	for _, arg := range args {
		// flag errors echo the value of a malformed boolean flag.
		flagName := strings.TrimLeft(arg, "-")
		if strings.HasPrefix(flagName, "with-api-key=") || err != nil && flagName == "with-api-key" {
			return errors.New(named("--with-api-key reads only from stdin. Never put a key on the command line.\n" + usage))
		}
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, named(usage))
	}
	if name == "" || name[0] == '-' || slices.Contains(args, "--") {
		return errors.New(named(usage))
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	adding, attaching := given["as"], given["attach"]
	switch {
	case adding && name == "codex" && domain.ValidateLoginName(*as) != nil:
		return domain.ValidateLoginName(*as)
	case name == "codex" && adding && given["console"]:
		return errors.New("--console is for Claude Code only")
	case given["replace"] && !*apiKey && (!adding || name != "codex"):
		return errors.New("--replace requires --with-api-key")
	case *apiKey && (name != "codex" || attaching || given["console"]):
		return errors.New(named("--with-api-key needs Codex without --console or --attach. Run cloudfield agent login codex --with-api-key"))
	case *apiKey:
		return withControl(func(c *protocol.Client) error {
			return loginCodexKey(c, stdin, os.Stdout, *replace, *as)
		})
	case adding && attaching:
		return errors.New("--as starts a sign-in and --attach returns to one; give one of them")
	case adding && *as == "":
		return errors.New("--as needs a name: " + cli.SelfCommand() + " agent login " + shellquote.Quote(name) + " --as <name>")
	case attaching && *attach == "":
		return errors.New("--attach needs the login id " + cli.SelfCommand() + " agent login " + shellquote.Quote(name) + " --as printed")
	case attaching && *console:
		return errors.New("--attach returns to a sign-in that already runs the command it started with; leave out --console")
	case (adding || attaching) && name != addedLoginsAgent && name != "codex":
		return fmt.Errorf(named("only Claude Code and Codex keep added logins, so %s has none; cloudfield agent login %s signs in its one login"), name, shellquote.Quote(name))
	}
	added := ""
	switch {
	case adding:
		added = "--as"
	case attaching:
		added = "--attach"
	}
	var agent protocol.AgentInfo
	found := false
	if err := withControl(func(c *protocol.Client) error {
		var err error
		agent, found, err = loginAgent(c, name, added)
		if err != nil || !found || added != "" {
			return err
		}
		return checkDefaultSignIn(c, agent)
	}); err != nil {
		return err
	}
	switch {
	case !found:
		return fmt.Errorf(named("no agent %q; cloudfield agent list shows yours"), name)
	case added == "" && agent.SignInRefused != "":
		return errors.New(agent.SignInRefused)
	case agent.LoginCommand == "":
		return fmt.Errorf(named("agent %s has no sign-in command Cloudfield knows; run its own login in cloudfield terminal"), agent.Name)
	case !agent.Installed:
		return fmt.Errorf(named("agent %s is not installed in your environment; run cloudfield agent add %s first"), agent.Name, agent.Name)
	case *console && agent.ConsoleLoginCommand == "":
		return fmt.Errorf("--console: the server lists no Anthropic Console sign-in for %s (agent.list gives no console_login_command): only Claude Code has one, and a server older than this CLI lists none; an admin updates it with cloudfield server update", agent.Name)
	}
	if added == "" && agent.Name == "codex" && agent.LoginFound != nil && *agent.LoginFound {
		fmt.Fprintln(os.Stderr, "Completing device sign-in replaces your saved Codex login across all workspaces.")
	}
	if hint := loginHint(agent); hint != "" && added == "" && agent.Name != "claude" && (term.IsTerminal(int(os.Stdin.Fd())) || agent.LoginKind == "device") {
		fmt.Fprintln(os.Stderr, hint)
	}
	command := loginCommand(agent, *console)
	flags := ""
	if *replace {
		flags = " --replace"
	}
	if *console {
		flags = " --console"
	}
	if adding || attaching {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			if agent.Name == "codex" {
				retry := signInCommand("cloudfield", agent.Name, "--as", *as) + flags
				if attaching {
					retry = attachCommand("cloudfield", agent.Name, *attach)
				}
				return fmt.Errorf("to see the Codex device code, run this command in a terminal\n  %s", retry)
			}
			if attaching {
				return fmt.Errorf("the sign-in of login %s needs typed input, so it needs a terminal. The human runs this in their own terminal:\n  %s", *attach, attachCommand("cloudfield", agent.Name, *attach))
			}
			return fmt.Errorf("%s signs in with %s, which needs typed input, so it needs a terminal. The human runs this in their own terminal:\n  %s", agent.Name, command, signInCommand("cloudfield", agent.Name, "--as", *as)+flags)
		}
		if attaching {
			return attachLogin(os.Stdout, agent, *attach)
		}
		if name == "codex" {
			return addLogin(os.Stdout, agent, *as, false, *replace)
		}
		return signInOnTerminal(os.Stdout, agent, *as, *console)
	}
	if agent.SignInSandbox {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			if agent.Name == "codex" {
				return errors.New("to see the Codex device code, run this command in a terminal\n  cloudfield agent login codex")
			}
			return fmt.Errorf("%s signs in with %s in a sandbox of its own, which needs a terminal. The human runs this in their own terminal:\n  cloudfield agent login %s%s", agent.Name, command, shellquote.Quote(agent.Name), flags)
		}
		return signInDefault(os.Stdout, agent, *console)
	}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		return signInOnTerminal(os.Stdout, agent, "", *console)
	}
	if agent.LoginKind != "device" {
		return fmt.Errorf("%s signs in with %s, which needs typed input, so it needs a terminal. The human runs this in their own terminal:\n"+
			"  cloudfield agent login %s%s\n"+
			"%s", agent.Name, command, agent.Name, flags, loginHint(agent))
	}
	return deviceLogin(os.Stdout, agent)
}

// loginCommand is the sign-in command of agent: its Anthropic Console one
// when console is set.
func loginCommand(agent protocol.AgentInfo, console bool) string {
	if console {
		return agent.ConsoleLoginCommand
	}
	return agent.LoginCommand
}

// signInOnTerminal runs a sign-in on this terminal: of a new login named as,
// or of the default login when as is empty, with the Anthropic Console
// sign-in when console is set.
func signInOnTerminal(out io.Writer, agent protocol.AgentInfo, as string, console bool) error {
	if err := subscriptionNote(out, agent, console); err != nil {
		return err
	}
	if as != "" {
		return addLogin(out, agent, as, console, false)
	}
	again := cli.SelfCommand() + " agent login " + shellquote.Quote(agent.Name)
	if console {
		again += " --console"
	}
	command := loginCommand(agent, console)
	// exec makes the sign-in the tab's own process, so the tab closes when it
	// ends, Ctrl-C included; env runs a command that starts with VAR=value.
	return runInOwnTab(out, newAgentTab("login", agent.Name), "sign-in", command, "exec env "+command, ", and the tab closes when it ends", again)
}

// signInDefault signs in the default login of agent in a sandbox of its
// own, as a server with scoped sessions (agent.list's sign_in_sandbox)
// has it: no terminal there holds a login.
func signInDefault(out io.Writer, agent protocol.AgentInfo, console bool) error {
	return withSignIn(agent.Name, func(cfg cli.Config, conn *cli.Conn, c *protocol.Client) error {
		var added protocol.AgentLoginAddResult
		if err := c.Call(protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: agent.Name, Replace: string(domain.DefaultLogin), Console: console}, &added); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(out, "signing in the default login of %s: %s runs in a sandbox of its own; follow its prompts\n"+
			"if this terminal goes before the sign-in ends, return to it with: %s\n",
			agent.Name, agent.LoginCommand, attachCommand(cli.SelfCommand(), agent.Name, added.LoginID)); err != nil {
			return err
		}
		return signIn(out, cfg, conn, c, agent.Name, added.LoginID)
	})
}

// tabLimitRefusal is the server's scheduler.ErrTerminalTabLimit, whose code
// it shares with other refusals, so only its text tells it apart.
const tabLimitRefusal = "terminal: at most 6 tabs"

const tabLimitReached = "at most 6 terminal tabs are open; close one and try again"

// runInOwnTab types typed into a new terminal tab named tab and attaches
// this terminal to it until the tab closes. Typed into a tab already open,
// it would reach whatever program runs there. step names what runs, ends
// says when the tab closes, and again is the command that retries it after
// the tab limit refused the tab.
func runInOwnTab(out io.Writer, tab, step, command, typed, ends, again string) error {
	cfg, err := cli.Load()
	if err != nil {
		return err
	}
	conn, err := cli.Dial(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	cols, rows := termSize()
	stream, ack, err := conn.TerminalStream(protocol.TerminalRequest{Tab: tab, Cols: cols, Rows: rows})
	if err != nil && ack.Error == tabLimitRefusal {
		return &reworded{err: err, text: fmt.Sprintf(named("%s\nthe %s runs in a terminal tab of its own, never in one already open. "+
			"Close a tab other than main that you no longer need: cloudfield terminal status lists them; in cloudfield terminal --tab <name>, quit the program it runs, and if you are still in that tab, type exit at its shell prompt. Exiting main stops every tab. "+
			"Then run %s again"), tabLimitReached, step, again)}
	}
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	if _, err = fmt.Fprintf(out, "running %s in terminal tab %s; follow its prompts%s\n", command, tab, ends); err != nil {
		return err
	}
	if _, err = io.WriteString(stream, typed+"\n"); err != nil {
		return err
	}
	// A member terminal records no steerer, so there is no replay to mute.
	return describeTerminalEnd(copyRaw(stream, 0))
}

// newAgentTab names a new terminal tab for kind, such as login, of agent.
func newAgentTab(kind, agent string) string {
	return kind + "-" + agent + "-" + strings.ToLower(rand.Text()[:6])
}

// subscriptionNote says, before a sign-in of an agent that offers the
// Anthropic Console starts without it, which account it signs in to.
func subscriptionNote(out io.Writer, agent protocol.AgentInfo, console bool) error {
	if console || agent.ConsoleLoginCommand == "" {
		return nil
	}
	_, err := fmt.Fprintf(out, "%s signs in with a Claude subscription; add --console to sign in with an Anthropic Console account (API usage billing) instead\n", agent.LoginCommand)
	return err
}

func loginAgent(c *protocol.Client, name, added string) (protocol.AgentInfo, bool, error) {
	if _, err := signInLogins(c, name, added); err != nil {
		return protocol.AgentInfo{}, false, err
	}
	return lookupAgent(c, name)
}

// signInLogins lists existing logins for --as. An added login,
// asked for by the flag added, needs a server that keeps added logins: an
// older one ignores the login in the terminal request and opens the
// member's own terminal, where a code typed would sign in the default
// login. --as stops on the server's reason no added login can run there.
func signInLogins(c *protocol.Client, name, added string) ([]protocol.AgentLogin, error) {
	if added != "" {
		var info protocol.ServerInfoResult
		if err := c.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
			return nil, err
		}
		if name == "codex" {
			if err := requireCodexLogins(info); err != nil {
				return nil, err
			}
		}
		if err := requireLogins(info, added); err != nil {
			return nil, err
		}
	}
	if added == "--as" {
		var list protocol.AgentLoginListResult
		if err := c.Call(protocol.MethodAgentLoginList, protocol.AgentLoginParams{Agent: name}, &list); err != nil {
			return nil, err
		}
		if list.AddedRefused != "" {
			return nil, errors.New(list.AddedRefused)
		}
		return list.Logins, nil
	}
	return nil, nil
}

// checkDefaultSignIn stops a sign-in of a signed-in default
// login, with the server's words, while sessions use it. A login that is
// signed out or missing is not checked, so a session waiting for its
// sign-in does not hold it up; a server without agent.login.check checks
// nothing.
func checkDefaultSignIn(c *protocol.Client, agent protocol.AgentInfo) error {
	supported := agent.Name == addedLoginsAgent || agent.Name == "codex" && agent.APIKeyLogin
	if !supported || agent.LoginFound == nil || !*agent.LoginFound || agent.LoginProblem != "" {
		return nil
	}
	err := c.Call(protocol.MethodAgentLoginCheck, protocol.AgentLoginParams{Agent: agent.Name}, nil)
	if rpcErr := (*protocol.Error)(nil); errors.As(err, &rpcErr) && rpcErr.Code == protocol.CodeMethodNotFound {
		return nil
	}
	return err
}

// deviceLogin runs the sign-in in a new tab each time: a tab found by name
// may end between the lookup and the attach, leaving a fresh shell that
// would never start the sign-in.
func deviceLogin(out io.Writer, agent protocol.AgentInfo) error {
	tab := newAgentTab("login", agent.Name)
	cfg, err := cli.Load()
	if err != nil {
		return err
	}
	conn, err := cli.Dial(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	cols, rows := termSize()
	stream, _, err := conn.TerminalStream(protocol.TerminalRequest{Tab: tab, Cols: cols, Rows: rows})
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	if _, err = fmt.Fprintf(out, "running %s in terminal tab %s; open the URL it prints in your browser and enter the code\n", agent.LoginCommand, tab); err != nil {
		return err
	}
	exit, err := followLogin(stream, agent.LoginCommand, out)
	if err = describeTerminalEnd(err); err != nil {
		return err
	}
	switch {
	case exit < 0:
		return fmt.Errorf(named("the sign-in in terminal tab %s ended before %s did; run cloudfield agent login %s again"), tab, agent.LoginCommand, agent.Name)
	case exit != 0:
		return fmt.Errorf(named("%s exited %d; its output is above. Run cloudfield agent login %s to try again"), agent.LoginCommand, exit, agent.Name)
	}

	c, err := conn.Control()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	after, _, err := lookupAgent(c, agent.Name)
	if err != nil {
		return err
	}
	switch {
	case after.LoginFound == nil:
		_, err = fmt.Fprintf(out, "%s exited 0\n", agent.LoginCommand)
	case !*after.LoginFound:
		return fmt.Errorf(named("%s exited 0, but %s's login file is not in your home; run cloudfield agent login %s again"), agent.LoginCommand, agent.Name, agent.Name)
	case after.LoginProblem != "":
		return fmt.Errorf(named("%s exited 0, but %s is still signed out: %s; run cloudfield agent login %s again"), agent.LoginCommand, agent.Name, after.LoginProblem, agent.Name)
	default:
		_, err = fmt.Fprintf(out, named("%s: login file found; cloudfield account usage checks that the vendor accepts it\n"), agent.Name)
	}
	return err
}

// followLogin returns the sign-in's exit status, or -1 when the tab ended
// without reporting one.
func followLogin(stream io.ReadWriter, command string, out io.Writer) (int, error) {
	if _, err := fmt.Fprintf(stream, "%s; echo %s $?; exit\n", command, loginExitMark); err != nil {
		return -1, err
	}
	exit := -1
	text := &plainLines{line: func(line []byte) error {
		if m := loginExitLine.FindSubmatch(line); m != nil {
			exit, _ = strconv.Atoi(string(m[1]))
			return nil
		}
		_, err := fmt.Fprintf(out, "%s\n", line)
		return err
	}}
	_, err := io.Copy(text, stream)
	if flushErr := text.flush(); err == nil {
		err = flushErr
	}
	return exit, err
}

// Escape sequences are dropped; a carriage return or a move to the first
// column starts the line over, so a spinner leaves only its last frame.
type plainLines struct {
	line  func([]byte) error
	buf   []byte
	state byte
	cr    bool
}

const (
	plainText byte = iota
	plainEscape
	plainCSI
	plainString
	plainStringEscape
	plainIntermediate
)

func (p *plainLines) Write(b []byte) (int, error) {
	for _, c := range b {
		switch p.state {
		case plainEscape:
			switch {
			case c == '[':
				p.state = plainCSI
			case c == ']' || c == 'P' || c == 'X' || c == '^' || c == '_':
				p.state = plainString
			case c >= 0x20 && c <= 0x2f:
				p.state = plainIntermediate
			default:
				p.state = plainText
			}
		case plainCSI:
			if c >= 0x40 && c <= 0x7e {
				p.state = plainText
				if c == 'G' {
					p.buf = p.buf[:0]
				}
			}
		case plainString:
			switch c {
			case 0x07:
				p.state = plainText
			case 0x1b:
				p.state = plainStringEscape
			}
		case plainStringEscape:
			if c == '\\' {
				p.state = plainText
			} else if c != 0x1b {
				p.state = plainString
			}
		case plainIntermediate:
			if c < 0x20 || c > 0x2f {
				p.state = plainText
			}
		default:
			switch {
			case c == 0x1b:
				p.state = plainEscape
			case c == '\n':
				if err := p.emit(); err != nil {
					return 0, err
				}
			case c == '\r':
				p.cr = true
			case c == '\t' || (c >= 0x20 && c != 0x7f):
				if p.cr {
					p.buf, p.cr = p.buf[:0], false
				}
				p.buf = append(p.buf, c)
			}
		}
	}
	return len(b), nil
}

func (p *plainLines) emit() error {
	err := p.line(bytes.TrimRight(p.buf, " \t"))
	p.buf, p.cr = p.buf[:0], false
	return err
}

func (p *plainLines) flush() error {
	if len(bytes.TrimSpace(p.buf)) == 0 {
		return nil
	}
	return p.emit()
}
