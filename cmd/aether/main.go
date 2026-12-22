// Command aether is the Aether CLI: launches and steers runs, syncs git
// branches, and manages agent profiles against an aether-server.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/3xDevOps/cloudfield/docs"
	"github.com/3xDevOps/cloudfield/internal/cli"
	edgeclient "github.com/3xDevOps/cloudfield/internal/edge/client"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/version"
	"golang.org/x/term"
)

// printError prints err without control characters: a server's error may
// quote what a process in a sandbox wrote, which must not drive the
// caller's terminal.
func printError(w io.Writer, err error) {
	_, _ = fmt.Fprintln(w, cli.SelfCommand()+":", printableLines(err.Error()))
}

func main() {
	isRerun = envname.Getenv(rerunEnv) != ""
	for _, name := range envname.Names(rerunEnv) {
		_ = os.Unsetenv(name)
	}
	selfupdate.RemoveOld()
	if err := cli.AcceptNewRunHosts(); err != nil {
		fmt.Fprintln(os.Stderr, cli.SelfCommand()+":", err)
	}
	linkSecondName(os.Stderr, term.IsTerminal(int(os.Stderr.Fd())))
	useResolvConfEnv()
	err := autoUpdate(dispatch(os.Args[1:]))
	var silent exitCode
	if err != nil && !errors.As(err, &silent) {
		printError(os.Stderr, err)
		if output := setupOutput(err); output != "" {
			fmt.Fprintf(os.Stderr, "setup script output:\n%s\n", strings.TrimRight(output, "\n"))
		}
		fmt.Fprint(os.Stderr, holdingSandboxes(err))
	}
	printRetiring(os.Stderr, edgeclient.Seen())
	if err != nil {
		code := 1
		var status *exitStatusError
		switch {
		case errors.As(err, &status):
			code = status.code
		case errors.As(err, &silent):
			code = int(silent)
		}
		os.Exit(code)
	}
}

// exitCode ends the run with a status whose reason the command already
// printed, such as a remote command's own.
type exitCode int

func (c exitCode) Error() string { return fmt.Sprintf("exit status %d", int(c)) }

type exitStatusError struct {
	code int
	err  error
}

func (e *exitStatusError) Error() string {
	return e.err.Error()
}

func (e *exitStatusError) Unwrap() error {
	return e.err
}

func init() {
	register(command{
		name:    "version",
		short:   "print the version",
		usage:   "cloudfield version",
		example: "cloudfield version",
		run: func([]string) error {
			_, err := fmt.Println(cli.SelfCommand(), version.String())
			return err
		},
	})
}

func dispatch(args []string) error {
	helpFlags = nil
	if len(args) == 0 || isHelpFlag(args[0]) {
		printHelp(os.Stdout)
		return nil
	}
	if args[0] == "help" {
		return helpCmd(args[1:])
	}
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == args[0] })
	if i < 0 {
		printHelp(os.Stderr)
		return fmt.Errorf("unknown command %q", args[0])
	}
	c := commands[i]
	if path, ok := helpPath(c, args[1:]); ok && !runsForHelp(c, path) {
		return writeHelp(os.Stdout, c, path, nil)
	}
	err := c.run(args[1:])
	switch {
	case helpFlags == nil:
		return err
	// A knowledge rule's text after -- may itself contain --help.
	case errors.Is(err, flag.ErrHelp), c.name != "knowledge" && slices.ContainsFunc(args[1:], isHelpFlag):
		return writeHelp(os.Stdout, c, helpFlags.Name(), helpFlags)
	case err != nil:
		sep := "; "
		if strings.Contains(err.Error(), "\n") {
			sep = "\n"
		}
		return fmt.Errorf("%w%ssee %s %s --help", err, sep, cli.SelfCommand(), helpFlags.Name())
	}
	return nil
}

func runsForHelp(c command, path string) bool {
	if path == c.name {
		return c.flags
	}
	return slices.Contains(flagSubcommands, path)
}

