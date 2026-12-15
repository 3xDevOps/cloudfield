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
