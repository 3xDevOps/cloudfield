package coordcli

import (
	"context"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const copyUsage = `usage: cloudfield-internal copy add <name> [--branch <branch>]
       cloudfield-internal copy list
       cloudfield-internal copy remove <name> [--discard]

A copy is a second working copy of this project for parallel work, with
everything installed: every file, ignored ones and .git included, storing
only what changes. add makes it in <project>-copies/<name>, such as
/workspace-copies/<name>, named with a-z, 0-9 and - (at most 32), on a new
branch, <current branch>-<name> unless --branch names one; the project
must not have it and no other copy be on it. list shows each copy's
branch, head, uncommitted files and own_bytes, or why it is broken.
remove refuses uncommitted files, and work in the copy's linked worktrees
or submodules, unless --discard, then gives the project every commit of
the copy's own repository that origin has not (branches, a detached HEAD,
stash entries, tags), each as the project's branch of that name or as
refs/cloudfield/copies/<name>/<what>; the result names each. The end of
the session commits each copy's files and keeps its commits the same way.
A call its 2-minute limit cuts off may still finish: copy list shows it.

At a copy's path npm, cargo and git work unchanged; go rebuilds only the
copy's own packages. A Python venv's console scripts and activate name the
project's path: run .venv/bin/python or python -m <module>, or replace the
old path in .venv/bin/* and .venv/pyvenv.cfg. A CMake build folder builds
the project's sources until rm build/CMakeCache.txt && cmake -S . -B build.
`

func copyCommand(ctx context.Context, socket string, args []string) (any, error) {
	if len(args) == 0 {
		return nil, usageError("copy requires a subcommand: add, list or remove")
	}
	fs := newFlags("copy " + args[0])
	name, rest := "", args[1:]
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		name, rest = rest[0], rest[1:]
	}
	switch args[0] {
	case "add":
		branch := fs.String("branch", "", "the copy's new branch")
		if err := parseFlags(fs, rest); err != nil {
			return nil, err
		}
		if name == "" || fs.NArg() != 0 {
			return nil, usageError("copy add requires one name, such as review")
		}
		var out protocol.RunCopy
		err := coordtransport.Call(ctx, socket, protocol.MethodRunCopyAdd, protocol.RunCopyAddParams{Name: name, Branch: *branch}, &out)
		return out, err
	case "list":
		if err := parseFlags(fs, rest); err != nil {
			return nil, err
		}
		if name != "" || fs.NArg() != 0 {
			return nil, usageError("copy list takes no arguments")
		}
		var out protocol.RunCopyListResult
		err := coordtransport.Call(ctx, socket, protocol.MethodRunCopyList, nil, &out)
		return out, err
	case "remove":
		discard := fs.Bool("discard", false, "drop the copy's uncommitted files")
		if err := parseFlags(fs, rest); err != nil {
			return nil, err
		}
		if name == "" || fs.NArg() != 0 {
			return nil, usageError("copy remove requires one name")
		}
		var out protocol.RunCopyRemoveResult
		err := coordtransport.Call(ctx, socket, protocol.MethodRunCopyRemove, protocol.RunCopyRemoveParams{Name: name, Discard: *discard}, &out)
		return out, err
	}
	return nil, usageError("copy has no subcommand " + args[0] + ": use add, list or remove")
}
