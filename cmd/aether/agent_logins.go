package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
	"golang.org/x/term"
)

// Claude Code remains the default for agent logins.
const addedLoginsAgent = "claude"

// addLogin reserves the login, runs its sign-in in the terminal the server
// opens for it, and prints the login the server added or its refusal.
func addLogin(out io.Writer, agent protocol.AgentInfo, name string, console, replace bool) error {
	return withSignIn(agent.Name, func(cfg cli.Config, conn *cli.Conn, c *protocol.Client) error {
		var added protocol.AgentLoginAddResult
		params := protocol.AgentLoginAddParams{Agent: agent.Name, Name: name, Console: console}
		if replace {
			logins, err := listLogins(c, agent.Name)
			if err != nil {
				return err
			}
			id, err := codexReplacementID(logins, name, "subscription")
			if err != nil {
				return err
			}
			params.Name, params.Replace = "", id
		}
		if err := c.Call(protocol.MethodAgentLoginAdd, params, &added); err != nil {
			return addRefused(olderServer(err), agent.Name)
		}
		if _, err := fmt.Fprintf(out, "adding login %s as %s: %s runs in a sandbox of its own; follow its prompts\n"+
			"if this terminal goes before the sign-in ends, return to it with: %s\n",
			name, added.LoginID, loginCommand(agent, console), attachCommand(cli.SelfCommand(), agent.Name, added.LoginID)); err != nil {
			return err
		}
		return signIn(out, cfg, conn, c, agent.Name, added.LoginID)
	})
}

func codexReplacementID(logins []protocol.AgentLogin, name, kind string) (string, error) {
	id, err := loginID(logins, "codex", name)
	if err != nil {
		return "", err
	}
	if !domain.LoginID(id).Added() {
		return "", errors.New("the server did not return a named Codex login ID")
	}
	for _, login := range logins {
		if login.ID == id && login.Kind != "" && login.Kind != kind {
			return "", fmt.Errorf("replace Codex login %q with the same sign-in method or choose another name", name)
		}
	}
	return id, nil
}

// attachLogin reopens the terminal of a sign-in addLogin started, naming
// the command the server says it runs.
func attachLogin(out io.Writer, agent protocol.AgentInfo, id string) error {
	return withSignIn(agent.Name, func(cfg cli.Config, conn *cli.Conn, c *protocol.Client) error {
		var list protocol.AgentLoginListResult
		if err := c.Call(protocol.MethodAgentLoginList, protocol.AgentLoginParams{Agent: agent.Name}, &list); err != nil {
			return err
		}
		if _, err := io.WriteString(out, attachLine(agent, id, list.SignIn)); err != nil {
			return err
		}
		return signIn(out, cfg, conn, c, agent.Name, id)
	})
}

// attachLine is what returning to the sign-in of login id says: the command
// it runs when running is that sign-in, and no command when the server no
// longer lists it, as after it ended.
func attachLine(agent protocol.AgentInfo, id string, running *protocol.AgentLoginSignIn) string {
	if running == nil || running.LoginID != id {
		return fmt.Sprintf("returning to the sign-in of login %s, which runs in a sandbox of its own; follow its prompts\n", id)
	}
	return fmt.Sprintf("returning to the sign-in of login %s: %s runs in a sandbox of its own; follow its prompts\n", id, loginCommand(agent, running.Console))
}

// signInCommand is the agent login line of the command name that passes
// value to flag, quoted for a shell.
func signInCommand(name, agent, flag, value string) string {
	return name + " agent login " + shellquote.Quote(agent) + " " + flag + " " + shellquote.Quote(value)
}

func attachCommand(name, agent, id string) string {
	return signInCommand(name, agent, "--attach", id)
}

