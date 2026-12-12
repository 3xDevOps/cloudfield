# Can duplicate code reveal a coordination failure?

Cloudfield main `768abba05e45192a0c3068239ab4c1ba1422ecd2`. All paths and line numbers refer to this tree.

**Do not use clone counts to measure agents duplicating work.** Of 15 matching blocks, seven took their current form on both sides in one commit, five matched an older implementation and three were imports. None establishes independent parallel invention. Terminal replay alone accounts for 140 of 282 matched TypeScript lines. Two fixes touched both views.

**What radar can see.** A workspace is a repository and its settings (`docs/teams.md:362-366`). For one person’s sessions and for teammates, the index pairs distinct active sessions by workspace and changed path. It attaches member IDs after matching (`internal/overlap/index.go:206-225,245-268,390-415`). The warning does not block edits and excludes extra repositories (`docs/teams.md`, “Conflict radar”, `internal/overlap/scope_test.go:22-27`). Two agents implementing the same helper in disjoint paths therefore give radar no shared file to report. For one goal, assign ownership before splitting work and check for existing helpers (`docs/teams.md:919-921`, `AGENTS.md:36-40`).

## Observed cross-file matches

| Production source | Files matched / scanned | File pairs | Block pairs | Distinct matched / retained lines |
| --- | ---: | ---: | ---: | ---: |
| Go | 12 / 1,354 | 6 | 7 | 210 / 290,071 (0.072%) |
| TypeScript including TSX | 12 / 684 | 6 | 8 | 282 / 113,551 (0.248%) |

The 15 blocks span 12 file pairs. TypeScript paths start at `web/src/routes/`. I traced each match with `git blame -L` and compared the text at each cited commit and its parent with `git show`. An arrow means the left file already contained the block when the right gained it.

| Pinned lines | Observed history |
| --- | --- |
| `environment/terminal-dock.tsx:134-168,310-328,331-347` and `run/shell-terminal.tsx:191-226,387-405,407-423` | Three replay blocks. Both views changed in `55651f378` and `01b5228cb`. The latter completed all three matches. Renamed in `1d70432f8`. |
| `internal/protocol/collaboration.go:42-58,137-159` and `internal/store/collaboration.go:89-107,203-234` | Two sets of matching wire and storage declarations. Room messages landed together in `5130ffe88`, evidence in `7c484c745`. |
| `cmd/aether/memory.go:443-458` and `internal/coordcli/memory.go:359-374` | Both CLIs gained the same `memoryAge` formatter in `ac93b0a8c`. |
| `board/map-card.tsx:80-91` and `board/run-card.tsx:83-94` | The same stale-diff indicator completed the match in both cards in `fa1d92a34`. |
| `internal/edge/client/lock_windows.go:5-20` and `internal/selfupdate/lock_windows.go:5-20` | `c3bbccbb5` → `1f22611ca`. Only the package name differs. Identical comments make copying likely. |
| `diff/review-bar.tsx:107-120` and `browser/feedback-bar.tsx:119-132` | `b1320fa71` → `b043e7bc5`. The browser explicitly models the review bar and imports its send helper (`browser/feedback-bar.tsx:17,29-37`). |
| `diff/index.tsx:242-260` and `diff/repo-changes.tsx:202-220` | Virtualized file list, `8502f924e` → `31b6656fd`. |
| `internal/runtime/docker_managed_exec.go:40-53` and `internal/runtime/vm/managed.go:26-39` | Execution options, `09b68b815` → `4cd1dec69`. The VM implementation names Docker as its model (`internal/runtime/vm/managed.go:22-25`). |
| `internal/sshd/attention.go:67-83` and `internal/sshd/question_history.go:50-66` | Workspace selection, `5cbb20ca7` → `6c03de14f`. |
| `internal/scheduler/launch.go:5-21` and `internal/scheduler/mode_switch.go:6-22` | Imports only. `bda3fd3c3` completed the match. |
| `run/agent-callout.tsx:3-15` and `run/sleep-callout.tsx:3-15` | Imports only. `de9fb35ff` completed the match. |
| `admin-dialogs/budget-dialog.tsx:4-16` and `admin-dialogs/workspace-settings-dialog.tsx:4-16` | Imports only. `ab216812f` completed the match. |

**Intentional isolation can also escape the scan.** The domain package explicitly repeats Git rules to avoid importing the Git engine. Both branch checks landed in `82f95e601` and differ in form (`internal/domain/domain.go:577-583,622-633`, `internal/gitengine/mirror.go:478-496`). This example is outside the counts.

## Reproduce

1. List blobs with `git ls-tree -r` at the pin and read them with `git cat-file --batch`. Use a production path filter, independent of platform build flags (`AGENTS.md:275-283`, `docs/testing.md`, “Dashboard component tests”).
   - Go under `cmd/`, `internal/`, `desktop/`, `docs/`, `web/`. Exclude `_test.go` and `.pb.go` suffixes and any directory below the first component named `cmd`, `upgradetest`, `testdata`, `acpmock`, `eval`, `codexmock`, `edgetest`, `linktest`, `releasetest`, `sessioneval`, `storetest` or `testhome`.
   - `web/src/**/*.{ts,tsx}` including direct children. Exclude `web/src/test/` and suffixes `.test.ts`, `.test.tsx`, `.d.ts`.
2. Use **exact line shingling** separately per language. Split each blob at LF, apply Python 3.12 `bytes.strip()` per line and skip empty lines and those starting with `//`. Keep everything else verbatim, including imports, block comments and literals.
3. Index every sliding tuple of 12 retained lines by its full text. For each unordered pair of occurrences in different files, skip if both preceding lines exist and match. Otherwise extend forward while lines match. Count once if one side totals at least 300 bytes excluding separators. This requires a sustained match and filters short runs of punctuation. Count the union of original line locations on both sides for coverage.
4. Vary both minima. At 8 lines and 200 bytes, Go has 61 block pairs and TypeScript 47. At 20 and 500, only the 34-line terminal replay match remains. A second pass grouping equal windows by file pair and relative offset reproduced all three result sets.

**Confidence and limits.** High for text matches and commit order. Copying is inferred even where comments match. Commit order cannot establish who worked concurrently, whether agents coordinated or what warnings they saw. No live sessions, unmerged work or owner comparisons were examined. The scan omits same-file repeats and work removed before the pin. Rewrites and renamed identifiers can break a match. Neither a collision rate nor a prevention rate follows.
