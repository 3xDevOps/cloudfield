package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const knowledgeUsage = `usage: cloudfield knowledge <command> [--workspace <name-or-id>] [options]

Rules tell every session in their scope what it must or must not do. A
directive is a rule that expires within 24 hours. A workspace admin makes a
workspace, repository or path rule active; anyone who may push proposes one.
Put -- before text that starts with a dash. Guide: docs/knowledge.md

commands:
  ls         [--type T] [--state S] [--limit N]                 list items, newest first; --type preference lists your own
  search     [--type T] [--limit N] WORDS                       list active items matching any word, best first
  search     --sessions [--limit N] WORDS                       search sessions' success and failure reports instead
  show       ID                                                 print an item and every version of it
  write      [--scope S [--ref R]] [--directive --expires D] TEXT
                                                                write a rule: active if you may make it so, else a proposal
  propose    [--scope S [--ref R]] [--directive --expires D] TEXT
                                                                write a rule that waits for a person to make it active
  edit       --version N ID TEXT                                write the next version of a rule
  activate   --version N ID                                     make the version of a proposal you reviewed active
  supersede  [--directive --expires D] ID TEXT                  replace an active rule, such as a hold with a go
  withdraw   [--reason R] ID                                    withdraw a rule or reject a proposal, keeping its versions
  restore    ID                                                 bring back a withdrawn rule; an expired directive stays expired
  context    --session SESSION                                  print the context that session would get now, and why each line is in it`

// The knowledge command stays out of cloudfield help until Release 1 of the
// knowledge layer is on.
func init() {
	register(command{
		name:     "knowledge",
		short:    "write, approve and withdraw the rules sessions follow",
		unlisted: true,
		usage: "cloudfield knowledge ls [--workspace <name>] [--type <type>] [--state <state>] [--limit <n>]\n" +
			"cloudfield knowledge search [--workspace <name>] [--type <type>] [--sessions] [--limit <n>] <words...>\n" +
			"cloudfield knowledge show [--workspace <name>] <id>\n" +
			"cloudfield knowledge write [--workspace <name>] [--scope <scope>] [--ref <ref>] [--directive --expires <duration>] <text...>\n" +
			"cloudfield knowledge propose [--workspace <name>] [--scope <scope>] [--ref <ref>] [--directive --expires <duration>] <text...>\n" +
			"cloudfield knowledge edit [--workspace <name>] --version <n> <id> <text...>\n" +
			"cloudfield knowledge activate [--workspace <name>] --version <n> <id>\n" +
			"cloudfield knowledge supersede [--workspace <name>] [--directive --expires <duration>] <id> <text...>\n" +
			"cloudfield knowledge withdraw [--workspace <name>] [--reason <text>] <id>\n" +
			"cloudfield knowledge restore [--workspace <name>] <id>\n" +
			"cloudfield knowledge context --session <session-id>",
		example: "cloudfield knowledge write Run make lint before every push\n" +
			"cloudfield knowledge write --directive --expires 4h Hold merges to main\n" +
			"cloudfield knowledge supersede <id> Merges to main may resume\n" +
			"cloudfield knowledge activate --version 1 <id>",
		run: runKnowledge,
	})
}

func runKnowledge(args []string) error {
	if len(args) == 0 || len(args) == 1 && args[0] == "help" {
		fmt.Println(named(knowledgeUsage))
		return nil
	}
	call, err := parseKnowledge(args)
	if err != nil {
		return err
	}
	return withControl(func(c *protocol.Client) error { return call(c, os.Stdout) })
}