// withSignIn runs fn on a connection and its control channel. An
// interrupted call may be stuck writing to SSH, so the connection closes
// before the channel.
func withSignIn(agent string, fn func(cfg cli.Config, conn *cli.Conn, c *protocol.Client) error) error {
	cfg, err := cli.Load()
	if err != nil {
		return err
	}
	conn, err := cli.Dial(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	c, err := conn.Control()
	if err != nil {
		return err
	}
	if agent == "codex" {
		var info protocol.ServerInfoResult
		if err = c.Call(protocol.MethodServerInfo, struct{}{}, &info); err == nil {
			err = requireCodexLogins(info)
		}
	}
	if err == nil {
		err = fn(cfg, conn, c)
	}
	if errors.Is(err, errInterrupted) {
		_ = conn.Close()
	}
	_ = c.Close()
	return err
}

// signIn opens the sign-in terminal of login id, then prints the login
// the server added. Whenever the sign-in may still be running, the error
// names the command that returns to it.
func signIn(out io.Writer, cfg cli.Config, conn *cli.Conn, c *protocol.Client, agent, id string) error {
	if agent == "codex" && !loginIDForm.MatchString(id) {
		return errors.New("a named Codex sign-in needs the login ID printed by --as")
	}
	cols, rows := termSize()
	return followSignIn(out, os.Stderr, c, agent, id, func() (*cli.TerminalStream, protocol.TerminalResponse, error) {
		return conn.TerminalStream(protocol.TerminalRequest{AgentLogin: id, Cols: cols, Rows: rows})
	}, redialer(cfg))
}

// redialer opens a control channel on a new connection to the server of
// cfg, the config the sign-in opened with: another shell may have linked
// to another server since. The connection closes when ctx ends.
func redialer(cfg cli.Config) func(context.Context) (*protocol.Client, error) {
	return func(ctx context.Context) (*protocol.Client, error) {
		conn, err := cli.DialContext(ctx, cfg)
		if err != nil {
			return nil, err
		}
		context.AfterFunc(ctx, func() { _ = conn.Close() })
		return conn.Control()
	}
}

// signInRetryPause is how long a refused sign-in terminal waits for the
// sign-in's result before it is opened again; signInRetryLimit bounds the
// retries of a sign-in still starting, the opens included.
var (
	signInRetryPause = 5 * time.Second
	signInRetryLimit = time.Minute
)

// signInAskAgainLimit bounds asking for a sign-in's result on a new
// connection, the dial included: the server aborts a whole SSH connection
// when closing one of its channels stalls for a second, as on a loaded
// host, and a sign-in still running answers only when it ends.
var signInAskAgainLimit = 30 * time.Second

var (
	errNotEnded      = errors.New("the sign-in has not ended")
	errStillStarting = errors.New("the sign-in is still starting")
)

// followSignIn waits for the sign-in's result while it opens the terminal:
// the server refuses a sign-in that ended and one still starting with the
// same code, and only one that ended has a result. A terminal refused as
// unavailable belongs to a sign-in that is ending, which has a result
// soon.
func followSignIn(out, errOut io.Writer, c *protocol.Client, agent, id string, open func() (*cli.TerminalStream, protocol.TerminalResponse, error), redial func(context.Context) (*protocol.Client, error)) error {
	var login protocol.AgentLogin
	params := protocol.AgentLoginParams{Agent: agent, LoginID: id}
	result := make(chan error, 1)
	go func() {
		result <- c.Call(protocol.MethodAgentLoginResult, params, &login)
	}()
	settle := func(err error) error {
		var rpc *protocol.Error
		if err == nil || errors.Is(err, errInterrupted) || errors.As(err, &rpc) {
			return signInEnded(out, agent, id, &login, err)
		}
		if _, werr := fmt.Fprintf(errOut, "%v\nthe connection went before the result of login %s arrived; asking for it on a new connection for up to %v; Ctrl-C stops asking\nreturn to the sign-in with: %s\n", err, id, signInAskAgainLimit, attachCommand(cli.SelfCommand(), agent, id)); werr != nil {
			return werr
		}
		ctx, cancel := context.WithTimeout(context.Background(), signInAskAgainLimit)
		defer cancel()
		again := interruptibly(func() error {
			// An edge link's dial waits on a file lock that ignores ctx.
			asked := make(chan error, 1)
			go func() {
				fresh, derr := redial(ctx)
				if derr != nil {
					asked <- derr
					return
				}
				asked <- fresh.Call(protocol.MethodAgentLoginResult, params, &login)
			}()
			select {
			case aerr := <-asked:
				return aerr
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		if again == nil {
			return signInEnded(out, agent, id, &login, nil)
		}
		if ctx.Err() != nil && !errors.Is(again, errInterrupted) {
			again = fmt.Errorf("no result after %v", signInAskAgainLimit)
		}
		return signInEnded(out, agent, id, &login, fmt.Errorf("%w; asking again on a new connection: %w", err, again))
	}
	ended := func(wait <-chan time.Time) error {
		return interruptibly(func() error {
			select {
			case err := <-result:
				return err
			case <-wait:
				return errNotEnded
			}
		})
	}
	var deadline time.Time
	for {
		var stream *cli.TerminalStream
		var ack protocol.TerminalResponse
		err := interruptibly(func() error {
			var expired <-chan time.Time
			if !deadline.IsZero() {
				expired = time.After(time.Until(deadline))
			}
			opened := make(chan error, 1)
			go func() {
				s, a, err := open()
				stream, ack = s, a
				opened <- err
			}()
			select {
			case err := <-opened:
				return err
			case <-expired:
				return errStillStarting
			}
		})
		switch {
		case errors.Is(err, errInterrupted):
			return mayStillRun(err, agent, id)
		case errors.Is(err, errStillStarting):
			return stillStarting(agent, id)
		case err == nil:
			err = describeTerminalEnd(copyRaw(stream, 0))
		case ack.Code == protocol.CodeNotFound:
			return errors.New(ack.Error)
		case ack.Code == protocol.CodeUnavailable && ack.Error == terminalEndedRefusal:
			err = errors.New("the sign-in's terminal ended")
		case ack.Code == protocol.CodeUnavailable:
			err = errors.New(ack.Error)
		case ack.Code != 0 && ack.Code != protocol.CodeUnavailable:
			if ack.Code != protocol.CodeUpgradeRequired {
				// The server's words alone, without the CLI's own prefix.
				err = errors.New(ack.Error)
			}
			starting := ack.Code == protocol.CodeConflict
			wait := signInRetryPause
			if starting && !deadline.IsZero() {
				wait = min(wait, time.Until(deadline))
			}
			resultErr := ended(time.After(wait))
			switch {
			case !errors.Is(resultErr, errNotEnded):
				return settle(resultErr)
			case !starting:
				return err
			case deadline.IsZero():
				if _, werr := fmt.Fprintf(errOut, "%v\ntrying again every %v for up to %v; Ctrl-C stops trying and leaves the sign-in running\n", err, signInRetryPause, signInRetryLimit); werr != nil {
					return werr
				}
				// The limit runs from the first retry: a first pause that
				// overruns leaves that retry its whole time.
				deadline = time.Now().Add(signInRetryLimit)
			case !time.Now().Before(deadline):
				return stillStarting(agent, id)
			}
			continue
		}
		if err != nil {
			if _, werr := fmt.Fprintf(errOut, "%v\nwaiting for the sign-in of login %s to end; Ctrl-C stops waiting and leaves it running\n", err, id); werr != nil {
				return werr
			}
		}
		return settle(ended(nil))
	}
}

// terminalEndedRefusal is the server's ptyhost.ErrSessionEnded, whose code
// it shares with other refusals, so only its text tells it apart.
const terminalEndedRefusal = "ptyhost: terminal ended"

func stillStarting(agent, id string) error {
	return fmt.Errorf("the sign-in of login %s is still starting after %v; open its terminal again with:\n  %s", id, signInRetryLimit, attachCommand(cli.SelfCommand(), agent, id))
}

// signInEnded prints the login the sign-in added, or returns why it added
// none.
func signInEnded(out io.Writer, agent, id string, login *protocol.AgentLogin, err error) error {
	if err != nil {
		var rpc *protocol.Error
		if errors.As(err, &rpc) {
			return err
		}
		return mayStillRun(err, agent, id)
	}
	if login.ID == string(domain.DefaultLogin) {
		_, err = fmt.Fprintf(out, "signed in the default login of %s: %s\n", agent, strings.TrimPrefix(describeLogin(*login), login.Name+": "))
		return err
	}
	if agent == "codex" {
		_, err = fmt.Fprintf(out, "Saved Codex login %s. Start a session with %s session --agent codex --login %s\n", describeLogin(*login), cli.SelfCommand(), shellquote.Quote(login.Name))
		return err
	}
	lines := []string{"added login " + describeLogin(*login)}
	charged := ""
	if login.PerUse {
		charged = ", and those sessions are charged per use to it"
	}
	name := shellquote.Quote(login.Name)
	if login.Automatic {
		lines = append(lines, "Automatic is on: Cloudfield may start or move your sessions onto it"+charged+"; turn it off with: "+cli.SelfCommand()+" agent logins auto "+name+" off")
	}
	switch {
	case login.Shared:
		lines = append(lines, "Use for shares is on: teammates you share your account with can be served by it"+charged+"; turn it off with: "+cli.SelfCommand()+" agent logins share "+name+" off")
	case login.PerUse:
		lines = append(lines, "Use for shares is off, because a teammate's session on it would be charged per use to it; turn it on with: "+cli.SelfCommand()+" agent logins share "+name+" on")
	default:
		lines = append(lines, "Use for shares is off, as you last chose for a new login; turn it on with: "+cli.SelfCommand()+" agent logins share "+name+" on")
	}
	_, err = fmt.Fprintln(out, strings.Join(lines, "\n"))
	return err
}

func mayStillRun(err error, agent, id string) error {
	err = fmt.Errorf("%w\nthe sign-in of login %s may still be running on the server; return to it with:\n  %s", err, id, attachCommand(cli.SelfCommand(), agent, id))
	if errors.Is(err, errInterrupted) {
		return &exitStatusError{code: 130, err: err}
	}
	return err
}

// loginIDText is the form of an added login's id.
var loginIDText = regexp.MustCompile(`lgn-[a-z0-9]+`)

// addRefused adds to the refusal of a second sign-in how the first one
// ends. A login's name may look like an id, so the id is the last one the
// server names; a server that names none leaves the person the line the
// first sign-in printed.
func addRefused(err error, agent string) error {
	var rpc *protocol.Error
	if !errors.As(err, &rpc) || rpc.Code != protocol.CodeConflict || !strings.Contains(rpc.Message, "is still running") {
		return err
	}
	const ends = "that sign-in ends by itself about 15 minutes after its terminal opened, or 10 minutes after it was started if none did"
	if ids := loginIDText.FindAllString(rpc.Message, -1); len(ids) > 0 {
		return fmt.Errorf("%w\n%s; to finish it sooner, return to it with:\n  %s", err, ends, attachCommand(cli.SelfCommand(), agent, ids[len(ids)-1]))
	}
	return fmt.Errorf(named("%w\n%s; to finish it sooner, run the cloudfield agent login %s --attach <login-id> line it printed when it started"), err, ends, shellquote.Quote(agent))
}

// describeLogin is a login's name and what Claude Code recorded at sign-in.
func describeLogin(l protocol.AgentLogin) string {
	parts := []string{cmp.Or(l.Kind, "kind unknown")}
	if l.Plan != "" {
		parts = append(parts, "plan "+l.Plan)
	}
	if l.Email != "" {
		parts = append(parts, l.Email)
	}
	if org := cmp.Or(l.OrganizationName, l.OrganizationID); org != "" {
		parts = append(parts, "organisation "+org)
	}
	if l.PerUse {
		parts = append(parts, "billed per use")
	}
	return l.Name + ": " + strings.Join(parts, ", ")
}

func agentLogins(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "rename":
			return renameLogin(args[1:])
		case "remove":
			return removeLogin(args[1:])
		case "order":
			return orderLogins(args[1:])
		case "auto":
			return automaticLogin(args[1:])
		case "share":
			return shareLogin(args[1:])
		case "credits":
			return creditsLogin(args[1:])
		case "limit":
			return limitLogin(args[1:])
		}
	}
	const usage = "usage: cloudfield agent logins [<agent>] [--json]"
	fs := newFlagSet("agent logins")
	jsonOut := fs.Bool("json", false, "print the logins, their usage and the ids of your sessions on each as JSON")
	agent := addedLoginsAgent
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		agent, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(named(usage))
	}
	return withControl(func(c *protocol.Client) error {
		logins, err := readLogins(c, agent, os.Stderr)
		if err != nil {
			return err
		}
		if *jsonOut {
			return json.NewEncoder(os.Stdout).Encode(logins)
		}
		return printLogins(os.Stdout, logins)
	})
}

// loginUsage is a login, its usage as account.usage read it or the error it
// returned, and the caller's sessions on it that have not ended, nil when
// they could not be read.
type loginUsage struct {
	protocol.AgentLogin
	Usage      *protocol.UsageProvider `json:"usage,omitempty"`
	UsageError string                  `json:"usage_error,omitempty"`
	Sessions   []string                `json:"sessions"`
}

// readLogins writes to errOut why the caller's sessions could not be read,
// and lists the logins without them.
func readLogins(c *protocol.Client, agent string, errOut io.Writer) ([]loginUsage, error) {
	logins, err := listLogins(c, agent)
	if err != nil {
		return nil, err
	}
	var info protocol.ServerInfoResult
	var runs protocol.RunListResult
	sessionsErr := c.Call(protocol.MethodServerInfo, struct{}{}, &info)
	if sessionsErr == nil {
		sessionsErr = c.Call(protocol.MethodRunList, protocol.RunListParams{MemberID: info.Member.ID, ActiveOnly: true}, &runs)
	}
	if sessionsErr != nil {
		_, _ = fmt.Fprintf(errOut, "your sessions on each login could not be read: %v\n", serverWords(sessionsErr))
	}
	usage := make([]loginUsage, len(logins))
	for i, l := range logins {
		usage[i].AgentLogin = l
		if sessionsErr == nil {
			usage[i].Sessions = []string{}
		}
		for _, r := range runs.Runs {
			// A run on the default login records no login.
			if r.AccountMemberID == info.Member.ID && r.Harness == agent && cmp.Or(r.AccountLogin, string(domain.DefaultLogin)) == l.ID {
				usage[i].Sessions = append(usage[i].Sessions, r.ID)
			}
		}
		var read protocol.AccountUsageResult
		if err := c.Call(protocol.MethodAccountUsage, protocol.AccountUsageParams{Login: l.ID}, &read); err != nil {
			usage[i].UsageError = serverWords(err).Error()
			continue
		}
		for _, p := range read.Providers {
			if p.Provider == agent {
				usage[i].Usage = &p
			}
		}
	}
	return usage, nil
}

func printLogins(w io.Writer, logins []loginUsage) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "#\tLOGIN\tKIND\tPLAN\tEMAIL\tORGANISATION\tUSAGE\tAUTOMATIC\tSHARES\tCREDITS\tLIMIT\tBILLED\tYOUR SESSIONS")
	var problems []string
	for i, l := range logins {
		usage := "-"
		switch {
		case l.UsageError != "":
			usage = "not read"
			problems = append(problems, fmt.Sprintf("usage of login %s: %s", l.Name, l.UsageError))
		case l.Usage != nil && (len(l.Usage.Windows) > 0 || len(l.Usage.CreditNotes) > 0):
			used := make([]string, 0, len(l.Usage.Windows))
			for _, win := range l.Usage.Windows {
				used = append(used, fmt.Sprintf("%s %.0f%%", win.Label, win.UsedPercent))
			}
			usage = strings.Join(append(used, l.Usage.CreditNotes...), ", ")
		case l.Usage != nil && l.Usage.Status != "ok":
			usage = l.Usage.Status
		}
		if l.Usage != nil && l.Usage.Error != "" {
			problems = append(problems, fmt.Sprintf("usage of login %s: %s", l.Name, l.Usage.Error))
		}
		billed := "-"
		if l.PerUse {
			billed = "per use"
		}
		sessions := "-"
		if l.Sessions != nil {
			sessions = strconv.Itoa(len(l.Sessions))
		}
		limit := "-"
		if l.UsageLimit != 0 {
			limit = fmt.Sprintf("%d%%", l.UsageLimit)
		}
		_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", i+1, l.Name, cmp.Or(l.Kind, "-"), cmp.Or(l.Plan, "-"), cmp.Or(l.Email, "-"),
			cmp.Or(l.OrganizationName, l.OrganizationID, "-"), usage, onOff(l.Automatic), onOff(l.Shared), onOff(l.UsageCredits), limit, billed, sessions)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, p := range problems {
		if _, err := fmt.Fprintln(w, p); err != nil {
			return err
		}
	}
	return nil
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func requireCodexLogins(info protocol.ServerInfoResult) error {
	if !slices.Contains(info.Features, protocol.FeatureCodexLogins) {
		return fmt.Errorf("server %s lacks the %q feature, update the server with %s", info.ServerVersion, protocol.FeatureCodexLogins, serverUpdateCommand(info))
	}
	return nil
}

