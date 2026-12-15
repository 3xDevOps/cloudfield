# What the Assistant does on a card

## Checkouts

With `-assistant-actions` on, the Assistant changes a session's checkout
through the tool `aether_checkout_change`. A session's checkout is the git
working tree the session's agent works in. Every call is a card you approve;
nothing runs before you tap **Approve**.

| Action | Takes | The card shows |
|---|---|---|
| `write` | `path`, and `edits` (each `old` text found exactly once) for an existing file or `content` for a new one | The whole unified diff the server made |
| `rename` | `path`, `to` | Both paths |
| `remove` | `paths`, at most 200 files | Each file's path, size and SHA-256 |
| `commit` | `paths` (at most 50), `message` (at most 4096 bytes) | The message whole, each file and its change, the branch and head |
| `push` | `target`: `remote`, `repository`, `head_branch` | The head and every commit the push adds, at most 50 |

The card pins what it shows: the SHA-256 of every file it lists, the branch
head of a commit or push, and the commits a push adds. If any of them
changes before the card runs, nothing runs and the card says which changed,
for example `Not run: a.txt changed after this card was made.`

The Assistant does not:

- change a workspace base; `run_id` is required.
- upload or edit a binary file. Upload it in the Files tab.
- make an edit whose diff is over 32 KiB or 600 lines, or that leaves the
  file over 1 MiB. Make it in the Files tab.
- change a credential file, such as `.env`, `*.key` or anything under `.ssh`.
- push to the workspace's base branch or to the destination repository's
  default branch, read from the destination when the card is made and again
  when it runs. Open a pull request instead.

## Templates and schedules

The tool `aether_workspace_admin` takes an `action` and `params`, the fields
of the method the action calls:

| Action | Method | Who may ask |
|---|---|---|
| `template_save` | `template.save` | A workspace admin |
| `template_delete` | `template.delete` | A workspace admin |
| `schedule_save` | `schedule.save` | A member who may launch; replacing another member's schedule needs a workspace admin |
| `schedule_delete` | `schedule.delete` | The schedule's creator or a workspace admin |
| `note_remove` | `memory.rm` with `id` | A member who may push; one team note at a time |

A field the method does not take refuses the call before any card.

A schedule card shows when the schedule runs and its next run, the
template's whole task, its agent, the workspace, and who may change the
template. A schedule starts a session on its own at each time, with no
further card, as you, and each run uses the template as it is saved at that
run. Your role is read again at every run.

The template save and delete cards list the template's schedule and the
member it runs as. Deleting a template deletes its schedule with it.

A card reads its facts again when you approve it: the template's version,
its schedule, your role in the workspace and a removed note's text. If one
changed, nothing runs and the card names it.