// parseKnowledge checks a knowledge command's arguments before anything
// dials the server.
func parseKnowledge(args []string) (memoryCall, error) {
	name := args[0]
	fs := newFlagSet("knowledge " + name)
	usage := func(err error) error { return fmt.Errorf("knowledge %s: %w\n%s", name, err, named(knowledgeUsage)) }
	if name == "context" {
		session := fs.String("session", "", "the session whose context to print")
		words, err := memoryArgs(fs, args[1:])
		switch {
		case err != nil:
			return nil, usage(err)
		case len(words) > 0 || strings.TrimSpace(*session) == "":
			return nil, usage(errors.New("context takes only --session <session-id>"))
		}
		return func(c *protocol.Client, w io.Writer) error {
			var res protocol.KnowledgeContextResult
			if err := c.Call(protocol.MethodKnowledgeContext, protocol.KnowledgeContextParams{RunID: *session}, &res); err != nil {
				return err
			}
			return printKnowledgeContext(w, res)
		}, nil
	}
	workspace := fs.String("workspace", "", "workspace ID or name (default: the only workspace)")
	// call resolves the workspace, sends method with the params params
	// builds for it, and prints the result.
	call := func(method string, params func(ws string) any, result any, print func(io.Writer) error) memoryCall {
		return func(c *protocol.Client, w io.Writer) error {
			ws, err := resolveWorkspace(c, *workspace)
			if err != nil {
				return err
			}
			if err = c.Call(method, params(ws), result); err != nil {
				return err
			}
			return print(w)
		}
	}
	var item protocol.KnowledgeItemResult
	printItem := func(w io.Writer) error { return printKnowledgeLine(w, item.Item) }
	switch name {
	case "ls", "search":
		typ := fs.String("type", "", "rule, knowledge, lesson, decision or preference")
		state, sessions := "", false
		if name == "ls" {
			fs.StringVar(&state, "state", "", "active (default), proposed, superseded, invalidated or expired")
		} else {
			fs.BoolVar(&sessions, "sessions", false, "search sessions' success and failure reports instead")
		}
		limit := fs.Int("limit", 0, "most items to list")
		words, err := memoryArgs(fs, args[1:])
		switch {
		case err != nil:
			return nil, usage(err)
		case name == "ls" && len(words) > 0:
			return nil, usage(errors.New(named("ls takes no words; use cloudfield knowledge search")))
		case name == "search" && len(words) == 0:
			return nil, usage(errors.New(named("search needs words; cloudfield knowledge ls lists the newest items")))
		}
		var res protocol.KnowledgeListResult
		print := func(w io.Writer) error { return printKnowledgeList(w, res.Items) }
		if name == "ls" {
			return call(protocol.MethodKnowledgeList, func(ws string) any {
				return protocol.KnowledgeListParams{WorkspaceID: ws, Type: *typ, State: state, Limit: *limit}
			}, &res, print), nil
		}
		return call(protocol.MethodKnowledgeSearch, func(ws string) any {
			return protocol.KnowledgeSearchParams{WorkspaceID: ws, Words: strings.Join(words, " "), Type: *typ, Sessions: sessions, Limit: *limit}
		}, &res, print), nil
	case "show", "restore", "withdraw", "activate":
		var reason string
		var version int
		switch name {
		case "withdraw":
			fs.StringVar(&reason, "reason", "", "why it is withdrawn, shown with it")
		case "activate":
			fs.IntVar(&version, "version", 0, "the version you reviewed")
		}
		id, err := memoryID(fs, args[1:])
		if err == nil && strings.TrimSpace(id) == "" {
			err = errors.New("the item ID is empty")
		}
		if err != nil {
			return nil, usage(err)
		}
		switch name {
		case "show":
			var res protocol.KnowledgeShowResult
			return call(protocol.MethodKnowledgeShow, func(ws string) any {
				return protocol.KnowledgeShowParams{WorkspaceID: ws, ID: id}
			}, &res, func(w io.Writer) error { return printKnowledgeItem(w, res) }), nil
		case "restore":
			return call(protocol.MethodKnowledgeRestore, func(ws string) any {
				return protocol.KnowledgeRestoreParams{WorkspaceID: ws, ID: id}
			}, &item, printItem), nil
		case "withdraw":
			return call(protocol.MethodKnowledgeInvalidate, func(ws string) any {
				return protocol.KnowledgeInvalidateParams{WorkspaceID: ws, ID: id, Reason: reason}
			}, &item, printItem), nil
		}
		if version <= 0 {
			return nil, usage(errors.New("--version names the version you reviewed (" + cli.SelfCommand() + " knowledge show " + id + ")"))
		}
		return call(protocol.MethodKnowledgeActivate, func(ws string) any {
			return protocol.KnowledgeActivateParams{WorkspaceID: ws, ID: id, Version: version}
		}, &item, printItem), nil
	case "write", "propose", "edit", "supersede":
		var scope, ref string
		var directive bool
		var expires time.Duration
		var version int
		if name == "write" || name == "propose" {
			fs.StringVar(&scope, "scope", "", "workspace (default), repository, path, member or run")
			fs.StringVar(&ref, "ref", "", "the repository, newline-joined path globs, member or session the scope names")
		}
		if name == "edit" {
			fs.IntVar(&version, "version", 0, "the version this edit replaces")
		} else {
			fs.BoolVar(&directive, "directive", false, "a rule that expires; needs --expires")
			fs.DurationVar(&expires, "expires", 0, "how long a directive holds, at most 24h")
		}
		words, err := memoryArgs(fs, args[1:])
		if err != nil {
			return nil, usage(err)
		}
		var id string
		if name == "edit" || name == "supersede" {
			if len(words) == 0 || strings.TrimSpace(words[0]) == "" {
				return nil, usage(errors.New("expected an item ID, then the text"))
			}
			id, words = words[0], words[1:]
		}
		text := strings.Join(words, " ")
		if strings.TrimSpace(text) == "" {
			return nil, usage(errors.New("the rule text is required"))
		}
		var until *time.Time
		given := false
		fs.Visit(func(f *flag.Flag) { given = given || f.Name == "expires" })
		if given {
			t := time.Now().Add(expires).UTC()
			until = &t
		}
		switch name {
		case "supersede":
			var res protocol.KnowledgeSupersedeResult
			return call(protocol.MethodKnowledgeSupersede, func(ws string) any {
				return protocol.KnowledgeSupersedeParams{WorkspaceID: ws, ID: id, Text: text, Directive: directive, ExpiresAt: until}
			}, &res, func(w io.Writer) error {
				if err := printKnowledgeLine(w, res.Item); err != nil {
					return err
				}
				return printKnowledgeLine(w, res.Superseded)
			}), nil
		case "edit":
			if version <= 0 {
				return nil, usage(errors.New("--version names the version this edit replaces (" + cli.SelfCommand() + " knowledge show " + id + ")"))
			}
		}
		method := protocol.MethodKnowledgeWrite
		if name == "propose" {
			method = protocol.MethodKnowledgePropose
		}
		return call(method, func(ws string) any {
			return protocol.KnowledgeWriteParams{WorkspaceID: ws, ID: id, ExpectedVersion: version, Type: "rule", Text: text,
				Scope: scope, ScopeRef: ref, Directive: directive, ExpiresAt: until}
		}, &item, printItem), nil
	}
	return nil, fmt.Errorf("unknown knowledge command %q\n%s", name, named(knowledgeUsage))
}