func requireLogins(info protocol.ServerInfoResult, flag string) error {
	if slices.Contains(info.Features, protocol.FeatureLogins) {
		return nil
	}
	return fmt.Errorf("%s: server %s lacks the %q feature, so it keeps only the login in your home; update the server with %s", flag, info.ServerVersion, protocol.FeatureLogins, serverUpdateCommand(info))
}

// serverUpdateCommand is the server update for the member in info to run,
// or to hand to a super admin, whose machine may have no cfd.
func serverUpdateCommand(info protocol.ServerInfoResult) string {
	if cli.ServerAdmin(info) {
		return cli.SelfCommand() + " server update"
	}
	return "cloudfield server update"
}

func listLogins(c *protocol.Client, agent string) ([]protocol.AgentLogin, error) {
	if agent == "codex" {
		var info protocol.ServerInfoResult
		if err := c.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
			return nil, err
		}
		if err := requireCodexLogins(info); err != nil {
			return nil, err
		}
	}
	var list protocol.AgentLoginListResult
	if err := c.Call(protocol.MethodAgentLoginList, protocol.AgentLoginParams{Agent: agent}, &list); err != nil {
		return nil, err
	}
	return list.Logins, nil
}

func listLoginsCommand(agent string) string {
	if agent == "codex" {
		return named("cloudfield agent logins codex")
	}
	return named("cloudfield agent logins")
}

