# Team memory

Members and sessions keep short notes per workspace. A note is searchable at once; a pinned note also goes into the brief every new session receives at launch, for the whole workspace or only for the pinning member's sessions.

## Sub-features

- `memory-add` adds a note with a kind, from the Memory page or `cloudfield memory add`.
- `memory-search` finds notes by words, from the page's search or `cloudfield memory search`.
- `memory-pin` pins a note for the workspace or for yourself, from the add form, a note row, the note dialog or `cloudfield memory pin`.
- `memory-brief` shows exactly what a new session receives, in `Brief` or `cloudfield memory brief`.

## How to get to it (user POV)

- Desktop: `navigation "Main navigation"` > button `Memory` (exact), or `&page=memory`. Shown only when the server offers `memory.search`.
- Phone: `navigation "Main navigation"` > button `More pages` opens dialog `More`; its button `Memory` (exact).
- Add: button `Add note` opens region `Add a note`: radiogroup `Kind` (`Decision`, `Convention`, `Gotcha`, `Preference`), textbox `Note` (exact; the first line is the title), checkboxes `Only for my sessions' briefs` and `Pin`, button `Add note`.
- Search: button `Search notes` opens searchbox `Search notes`; filters in radiogroup `Show`, whose radios are named with a count (`All 1`, `Pinned 1`, `Agent notes 0`, `Outcomes 0`, `Answers 0`) except `Superseded`, so match them with `/^Pinned/`.
- Pin from a row: button `Pin for every new session` (workspace note), `Pin for your new sessions` (member note) or `Unpin`, visible on hover or focus. On a touch screen, tap the note's title to open its dialog: `Remove`, `Replace…`, then `Pin for me only` and `Pin`, or `Unpin` once pinned.
- Replace and remove from a row (hover or focus): `Replace` opens region `Replace note-<id>` (`Replacing “<title>”. The old note stays in history as Superseded.`) with button `Replace note`; the old note then shows under `Show` > `Superseded` with a `Superseded` badge. `Remove` shows `Removed “<title>”` with button `Undo`.
- Not yet driven: `Cancel` in the add form, Ctrl/Cmd+Enter to add, `cloudfield memory rm <note-id>`.
- Brief: button starting `Brief` opens region `Brief`.
- Terminal: `cloudfield memory add --kind decision|convention|gotcha|preference [--pin] [--me] <text>`, `cloudfield memory search <words>`, `cloudfield memory ls`, `cloudfield memory show <note-id>`, `cloudfield memory pin [--me] <note-id>`, `cloudfield memory unpin <note-id>`, `cloudfield memory rm <note-id>`, `cloudfield memory brief`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). Memory needs no session and no Docker.

- **Add from the page.** Click `Memory`, `Add note`; in region `Add a note` pick radio `Convention`, fill `Note` with `Use bun in web/; never npm.\nThe lockfile is bun.lock.`, check `Pin`, click `Add note`. The form hides; `list "Notes"` has an `article` with the title showing `Pinned by you`, `Convention` and `Member note`.
- **Brief.** Click the `Brief` button. `region "Brief"` `pre` contains a line matching `- note-\w+ convention \(.+\): Use bun in web/; never npm.` Second view: `rpc('memory.brief', { workspace_id })` answers `text` equal to the `pre` text.
- **Add from the CLI.** `$H cli <run> -- cloudfield memory add --kind gotcha "Run make build before the e2e suite."` prints `added note-<id>; searchable now, in briefs once pinned: aether memory pin note-<id>`.
- **Search.** `$H cli <run> -- cloudfield memory search build` prints the header `ID KIND SOURCE BY RUN AGE PINNED TITLE` and the note with `PINNED -`. On the page, click `Search notes`, fill searchbox `Search notes` with `build`; `list "Notes"` shows an `article` with that title (the search waits 250 ms after typing).
- **Pin from the CLI.** `$H cli <run> -- cloudfield memory pin note-<id>` prints `pinned note-<id>: every new session's brief lists it`; `memory search` now shows `for the workspace` under `PINNED`, and `cloudfield memory brief` lists it.
- **Pin from a row.** Both notes are pinned by now, so first add an unpinned one: `$H cli <run> -- cloudfield memory add --kind decision "Keep the CLI output stable."`. Close the search (`Close search`) first: the list refreshes with the open search words (web/src/routes/memory/use-notes.ts), and `build` does not match this note. It then shows in the list within seconds. Hover that note's `article` in `list "Notes"` and click its `Pin for every new session`; the row then offers `Unpin`, and `rpc('memory.brief', { workspace_id })` lists the note under `Pinned:`. On a phone, tap the note's title and, in its dialog, `Pin`; the dialog then offers `Unpin`.
- **Replace and remove (desktop).** Hover that note's row, click `Replace`, fill textbox `Note` in region `/^Replace note-/` and click `Replace note`; radio `/^Superseded/` in `Show` lists the old note with badge `Superseded` (on a fresh instance it is the only note there). Pick radio `/^All/` again, hover the row of the CLI's `gotcha` note, click `Remove`: `Removed “` and `Undo` show; `Undo` brings the row back. `cloudfield memory ls` lists the replacement and not the old note. `cloudfield memory show <note-id>` prints the kind, `Author:`, `Created:` and the body, and `Pinned:` only for a pinned note (cmd/aether/memory.go): the `gotcha` note, or the replacement, which takes over the old note's pin (`SupersedeMemory`, internal/store/memory.go). The old note prints `Replaced by: <replacement-id>` and `Invalid since:` instead.
- **Proof.** `shot` the list and the open brief; keep the `memory.brief` answer with `note`; the CLI calls are in `cli-transcript.txt`.

## Gotchas

- Briefs go to new sessions only, once at launch; a running session does not see a new pin.
- `Member note` names who wrote the note (source `member`, against `Agent note`, `Session report`, `Answer`), not its pin scope. The scope is in the pin badge: `Pinned by <who>` is a workspace pin, `Pinned for <who>` a pin for that member only. The add form's `Pin` without `Only for my sessions' briefs` pins for the workspace: `cloudfield memory search` shows `for the workspace` under `PINNED`.
- `cloudfield memory add` also prints `Similar notes:` and a table when the text resembles an existing note.
- Row pin buttons are invisible until hover or focus and hidden on touch screens.
- The add hint names `aether memory pin`; people type `cloudfield memory pin` (a product fault reported separately, cmd/aether/memory.go:384).
- Notes are limited to 1024 bytes and a 120-byte title; text that looks like a secret is rejected.
- Phone: add, Brief, search, the CLI and pin from the note dialog were driven at `--viewport phone` with taps. The row's `Pin …`, `Replace` and `Remove` buttons are hidden on a touch screen (`coarse:hidden`), so they are unreachable there; the note dialog's `Remove` and `Replace…` were seen, not driven.