func isHelpFlag(arg string) bool {
	return arg == "-h" || arg == "-help" || arg == "--help"
}

func helpCmd(args []string) error {
	if len(args) == 1 && args[0] == "agents" {
		guide, err := docs.FS.ReadFile("agents.md")
		if err != nil {
			return err
		}
		_, err = io.WriteString(os.Stdout, agentsGuide(string(guide), cli.SelfCommand()))
		return err
	}
	return dispatch(append(args, "--help"))
}

// agentsQuotes are the places docs/agents.md quotes a command as another
// program prints it, or as one run on another device: the server's status
// (internal/sshd/launch_defaults.go, internal/scheduler/agent_login.go),
// and a teammate's link.
var agentsQuotes = []string{
	"keeps naming `cloudfield agent login`",
	"The teammate runs\n`cloudfield login`, then `cloudfield link <server id>` or\n`cloudfield link '<invite link>'`",
}

// agentsOutput are the places docs/agents.md quotes this CLI's own output
// whose commands it prints by the name that runs it.
var agentsOutput = []string{
	"Close a tab other than main that you no longer need: cloudfield terminal status lists them; in cloudfield terminal --tab <name>, quit the program it runs, and if you are still in that tab, type exit at its shell prompt. Exiting main stops every tab. Then run cloudfield agent login claude again\n",
	"if this terminal goes before the sign-in ends, return to it with: cloudfield agent login claude --attach lgn-…\n",
	"Automatic is on: Cloudfield may start or move your sessions onto it; turn it off with: cloudfield agent logins auto work off\n",
	"Use for shares is on: teammates you share your account with can be served by it; turn it off with: cloudfield agent logins share work off\n",
	"turn it on with: cloudfield agent logins share console on\n",
	"Use for shares is off, as you last chose for a new login; turn it on with: cloudfield agent logins share work on\n",
	"`agent claude is not installed in your environment; run cloudfield agent add\nclaude first`",
	"`--yes is required\nbecause cloudfield agent logins remove deletes the login's files from\nCloudfield: cloudfield agent logins remove personal --yes`",
}

// agentsElsewhere are the sections of docs/agents.md whose commands run on
// another device, which may have no cfd of ours.
var agentsElsewhere = []string{"## Add another laptop\n"}

// agentsGuide is docs/agents.md with the commands the reader types, in
// code spans and sh blocks, called name, and the CLI's error prefix and
// agentsOutput too. The rest of text blocks, agentsQuotes and
// agentsElsewhere quote what someone else prints or types and stay as
// written.
func agentsGuide(guide, name string) string {
	if name == "cloudfield" {
		return guide
	}
	for _, quote := range agentsOutput {
		guide = strings.Replace(guide, quote, commandWord.ReplaceAllString(quote, "${1}"+name+" "), 1)
	}
	kept := func(at int) bool {
		for _, quote := range agentsQuotes {
			if i := strings.Index(guide, quote); i >= 0 && i <= at && at < i+len(quote) {
				return true
			}
		}
		return false
	}
	const span = "`cloudfield"
	var b strings.Builder
	inFence, sh, elsewhere, next := false, false, false, 0
	for _, line := range strings.SplitAfter(guide, "\n") {
		start := next
		next += len(line)
		if !inFence && strings.HasPrefix(line, "## ") {
			elsewhere = slices.Contains(agentsElsewhere, line)
		}
		switch {
		case strings.HasPrefix(line, "```"):
			sh = !inFence && strings.TrimSpace(line[3:]) == "sh"
			inFence = !inFence
			b.WriteString(line)
		case elsewhere:
			b.WriteString(line)
		case inFence:
			if rest, ok := strings.CutPrefix(line, "cloudfield "); ok && sh {
				line = name + " " + rest
			} else if !sh && strings.HasPrefix(line, "cloudfield: ") {
				line = name + strings.TrimPrefix(line, "cloudfield")
			}
			b.WriteString(line)
		default:
			for i := strings.Index(line, span); i >= 0; i = strings.Index(line, span) {
				rest := line[i+len(span):]
				b.WriteString(line[:i])
				if (strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, "\n")) && !kept(start+i) {
					b.WriteString("`" + name)
				} else {
					b.WriteString(span)
				}
				start += i + len(span)
				line = rest
			}
			b.WriteString(line)
		}
	}
	return b.String()
}