// loginID resolves one of the caller's logins, named by its id or its name,
// to its id. An id wins: a name taken before ids were reserved may look
// like another login's id, and the id is how either is still reached.
func loginID(logins []protocol.AgentLogin, agent, name string) (string, error) {
	if i := slices.IndexFunc(logins, func(l protocol.AgentLogin) bool { return l.ID == name }); i >= 0 {
		return logins[i].ID, nil
	}
	if i := slices.IndexFunc(logins, func(l protocol.AgentLogin) bool { return l.Name == name }); i >= 0 {
		return logins[i].ID, nil
	}
	return "", fmt.Errorf("you have no login named %q; %s lists yours", name, listLoginsCommand(agent))
}

var loginIDForm = regexp.MustCompile(`^` + loginIDText.String() + `$`)

// launchLogin is the login run.launch names for the --login value. An id
// goes as given, so the retry a launch printed still names its login after
// a rename or a removal; so does a value on a teammate's account, which
// only its owner names and the server refuses. A name of one of the
// caller's own logins resolves here.
func launchLogin(c *protocol.Client, me, agent, account, value string) (string, error) {
	if value == string(domain.DefaultLogin) || loginIDForm.MatchString(value) || (account != "" && account != me) {
		return value, nil
	}
	logins, err := listLogins(c, agent)
	if err != nil {
		return "", err
	}
	id, err := loginID(logins, agent, value)
	if err != nil {
		if agent == "codex" {
			return "", err
		}
		return "", fmt.Errorf("--login: %w", err)
	}
	if agent == "codex" && !domain.LoginID(id).Added() {
		return "", errors.New("the server did not return a named Codex login ID")
	}
	return id, nil
}

