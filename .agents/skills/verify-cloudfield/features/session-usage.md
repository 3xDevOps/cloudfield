# Session usage

Insights › System shows what each session uses. Memory is a dot per sandbox, piled over the memory it uses; no server total sets the scale. Sessions by size is a map of blocks sized by disk, with a closed list below it.

## Sub-features

- `memory-piles` draws a dot for every sandbox `system.stats` lists.
- `memory-range` narrows the list to a range.
- `memory-open` opens a session from its dot.
- `disk-map` draws a block for every session `disk` lists, and a gray one for those too small to press.

## How to get to it (user POV)

- `Insights` in `Main navigation` (on a phone, under `More pages`), then the `System` tab. In a drive, `open('page=insights&id=system')`.
- `Resources by session`, tab `Memory`; and `Storage`, panel `Sessions by size`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md), with two or more sessions launched on `mock` and settled at `needs-attention`.

- **Dots.** Press the `Memory` tab. Group `Sandboxes by memory used` has a `[data-point]` button per container in `rpc('system.stats', {})`, named by task, state, member, workspace and use. Hover one for the same facts.
- **Range.** Press a range, such as `0-128 MB, 3 sandboxes`. `Showing 3 sandboxes using 0-128 MB` appears and the list narrows; `Show all` restores it. On a phone, tapping the dots does the same.
- **Open.** On desktop, click a dot. Its session opens. A phone opens it from the list.
- **Disk.** Group `Map of sessions by size` has a button per session. Click one to open it.

## Gotchas

- The `Sessions by size` panel is absent until the server has measured a sandbox, which can take minutes after launch. Wait for the panel before you call `disk-map` unreached. `web/e2e/session-usage.spec.ts` covers hundreds of sessions with planted sizes.
- Code: `web/src/routes/insights/system/memory-piles.tsx`, `disk-sessions.tsx`, `map/layout.ts` (`squarifyFolding`).
