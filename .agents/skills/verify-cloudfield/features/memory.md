# Team memory

Members and sessions keep short notes per workspace. A note is searchable at once; pinned titles go into the team brief for the workspace or the pinning member.

## Sub-features

- `memory-add` adds a note with a kind, from the Memory page or `cloudfield memory add`.
- `memory-search` finds notes by words, from the page's search or `cloudfield memory search`.
- `memory-pin` pins a note for the workspace or for yourself, from the add form, a note row, the note details or `cloudfield memory pin`.
- `memory-brief` shows the team brief in `Next session` (`Team brief` with knowledge enabled) or `cloudfield memory brief`.

## How to get to it (user POV)

- Desktop: `navigation "Main navigation"` > button `Memory` (exact), or `&page=memory`. Shown only when the server offers `memory.search`.
- Phone: `navigation "Main navigation"` > button `More pages` opens dialog `More`; its button `Memory` (exact).
- In `Memory view` choose `Notes` for search and filters, or `Map` to `Search map` and cluster by `Kind` or `Topic and file`. Select a note to read it.
- Add: button `Add note` opens dialog `New note`. Use the radio group (phone combobox) `Kind` (`Decision`, `Convention`, `Gotcha`, `Preference`), fields `Title` and `Details`, checkboxes `Only for my sessions' briefs` and `Pin`, button `Add note`.
- Search in `Notes` with `Search notes`. The `Show` group offers `All`, `Pinned` and `Superseded`. Allow for counts with `/^Pinned/`. Use `Filter` for sources. `Clear search` keeps the filter. `Clear filters` resets an empty result.
- On a row, choose `Pin for every new session` (workspace note), `Pin for your new sessions` (member note) or `Unpin`.
- Open the title for note details. Choose `Pin for me only` directly on your member note. On a shared note, choose `Pin`. On your own shared note, `More ways to pin` also offers `Pin for me only`. Once pinned, choose `Unpin` to undo it.
- In note details choose `Replace…`, then `Replace note` in the dialog. Find the old note under `Show` → `Superseded` with a `Superseded` badge. `Remove` shows `Note removed` with `Undo`.
- Other entry points: `Cancel` in the add form, Ctrl/Cmd+Enter to add, `cloudfield memory rm <note-id>`.
- In `Memory view` select `Next session` or `Team brief`, then `Exact text` under `Show the brief`. Read region `Brief`.
- Terminal: `cloudfield memory add --kind decision|convention|gotcha|preference [--pin] [--me] <text>`, `cloudfield memory search <words>`, `cloudfield memory ls`, `cloudfield memory show <note-id>`, `cloudfield memory pin [--me] <note-id>`, `cloudfield memory unpin <note-id>`, `cloudfield memory rm <note-id>`, `cloudfield memory brief`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). Memory needs no agent session. Helper launch requires Docker.

- **Add from the page.** Click `Memory` → `Add note`. In `New note` choose `Convention` (radio on desktop, combobox on phone). Set `Title` to `Use bun in web/; never npm.` and `Details` to `The lockfile is bun.lock.` Check `Pin` and submit with `Add note`. In `Notes` find the article by title and check for `Unpin`.
- **Brief.** Choose `Exact text` as above. The `Brief` region contains a line matching `- note-\w+ convention \(.+\): Use bun in web/; never npm.` Second view: `rpc('memory.brief', { workspace_id })` answers `text` equal to the displayed brief.
- **Add from the CLI.** `$H cli <run> -- cloudfield memory add --kind gotcha "Run make build before the e2e suite."` prints `added note-<id>; searchable now, in briefs once pinned: cloudfield memory pin note-<id>`.
- **Search.** `$H cli <run> -- cloudfield memory search build` prints the header `ID KIND SOURCE BY RUN AGE PINNED TITLE` and the note with `PINNED -`. On the page, choose radio `Notes`, fill searchbox `Search notes` with `build`; `list "Notes"` shows an `article` with that title (the search waits 250 ms after typing).
- **Pin from the CLI.** `$H cli <run> -- cloudfield memory pin note-<id>` prints `pinned note-<id>: every new session's brief lists it`; `memory search` now shows `for the workspace` under `PINNED`, and `cloudfield memory brief` lists it.
- **Pin from a row.** Both notes are pinned by now, so first add an unpinned one: `$H cli <run> -- cloudfield memory add --kind decision "Keep the CLI output stable."`. Use `Clear search` first: `build` does not match this note. Wait for its title. Click or tap `Pin for every new session` on its row; the row then offers `Unpin`, and `rpc('memory.brief', { workspace_id })` lists the note under `Pinned:`. To exercise the details instead, start with an unpinned note and tap its title and then `Pin`; the details then offer `Unpin`.
- **Replace and remove (desktop).** Open that note, choose `Replace…`, change `Title` in dialog `Replace note` and submit. Under `Show` → `Superseded` check the old note's badge. Return to `All`, open the CLI's `gotcha` note and click `Remove`. Click `Undo` in the `Note removed` toast and check that the row returns. `cloudfield memory ls` lists the replacement and not the old note. `cloudfield memory show <note-id>` prints the kind, `Author:`, `Created:` and the body, and `Pinned:` only for a pinned note (cmd/cloudfield/memory.go): the `gotcha` note, or the replacement, which takes over the old note's pin (`SupersedeMemory`, internal/store/memory.go). The old note prints `Replaced by: <replacement-id>` and `Invalid since:` instead.
- **Proof.** `shot` the list and the open brief; keep the `memory.brief` answer with `note`; the CLI calls are in `cli-transcript.txt`.

## Gotchas

- A new pin does not rewrite a running session's launch context. A fresh brief lookup can see it.
- `Typed by <who>`, an agent's note, `Session report` and an attributed answer describe source. In details, `Pinned` marks a workspace pin and `Pinned for <who>` a member pin. The add form's `Pin` without `Only for my sessions' briefs` pins for the workspace: `cloudfield memory search` shows `for the workspace` under `PINNED`.
- `cloudfield memory add` also prints `Similar notes:` and a table when the text resembles an existing note.
- Notes are limited to 1024 bytes and a 120-byte title; text flagged by the scanner is rejected.
- Phone: use taps. `Pin` and `Unpin` are on the row; `Replace…` and `Remove` are in note details.