// landedLines say where a launch that named a login started when that is
// not the login named, which fallback accounts it left out, and for any
// launch that its login is billed per use.
func landedLines(res protocol.RunLaunchResult, named string, nameOf func(memberID string) string) []string {
	run := res.Run
	landed := cmp.Or(run.AccountLogin, string(domain.DefaultLogin))
	moved := named != "" && (run.RequestedAccountMemberID != "" || (named != landed && named != run.AccountLoginName))
	var lines []string
	if moved || run.AccountLoginPerUse {
		where := "your login "
		if run.AccountMemberID != run.MemberID {
			where = nameOf(run.AccountMemberID) + "'s account, login "
		}
		line := "started on " + where + cmp.Or(run.AccountLoginName, landed)
		if moved {
			line += ", not " + named
		}
		if run.AccountLoginPerUse {
			line += "; billed per use"
		}
		lines = append(lines, line)
	}
	if named == "" {
		return lines
	}
	for _, s := range res.SkippedFallbackAccounts {
		if s.AccountMemberID == "" {
			lines = append(lines, s.Error)
			continue
		}
		lines = append(lines, "left out "+nameOf(s.AccountMemberID)+"'s account: "+s.Error)
	}
	return lines
}

// printLanded prints landedLines, reading member names only if a line
// needs one; a failed read leaves the member's id and its error on stderr.
func printLanded(c *protocol.Client, res protocol.RunLaunchResult, named string) {
	var names map[string]string
	nameOf := func(id string) string {
		if names == nil {
			var err error
			if names, err = memberNames(c); err != nil {
				_, _ = fmt.Fprintln(os.Stderr, err)
				names = map[string]string{}
			}
		}
		return nameOrID(names, id)
	}
	for _, line := range landedLines(res, named, nameOf) {
		fmt.Println(line)
	}
}