// printKnowledgeLine prints one item as "id vN type state: title".
func printKnowledgeLine(w io.Writer, item protocol.KnowledgeItem) error {
	_, err := fmt.Fprintf(w, "%s v%d %s %s: %s\n", item.ID, item.Version, knowledgeKind(item), knowledgeState(item), printable(cmp.Or(item.Title, firstLine(item.Body))))
	return err
}

func printKnowledgeList(w io.Writer, items []protocol.KnowledgeItem) error {
	if len(items) == 0 {
		_, err := fmt.Fprintln(w, "no items")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tVERSION\tTYPE\tSTATE\tSCOPE\tTITLE")
	for _, item := range items {
		_, _ = fmt.Fprintf(tw, "%s\tv%d\t%s\t%s\t%s\t%s\n", item.ID, item.Version, knowledgeKind(item), knowledgeState(item),
			printable(strings.TrimSuffix(item.Scope+" "+strings.ReplaceAll(item.ScopeRef, "\n", ","), " ")), printable(cmp.Or(item.Title, firstLine(item.Body))))
	}
	return tw.Flush()
}

func printKnowledgeItem(w io.Writer, res protocol.KnowledgeShowResult) error {
	item := res.Item
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "%s v%d %s, %s, trust %s\n", item.ID, item.Version, knowledgeKind(item), knowledgeState(item), cmp.Or(item.Trust, "-"))
	field := func(name, value string) {
		if value != "" {
			_, _ = fmt.Fprintf(tw, "%s:\t%s\n", name, printable(value))
		}
	}
	field("Scope", strings.TrimSuffix(item.Scope+" "+strings.ReplaceAll(item.ScopeRef, "\n", ", "), " "))
	if item.ExpiresAt != nil {
		field("Expires", *item.ExpiresAt)
	}
	field("Answers for it", item.OwnerID)
	field("Approved by", item.ApprovedBy)
	field("Replaced by", item.SupersededBy)
	field("Changed by", item.StateBy)
	field("Reason", item.StateReason)
	field("Created", item.CreatedAt)
	if err := tw.Flush(); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "\n%s\n", printableLines(item.Body)); err != nil {
		return err
	}
	for i := len(res.Versions) - 2; i >= 0; i-- {
		v := res.Versions[i]
		by := cmp.Or(v.AuthorID, "-")
		if v.RunID != "" {
			by += " in " + v.RunID
		}
		if _, err := fmt.Fprintf(w, "\nv%d by %s at %s:\n%s\n", v.Version, by, v.CreatedAt, printableLines(v.Body)); err != nil {
			return err
		}
	}
	return nil
}

// printKnowledgeContext prints a pack as a session would read it, its
// line breaks and tabs kept, then why each item or session is in it.
func printKnowledgeContext(w io.Writer, res protocol.KnowledgeContextResult) error {
	text := strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return ' '
		}
		return r
	}, res.Text)
	if _, err := fmt.Fprintf(w, "%s\n", text); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tVERSION\tBLOCK\tSHOWN\tWHY")
	for _, l := range res.Lines {
		version := "-"
		if l.Version > 0 {
			version = "v" + strconv.Itoa(l.Version)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", printable(l.ID), version, l.Block, l.Shown, printable(l.Why))
	}
	return tw.Flush()
}

func knowledgeKind(item protocol.KnowledgeItem) string {
	if item.Directive {
		return "directive"
	}
	return item.Type
}

func knowledgeState(item protocol.KnowledgeItem) string {
	if item.PinnedAt != nil {
		return item.State + ", pinned"
	}
	return item.State
}

func printableLines(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, line := range lines {
		lines[i] = printable(line)
	}
	return strings.Join(lines, "\n")
}
