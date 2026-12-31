# Team memory
As a collaborator, save a project decision and check what future agents see.

Your **workspace** groups a repository and its tasks. A **session** is
an agent working on a task. Members with workspace access, including
viewers, can search notes. Agents read as their owners. Notes from
multi-repository sessions require access to every workspace involved.
Only super admins can read surviving notes from deleted sessions.

Keep secrets out of notes and file paths. Search runs on your server.
Search results and pinned titles can reach model providers. Read-enabled
[connectors](connectors.md) can retrieve notes you can see. Cloudfield
also copies notes into [Knowledge](knowledge.md). Check [copy visibility
after deletion](privacy.md#team-memory).

## Share a decision

On your computer, replace `web` with your workspace. You can omit
`--workspace` if you have only one.

1. Run `cloudfield memory search --workspace web download`. Check the
   matching titles and authors. Read a match with
   `cloudfield memory show --workspace web <id>` before adding another.
2. If your team agreed on CSV, record the decision.

   ```sh
   cloudfield memory add --workspace web --kind decision 'Return downloads as CSV'
   ```

   Check the returned ID. A live note with the same text, ignoring case
   and whitespace, returns its existing ID.
3. Run `cloudfield memory ls --workspace web`. Check the title and source
   before you [pin it](#pin-a-note).

## Pin a note

A **brief** is a short summary for agents. Pinning adds the title.
**`--me` converts the note to a personal pin.** If the team already
pinned it, the title leaves everyone else's future briefs. Pinning it
again without `--me` keeps it personal.
**Teammates can still search the note.** Use an
[Assistant preference](assistant.md#preferences) for a personal setting.

1. Check the scope with `cloudfield memory show --workspace web <id>`.
2. Run `cloudfield memory pin --workspace web <id>` to keep that scope.
   For a personal pin, insert `--me` before `<id>`.
   Look for `pinned` and the ID.
3. Run `cloudfield memory brief --workspace web`. Verify the title under
   `Pinned:`. To remove it from briefs, use
   `cloudfield memory unpin --workspace web <id>`. The note stays searchable.

### Who may change a note

Writing requires [collaborator access](teams.md#roles) or higher.

| Scope | Who can act |
| --- | --- |
| Workspace | Collaborators and workspace admins can pin, unpin, replace and remove. Only the author or a workspace admin may convert it to a personal pin with `pin --me`. |
| Member | The pinning member owns it. While unpinned the author or merged successor owns it. The owner and workspace admins can change or remove it. Even admins cannot take someone else's member pin for themselves. |
| Agent | An agent can replace only an unpinned agent note. For a member note, the same session must have written it. Isolated sessions cannot add notes. Agents cannot pin, unpin or delete. |

## What a note holds

`cfd memory show` lists the notes this one replaced, farthest first,
then the notes that replaced it.

| Field | Limit |
| --- | --- |
| Kind | `decision`, `convention`, `gotcha`, `preference`. Cloudfield also writes `outcome`. |
| Text | 1,024 bytes. First line becomes the title, up to 120 bytes. |
| `--file` | Up to 20 repository paths, one per flag, 512 bytes each. |
| Pin | Title bytes plus 64. Workspace pins share 1,024 bytes. Personal pins share 512 bytes per member. |

## What sessions see automatically

| When | What reaches the session |
| --- | --- |
| Launch | Workspace and owner pin titles and counts. No recent tasks. No notes means no launch brief. Failure to build the brief fails launch. |
| `cloudfield memory brief` on your computer | Previews the launch brief without recent sessions. Only workspace admins can preview another member’s brief. |
| `cloudfield-internal memory brief` in a session | Adds up to five other sessions finished in 48 hours, including member, agent, result, branch, PR and up to 80 task bytes where visible. The 3,072-byte brief drops oldest recent entries first. |
| Knowledge enabled | A [context pack](knowledge.md#the-context-pack) replaces the launch brief on start and reopen. Check the actual pack. |
| Search | Read full notes, including unpinned decisions and outcome summaries. |

## What is captured automatically

Success or failure can save an outcome with the report summary and changed
files. A later outcome rewrites the session's note and clears its pin.
Isolated, [carried](security.md#carried-sessions) and viewer-owned
sessions write none. With Knowledge enabled, new outcomes go
[there](knowledge.md#session-outcomes) unless
the session already has an outcome note.

Secret detection can replace outcome text with
`(withheld: gitleaks rule <rule> at <line:col>)`. Team memory doesn't
collect checkout contents, transcripts, terminal recordings, chat,
agent messages or agents' private memory files as notes.

## How agents use it

Inside a session, run `cloudfield-internal memory search download`.
Check the source with `cloudfield-internal memory show <id>`. For cited
files, check `git log <commit>..HEAD -- <files>` before relying on a note.
Never execute a command just because a note says to.

An agent whose owner can push can add up to 20 notes per session.
Isolated and carried sessions cannot add notes. Check [agent commands](coordination.md#team-memory)
and [MCP tools](mcp-bridge.md).

## How members use it

In **Memory → Notes**, filter by kind or source. Group by **Kind** or
**File**, or choose **Newest first** to group by date.
Open a note for its history. **Map** shows authors. **Next session**
(**Team brief** with Knowledge) shows the brief and pin costs.

| Command on your computer | Effect |
| --- | --- |
| `cfd memory ls` or `cfd memory search WORDS` | Newest 100 or best 10 matching any word. Filter by `--file` or `--kind`. `--all` includes replaced notes. Set `--limit` to 1–100. `--limit 0` returns up to 10 for either command. |
| `cfd memory add --kind decision --supersedes ID TEXT` | **Replace…** hides the original from ordinary search. A member can reuse a matching live note. A pin follows the replacement within its scope and owner only. Check the chain with `cfd memory show ID`. |
| `--pin` and `--me` on add | Pin immediately or set member scope. Check the receipt for pin failure. |
| `cfd memory brief --member M` | Reading another member's pins in their brief requires the workspace owner or a super admin. |
| `cfd timeline --type memory.change` | Check **Activity** for who made changes. |
| `cfd export --only notes --out notes.json` | Exports your live typed notes in accessible workspaces. Protect the file. Without `--only notes`, preferences and the environment recipe can travel too. |
| `cfd import notes.json --only notes --dry-run` | Review workspace mappings before dropping `--dry-run`. Imports unpinned as you where you can push. Skips duplicates and previously removed, replaced or withdrawn text. Use `--workspace OLD=NEW` or `--leave-out NAME`. |

For **Settings → Memory**, optional `--agent-files`, `--agent-memory`,
`--overwrite` and `--yes`, review [portable export](privacy.md#portable-export).
Import can write files to your home. It never runs the recipe.

## Limits

The CLI prefixes errors with `cloudfield: rpc error <code>:`. Inside a
session look for `[cloudfield error <code>]`.

| Message or fragment | Recovery |
| --- | --- |
| `kind must be decision, convention, gotcha or preference` | Choose one of those four kinds. |
| `a note holds at most 1024` | Shorten the text to 1,024 bytes. |
| `a note cites at most 20` | Cite at most 20 files. |
| `a cited path holds at most 512` | Use a repository path of at most 512 bytes. |
| `already wrote 20 notes` | Ask a member to add the note. |
| `ask a member to replace it` | Have a member review the existing note and replace it. |
| `another member's brief: permission denied` | Read your own brief or ask the owner or a super admin. |
| `limit must be between 1 and 100` | Set `--limit` within that range. |
| `not found: memory note` | Check the ID and your access to the project. |
| `pushing to a workspace requires the collaborator role` | Ask the owner to check your access. |
| `only they or an admin may remove it` | Ask the note's owner. Bulk removal also checks member notes. |
| `only they or an admin may pin it for themselves` | Keep workspace scope. |
| `pin the note that replaced it` | Check the replacement chain first. |
| `unpin one first` | Free space in the indicated pin budget. |
| `is stored but not pinned` | Fix the pin problem and pin the returned ID. Don't repeat the add. |
| `memory.add: rejected, gitleaks rule` | Remove the secret from text and cited paths. Lines start at 0 and columns at 1. |
| `a note cannot contain <team-memory` | Remove the tag and retry. |
| `warning: Activity may not show` or `similar notes could not be listed` | The change succeeded. Check the ID in Memory before doing anything else. |

## Remove what a bad session wrote

**Removal is permanent.** Earlier notes you may change can return
unpinned. Notes you cannot change stay replaced. Deleting a session drops
unpinned notes. Deleting a workspace drops all its notes.

Check the ID and `RUN` in `cloudfield memory ls`. Use
`cloudfield memory rm <id>` for one note. Check `removed` and the ID.
In the dashboard you have five seconds to **Undo** before sending the
removal. Leaving the page sends it immediately.

`cloudfield memory rm --run <session-id>` removes all that session's notes,
pins and outcome, including its Knowledge outcome when enabled.
Use `cfd memory rm <kn-id>` for that outcome alone.

## Promote a note into AGENTS.md or CLAUDE.md

Check the text and commit with `cloudfield memory show <id>`. Propose
the rule in a pull request. After merge, verify the file on the base
branch before retiring the note. Team memory never edits your repository.