// withLogins runs fn with the caller's logins of Claude Code.
func withLogins(fn func(c *protocol.Client, logins []protocol.AgentLogin) error) error {
	return withControl(func(c *protocol.Client) error {
		logins, err := listLogins(c, addedLoginsAgent)
		if err != nil {
			return err
		}
		return fn(c, logins)
	})
}

func renameLogin(args []string) error {
	if len(args) != 2 {
		return errors.New(named("usage: cloudfield agent logins rename <login> <new-name>"))
	}
	return withLogins(func(c *protocol.Client, logins []protocol.AgentLogin) error {
		id, err := loginID(logins, addedLoginsAgent, args[0])
		if err != nil {
			return err
		}
		if err := c.Call(protocol.MethodAgentLoginRename, protocol.AgentLoginRenameParams{Agent: addedLoginsAgent, LoginID: id, Name: args[1]}, nil); err != nil {
			return err
		}
		fmt.Printf("renamed login %s to %s\n", args[0], args[1])
		return nil
	})
}

func removeLogin(args []string) error {
	fs := newFlagSet("agent logins remove")
	agent := fs.String("agent", addedLoginsAgent, "claude or codex")
	yes := fs.Bool("yes", false, "confirm removal")
	name, err := parseLeadingArg(fs, args)
	if err != nil || name == "" || strings.HasPrefix(name, "-") || (*agent != "codex" && *agent != addedLoginsAgent) {
		return errors.New(named("usage: cloudfield agent logins remove <login> [--agent codex] [--yes]"))
	}
	if !*yes && !term.IsTerminal(int(os.Stdin.Fd())) {
		suffix := ""
		if *agent == "codex" {
			suffix = " --agent codex"
		}
		return errors.New(named("--yes is required because cloudfield agent logins remove deletes the login's files from Cloudfield: cloudfield agent logins remove ") + shellquote.Quote(name) + suffix + " --yes")
	}
	return withControl(func(c *protocol.Client) error {
		logins, err := listLogins(c, *agent)
		if err != nil {
			return err
		}
		return removeLoginOf(c, logins, *agent, name, *yes, stdin, os.Stdout)
	})
}

