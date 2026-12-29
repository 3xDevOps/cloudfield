package coordcli

import (
	"context"
	"flag"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// knowledgeUsage is not in the top-level help or the skill until Release 1
// of the knowledge layer is on.
const knowledgeUsage = `usage: cloudfield-internal knowledge <list|search|show|propose> [options]

Rules tell every session in their scope what it must or must not do. A rule
you propose waits for a person to make it active; until then members who
read the workspace see it, and no other session does.

Commands:
  list [--type <type>] [--state <state>]   list items, newest first
  search [--type <type>] <words>           list active items matching any word
  search --sessions <words>                search sessions' success and failure reports
  show <id>                                print an item and its versions
  propose [--scope run|member|workspace|repository|path] [--ref <ref>]
          [--directive --expires <duration>] <text>
                                           propose a rule, or a directive that
                                           expires within 24 hours

Output is the v3 JSON envelope.
`

func knowledgeCommand(ctx context.Context, socket string, args []string) (any, error) {
	if len(args) == 0 {
		return nil, usageError("knowledge requires a subcommand: list, search, show or propose")
	}
	fs := newFlags("knowledge " + args[0])
	switch args[0] {
	case "list", "search":
		typ := fs.String("type", "", "rule, knowledge, lesson or decision")
		var state string
		var sessions bool
		if args[0] == "list" {
			fs.StringVar(&state, "state", "", "active (default), proposed, superseded, invalidated or expired")
		} else {
			fs.BoolVar(&sessions, "sessions", false, "search sessions' success and failure reports instead")
		}
		words, err := memoryArgs(fs, args[1:])
		if err != nil {
			return nil, err
		}
		var out protocol.KnowledgeListResult
		if args[0] == "list" {
			if len(words) > 0 {
				return nil, usageError("knowledge list takes no words; use knowledge search")
			}
			err = coordtransport.Call(ctx, socket, protocol.MethodKnowledgeList, protocol.KnowledgeListParams{Type: *typ, State: state}, &out)
			return out, err
		}
		err = coordtransport.Call(ctx, socket, protocol.MethodKnowledgeSearch, protocol.KnowledgeSearchParams{Words: strings.Join(words, " "), Type: *typ, Sessions: sessions}, &out)
		return out, err
	case "show":
		if err := parseFlags(fs, args[1:]); err != nil {
			return nil, err
		}
		if fs.NArg() != 1 {
			return nil, usageError("knowledge show takes one item ID")
		}
		var out protocol.KnowledgeShowResult
		err := coordtransport.Call(ctx, socket, protocol.MethodKnowledgeShow, protocol.KnowledgeShowParams{ID: fs.Arg(0)}, &out)
		return out, err
	case "propose":
		p := protocol.KnowledgeWriteParams{Type: "rule"}
		fs.StringVar(&p.Scope, "scope", "", "run, member, workspace (default), repository or path")
		fs.StringVar(&p.ScopeRef, "ref", "", "the repository or newline-joined path globs the scope names")
		fs.BoolVar(&p.Directive, "directive", false, "a rule that expires; needs --expires")
		expires := fs.Duration("expires", 0, "how long a directive holds, at most 24h")
		words, err := memoryArgs(fs, args[1:])
		if err != nil {
			return nil, err
		}
		if p.Text = strings.Join(words, " "); strings.TrimSpace(p.Text) == "" {
			return nil, usageError("knowledge propose: the rule text is required")
		}
		given := false
		fs.Visit(func(f *flag.Flag) { given = given || f.Name == "expires" })
		if given {
			t := time.Now().Add(*expires).UTC()
			p.ExpiresAt = &t
		}
		var out protocol.KnowledgeItemResult
		err = coordtransport.Call(ctx, socket, protocol.MethodKnowledgePropose, p, &out)
		return out, err
	}
	return nil, usageError("unknown knowledge command: " + args[0])
}
