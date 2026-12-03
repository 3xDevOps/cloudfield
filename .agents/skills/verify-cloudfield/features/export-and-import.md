# Export and import

A member writes one JSON file of their own preferences and the team-memory notes they typed, from the CLI or Settings → Memory, and adds such a file's items as their own on the same or another server, always after a preview of what each item would do. Nothing is written until the member confirms; items already there are skipped.

## Sub-features

- `export-cli` writes the file with `cloudfield export`; `--dry-run` previews, `--only` narrows, `--out` names the file, an existing file is never replaced.
- `import-cli` previews and imports with `cloudfield import <file>`: `--dry-run`, `--yes`, `--only`, `--workspace old=new`; a second import skips every item.
- `export-dashboard` shows the Export dialog with counts and downloads the file.
- `import-dashboard` shows the Import dialog's preview (`New`, `Already here`, `Left out`), maps workspace names, imports, shows the result and labels imported preferences `Imported`.

## How to get to it (user POV)

- Dashboard: `&page=settings&id=memory` (Settings → Memory), region `Export and import` with buttons `Export…` and `Import…`. Shown when the server offers `member.export`.
- Export: dialog `Export`: list `Sections` with checkboxes `Preferences` and `Your team-memory notes`, each row with its count (`2 preferences`, `1 note in 1 workspace`); text `Never included: ...` and `Secret scan: gitleaks <version>, 0 items left out.`; the line `cloudfield-export-<YYYY-MM-DD>.json · <size>`; buttons `Cancel` and `Download`. After the download the section shows a `status`: `Saved <name> (<size>). ...` and, on its own line, `SHA-256 <hex>` with the button `Copy the SHA-256`.
- Import: `Import…` opens the browser's file chooser (a hidden input labelled `Export file to import`). Dialog `Import`: list `Workspaces in the file` with one combobox per unmatched name (accessible name holds `"<name>"`; options are your workspaces and `Leave its items out`; a name two of your workspaces share reads `<name> · <base branch> · Owner: <name or you>`, with origin and id on a second line); lists `Preferences` and `Team-memory notes`, each row ending `New`, `Already here` or `Left out` with its reason (`Already here` rows show no reason), 20 rows a list before `Show <n> more of <m> not shown`; button `Import <n> item(s)` or, when nothing is new, the text `Nothing new: every item is already here.` and button `Close`. After Import the dialog is named `Imported` and says `Added <n> preference(s) and <n> note(s).`; rows read `Added`. The preference list (`list "Preferences"`) then shows `Imported` on each imported row.
- Terminal: `cloudfield export [--out <file>] [--only preferences|notes] [--dry-run]`, `cloudfield import <file> [--only ...] [--workspace <old=new>]... [--dry-run] [--yes]`.
- Second views: `cloudfield memory ls`, `cloudfield memory search <words>`; `rpc('preference.list', { include_disabled: true })` (each item has `source`, `import` for imported ones); `rpc('audit.list')` (entries `member.export` and `member.import`, target the file's SHA-256). `cli` does not allow `cloudfield audit`; use `rpc`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). Export and import need no session and no Docker sandbox.
- Files: every path `export` and `import` take is a file directly in `<run>/files/` (SKILL.md, "Files"). Give a bare name; `export` needs `--out` unless `--dry-run`.
- There is no `cloudfield preference` command: add preferences with `rpc('preference.add', { text, workspace_id? })` in a drive (setup, not the journey). Add notes with `$H cli <run> -- cloudfield memory add --kind convention "<text>"`.
- The import onto a second server needs a second run: `$H launch` again (two runs side by side pass the launch check; SKILL.md, "The hard rule").

- **Dashboard, both viewports.** `$H drive <run> $(dirname $H)/drives/export-import.ts`, then the same with `--viewport phone`, drives every dashboard bullet below with stamped texts, so a re-run on the same instance tells its own items apart.
- **Export dialog.** Click `Export…`; dialog `Export` counts both sections and names what is never included.
- **Download.** Click `Download` while waiting for Playwright's `download` event; `download.saveAs(file('<name>'))`. The dialog closes and the section's `status` holds the file's SHA-256. Second view: `rpc('audit.list')` has a `member.export` entry with `outcome: 'ok'` and `target` that SHA-256 (see Gotchas for `via`).
- **Import the same file.** Click `Import…` while waiting for the `filechooser` event and `chooser.setFiles(file('<name>'))`. Dialog `Import` reads `Nothing new: every item is already here.`, both lists show `Already here` (match `/already here/i`), and there is no `Import` button; `Close`. `preference.list` does not grow.
- **Import a prepared file.** The drive writes a file in `files/` (format `cloudfield-export`, version 1) with one preference already kept, one new preference for workspace `old-project` (off), one note for `old-project` and one for `docs`. In `Workspaces in the file` pick `project` for `"old-project"` and `Leave its items out` for `"docs"`. The new preference row shows `New` and `Off`, the kept one `Already here`, the `docs` note `Left out` with `no workspace named "docs" that you reach`. Click `Import 2 items`: dialog `Imported` says `Added 1 preference and 1 note.`; `Close`; the new preference's row shows `Imported`.
- **Dashboard second views.** `preference.list` has the new preference with `source: 'import'`, `enabled: false`, `workspace_id` of `project`; `cloudfield memory search Docker` lists the note; `audit.list` has a `member.import` entry with the prepared file's SHA-256.
- **CLI export.** `$H cli <run> -- cloudfield export --dry-run` prints `preferences          2`, `notes                2 in 1 workspace (typed by you)`, `never included       agent logins, tokens, signing keys, workspace secrets, notes other members wrote`, `secret scan          gitleaks 8.30.1: 0 items left out` and `would write cloudfield-export-<date>.json (<n> bytes); --dry-run wrote nothing`. `$H cli <run> -- cloudfield export --out a.json` prints the same lines, then `wrote <run>/files/a.json (<n> bytes)` and `sha256 <hex>`. The same again exits 1 with `aether: <run>/files/a.json already exists; name another file with --out`. `export --only notes --out notes.json` has no `preferences` line.
- **Move to run B.** `$H copy-file <run-A> a.json <run-B>` prints `copied <run-A>/files/a.json to <run-B>/files/a.json`; again, it refuses with `EEXIST`.
- **CLI import on B.** `$H cli <run-B> -- cloudfield import a.json --dry-run` prints `from: exported <date>, format 1, sha256 <hex>`, one line per item (`preference 1   would add   ... (in project)`, `note 1   would add to project   convention: ...`), `Imported notes are yours, unpinned, and readable by everyone in their workspace.` and `nothing was imported`. Without `--dry-run` and `--yes` it prints the preview and exits 1: `aether: --yes is required without a terminal, since cloudfield import adds these items as yours: cloudfield import --yes <file>; nothing was imported`. With `--yes` it prints the preview, then `preference 1   added ...`, `note 1   added to project ...`. A second `import a.json --yes` prints `would skip: already saved` (preferences) or `would skip: already a note` (notes) for every item and `nothing was imported`, exit 0.
- **Mapping and narrowing.** Copy the file with `"workspace": "project"` changed to `"old-project"` into `<run>/files/` (for example `sed` into `renamed.json`). `import renamed.json --dry-run` shows `would leave out: no workspace named "old-project" that you reach` for those items; `import renamed.json --only preferences --workspace old-project=project --dry-run` lists only the preferences, `(in project)`.
- **CLI second views on B.** `cloudfield memory ls` lists the imported notes; a drive's `rpc('preference.list', { include_disabled: true })` lists the preferences with `source: 'import'`, and `rpc('audit.list')` the `member.import` entries.
- **Proof.** The drive shoots `section`, `export-dialog`, `export-saved`, `reimport-already-here`, `import-preview`, `import-result`, `imported-label`; `values.json` holds the export's SHA-256 and counts, the imported preference, the memory search output and the audit entries. `cli-transcript.txt` holds the CLI calls with their rebuilt arguments, and `cleanup` keeps the files in the evidence directory's `files/`.

## Gotchas

- **Unreached: the `Import <n> items? [y/N]` prompt of `cloudfield import`.** Precondition missing: a terminal. `cli` runs the CLI with no terminal on stdin, so `import` without `--yes` refuses (`--yes is required without a terminal`). The recipe uses `--dry-run`, then `--yes`. Report the prompt unreached.
- The CLI's default output path (`cloudfield-export-<date>.json` in the working directory) is not reachable through `cli`, by design: the working directory is the test clone. Only `export --dry-run` shows the default name.
- The second server is a second run on the same machine and Docker daemon, not another host: both runs share the networks `aether-agents` and `aether-egress`, and the file moves by `copy-file`, not by a person's download and upload across machines. Workspace `project` exists on both, so names match without `--workspace` unless the file is changed.
- One member only: importing someone else's file, and the rule that a member exports only their own, are not exercised. Notes another member wrote never appear.
- `busybox:1.36` and no edge: nothing here depends on either, but the dashboard is the loopback gateway, not the desktop app or the edge.
- Export never includes secrets; a text gitleaks flags is left out (`left out  <item>: secret detected at ...`). Do not put credential-shaped text in test data to show it unless the journey is about that.
- Radix selects: tap or click the combobox, then the option in the page (`page.getByRole('option')`), not in the dialog.
- `audit.list` entries for the dashboard's export and import read `via: 'cli'` on this instance, the same as the CLI's, so `via` does not tell the two apart here; the drive does not assert it. Each dialog preview (a dry run) is an entry too: export dry runs have no `target`, import previews carry the file's SHA-256.
- The CLI's errors start `aether:`, not `cloudfield:` (the name sweep has not reached them on this branch).
- Driven on 2026-12-03 at load average 12-36 on 8 CPUs: each viewport of the drive passed in about 30 s; the CLI recipe on two runs took under a minute.