func removeLoginOf(c *protocol.Client, logins []protocol.AgentLogin, agent, name string, yes bool, in io.Reader, out io.Writer) error {
	provider := "Anthropic"
	if agent == "codex" {
		provider = "OpenAI"
	}
	id, err := loginID(logins, agent, name)
	if err != nil {
		return err
	}
	if !yes && id != string(domain.DefaultLogin) {
		login := logins[slices.IndexFunc(logins, func(l protocol.AgentLogin) bool { return l.ID == id })]
		_, _ = fmt.Fprintf(out, "login %s\nRemoving it deletes its files from Cloudfield and does not sign it out at %s; "+
			"Cloudfield refuses while a session is on it. Remove? [y/N]: ", describeLogin(login), provider)
		if !yesAnswer(bufio.NewReader(in)) {
			return errors.New(named("cloudfield agent logins remove: nothing was removed"))
		}
	}
	if err = c.Call(protocol.MethodAgentLoginRemove, protocol.AgentLoginParams{Agent: agent, LoginID: id}, nil); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "removed login %s and its files from Cloudfield; this does not sign it out at %s\n", name, provider)
	return err
}

func orderLogins(args []string) error {
	if len(args) == 0 {
		return errors.New(named("usage: cloudfield agent logins order <login> [<login> ...]"))
	}
	return withLogins(func(c *protocol.Client, logins []protocol.AgentLogin) error {
		ids := make([]string, len(args))
		for i, name := range args {
			id, err := loginID(logins, addedLoginsAgent, name)
			if err != nil {
				return err
			}
			ids[i] = id
		}
		if err := c.Call(protocol.MethodAgentLoginOrder, protocol.AgentLoginOrderParams{Agent: addedLoginsAgent, LoginIDs: ids}, nil); err != nil {
			return err
		}
		order := make([]string, len(args))
		for i, name := range args {
			order[i] = strconv.Itoa(i+1) + " " + name
		}
		fmt.Printf("login order: %s\n", strings.Join(order, ", "))
		return nil
	})
}

func automaticLogin(args []string) error {
	if len(args) != 2 || (args[1] != "on" && args[1] != "off") {
		return errors.New(named("usage: cloudfield agent logins auto <login> on|off"))
	}
	return withLogins(func(c *protocol.Client, logins []protocol.AgentLogin) error {
		id, err := loginID(logins, addedLoginsAgent, args[0])
		if err != nil {
			return err
		}
		on := args[1] == "on"
		if err := c.Call(protocol.MethodAgentLoginAutomatic, protocol.AgentLoginAutomaticParams{Agent: addedLoginsAgent, LoginID: id, Automatic: &on}, nil); err != nil {
			return err
		}
		if on {
			fmt.Printf("login %s: Cloudfield may choose it and move sessions onto it\n", args[0])
		} else {
			fmt.Printf(named("login %s: used only when you name it with cloudfield session --agent %s --login %s\n"), args[0], addedLoginsAgent, shellquote.Quote(args[0]))
		}
		return nil
	})
}