// Only a help flag right after the command's literal words asks for help:
// a later one can belong to a run, as in cloudfield ssh <run-id> ls --help.
func helpPath(c command, args []string) (string, bool) {
	path := c.name
	for _, arg := range args {
		if isHelpFlag(arg) {
			return path, true
		}
		if len(linesFor(c.usage, path+" "+arg)) == 0 {
			return "", false
		}
		path += " " + arg
	}
	return "", false
}

func linesFor(text, path string) []string {
	var lines []string
	match := false
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, " ") {
			rest, ok := strings.CutPrefix(line, "cloudfield "+path)
			match = ok && (rest == "" || rest[0] == ' ')
		}
		if match {
			lines = append(lines, line)
		}
	}
	return lines
}

func writeHelp(w io.Writer, c command, path string, flags *flag.FlagSet) error {
	var b strings.Builder
	lines := linesFor(c.usage, path)
	if len(lines) == 0 {
		lines = linesFor(c.usage, c.name)
	}
	prefix := "usage: "
	for _, line := range lines {
		b.WriteString(prefix + line + "\n")
		prefix = "       "
	}
	if path == c.name {
		b.WriteString("\n" + c.short + "\n")
	}
	if flags != nil {
		var defaults strings.Builder
		flags.SetOutput(&defaults)
		flags.PrintDefaults()
		if defaults.Len() > 0 {
			b.WriteString("\nflags:\n" + defaults.String())
		}
	}
	if examples := linesFor(c.example, path); len(examples) > 0 {
		b.WriteString("\nexample:\n  " + strings.Join(examples, "\n  ") + "\n")
	}
	if guide := c.guides[path]; guide != "" {
		b.WriteString("\nGuide: " + guide + "\n")
	}
	_, err := io.WriteString(w, named(b.String()))
	return err
}

var commandWord = regexp.MustCompile("(^|[\\s(`])cloudfield ")

// named is help text with each command it names called by the name that
// runs this binary.
func named(text string) string {
	return commandWord.ReplaceAllString(text, "${1}"+cli.SelfCommand()+" ")
}

func parseLeadingArg(fs *flag.FlagSet, args []string) (string, error) {
	var leading string
	// A lone "-" is a positional argument (stdin), not a flag.
	if len(args) > 0 && (args[0] == "-" || !strings.HasPrefix(args[0], "-")) {
		leading, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if leading != "" && fs.NArg() == 0 {
		return leading, nil
	}
	if leading == "" && fs.NArg() == 1 {
		return fs.Arg(0), nil
	}
	return "", fmt.Errorf("expected exactly one positional argument")
}

func printHelp(w io.Writer) {
	name := cli.SelfCommand()
	_, _ = fmt.Fprintf(w, "usage: %s <command> [args]\n", name)
	if name == "cfd" && cli.SelfRunsAs("cloudfield") {
		_, _ = fmt.Fprintln(w, "cloudfield still works in place of cfd")
	}
	var b strings.Builder
	b.WriteString("\ncommands:\n")
	sorted := slices.SortedFunc(slices.Values(commands), func(a, b command) int { return strings.Compare(a.name, b.name) })
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	for _, c := range sorted {
		if c.unlisted {
			continue
		}
		_, _ = fmt.Fprintf(tw, "  %s\t%s\n", c.name, c.short)
	}
	_ = tw.Flush()
	b.WriteString("\nstart: cloudfield status shows what is set up and the next step; cloudfield <command> --help explains a command\n")
	b.WriteString("coding agents: cloudfield help agents, or https://github.com/3xDevOps/cloudfield/blob/main/docs/agents.md\n")
	_, _ = io.WriteString(w, named(b.String()))
}
