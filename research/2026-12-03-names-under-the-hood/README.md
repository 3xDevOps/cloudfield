# Names under the hood: research

Working papers behind
[engineering/plans/2026-12-03-names-under-the-hood.md](../../engineering/plans/2026-12-03-names-under-the-hood.md).
The plan is the result; where a paper here and the plan disagree, the plan
holds. Counted on `main` at `204dfacdd`, 2026-12-03. Nothing here was built.

## What is here

| Path | What it is |
| --- | --- |
| `names.json`, `names.md` | Every name after classification: class, advice, risk, cost, release, reason. Rebuilt from `design/*.json` by `python3 -I merge.py`, which also holds the rulings that settled disagreements between designs. |
| `inventory/<area>.json` | The first collection, one file per area: where each name is defined, who writes it, who reads it, where a person meets it. |
| `inventory/<area>.gaps.json` | A second pass per area that looked only for names the first missed and for wrong claims in it. |
| `inventory/coverage.json`, `tokens.tsv` | Every distinct token containing `aether` in tracked files (2,180), and whether an inventory record covers it. |
| `inventory/installed-system.json`, `evidence/installed/` | What a private instance showed: data directory, client home, checkout, Docker, the inside of a session. Scrubbed of ids, hosts and values. |
| `inventory/release-history.json` | What the code at `v0.8.7-beta.14`, `v0.9.0` and `v0.10.0` does with each name. |
| `design/BRIEF.md` | What each migration designer was asked. |
| `design/<group>.md`, `.json` | Nine migration designs, written in parallel before the rulings. |
| `reviews/` | Three reviews of the assembled plan and two rounds on the fixes, by reviewers who did not write it, and what was done with each finding. The fixes after the last round are not reviewed. |
| `trials/` | The designs of the trials the plan runs first (the systemd harness, the MCP deny-rule script, the CLI swap) and the results of the systemd trial and of the MCP cases that need no sign-in. |

## How it was made

1. Eleven collectors, one per area, wrote the inventory from the code on
   `main`. One of them built the server and CLI, ran a private server with a
   throwaway data directory and home, launched one session on `busybox:1.36`
   with the test agent, and ran `aether-server install` in a throwaway
   container.
2. Eight second-pass collectors extracted every `aether` token of their area
   by pattern and looked for names the first pass missed: 66 found. A
   coverage check over the whole tree found 10 more.
3. Nine designers classified each name and designed its migration.
4. A lead ruled on the disagreements between designs, made one release
   calendar and wrote the first page; nine writers condensed the designs
   into the plan's sections.
5. Three reviewers attacked the assembled plan; two more rounds, each by a
   fresh reviewer, reviewed the fixes.

## What was not run

- `scripts/install.sh` (it downloads real releases); its names are from the
  code.
- A server under a real systemd, the dashboard in a browser, an Enhanced
  session and a micro VM session on the private instance. Micro VM names
  were seen only from inside the session the research ran in.
- Anything on Windows, macOS, Android or GitHub's settings pages.
- No migration in the plan was tried. Each is a design read against the
  code.

The inventory files are kept as collected. Their known errors are listed in
the `.gaps.json` files and were corrected in the designs and the plan, not
in the inventory.