func shareLogin(args []string) error {
	if len(args) != 2 || (args[1] != "on" && args[1] != "off") {
		return errors.New(named("usage: cloudfield agent logins share <login> on|off"))
	}
	return withLogins(func(c *protocol.Client, logins []protocol.AgentLogin) error {
		id, err := loginID(logins, addedLoginsAgent, args[0])
		if err != nil {
			return err
		}
		on := args[1] == "on"
		if err := c.Call(protocol.MethodAgentLoginShare, protocol.AgentLoginShareParams{Agent: addedLoginsAgent, LoginID: id, Shared: &on}, nil); err != nil {
			return err
		}
		if on {
			fmt.Printf(named("login %s: members you share your account with may run on it (cloudfield account list names them)\n"), args[0])
		} else {
			fmt.Printf("login %s: only your own sessions run on it; Cloudfield moves teammates' sessions off it, and stops those no other login can run\n", args[0])
		}
		return nil
	})
}

func creditsLogin(args []string) error {
	if len(args) != 2 || (args[1] != "on" && args[1] != "off") {
		return errors.New(named("usage: cloudfield agent logins credits <login> on|off"))
	}
	return withLogins(func(c *protocol.Client, logins []protocol.AgentLogin) error {
		id, err := loginID(logins, addedLoginsAgent, args[0])
		if err != nil {
			return err
		}
		on := args[1] == "on"
		if err := c.Call(protocol.MethodAgentLoginUsageCredits, protocol.AgentLoginUsageCreditsParams{Agent: addedLoginsAgent, LoginID: id, UsageCredits: &on}, nil); err != nil {
			return olderServer(err)
		}
		limited := slices.ContainsFunc(logins, func(l protocol.AgentLogin) bool {
			return l.ID == id && l.UsageLimit != 0 && l.UsageLimit < domain.NoUsageLimit
		})
		if on && limited {
			fmt.Printf(named("login %s: usage credits are on, but have no effect until they are on for the account at claude.ai, Settings > Usage, and its usage limit is back at 100%%: cloudfield agent logins limit %s 100\n"), args[0], args[0])
		} else if on {
			fmt.Printf("login %s: at its plan limit Cloudfield keeps choosing it, and its sessions spend the account's usage credits; turn those on for the account at claude.ai, Settings > Usage\n", args[0])
		} else {
			fmt.Printf("login %s: at its plan limit Cloudfield passes it over when another login has usage left\n", args[0])
		}
		return nil
	})
}

func limitLogin(args []string) error {
	usage := errors.New(named("usage: cloudfield agent logins limit <login> <percent>, from 5 to 100 in steps of 5"))
	if len(args) != 2 {
		return usage
	}
	percent, err := strconv.Atoi(args[1])
	if err != nil {
		return usage
	}
	return withLogins(func(c *protocol.Client, logins []protocol.AgentLogin) error {
		id, err := loginID(logins, addedLoginsAgent, args[0])
		if err != nil {
			return err
		}
		if err := c.Call(protocol.MethodAgentLoginUsageLimit, protocol.AgentLoginUsageLimitParams{Agent: addedLoginsAgent, LoginID: id, UsageLimit: &percent}, nil); err != nil {
			return olderServer(err)
		}
		login := logins[slices.IndexFunc(logins, func(l protocol.AgentLogin) bool { return l.ID == id })]
		switch {
		case percent < domain.NoUsageLimit:
			passed := fmt.Sprintf("login %s: once its 5 hour or 7 day usage reads %d%% or more, Cloudfield passes it over when another login has usage left", args[0], percent)
			if login.UsageCredits {
				passed += ", and does not keep choosing it to spend usage credits"
			}
			fmt.Println(passed + "; a session already running there keeps going")
		case login.Kind != "subscription" && login.UsageCredits:
			why := "without a Claude subscription sign-in"
			if login.PerUse {
				why = "on a login billed per use"
			}
			fmt.Printf(named("login %s: its usage limit is cleared; its usage credits switch is still on and does nothing %s: cloudfield agent logins credits %s off\n"), args[0], why, args[0])
		case login.Kind != "subscription":
			fmt.Printf("login %s: its usage limit is cleared\n", args[0])
		case login.UsageCredits:
			fmt.Printf("login %s: no usage limit; at its plan limit Cloudfield keeps choosing it, and its sessions spend the account's usage credits; turn those on for the account at claude.ai, Settings > Usage\n", args[0])
		default:
			fmt.Printf("login %s: no usage limit; sessions start on it until its plan limit\n", args[0])
		}
		return nil
	})
}
