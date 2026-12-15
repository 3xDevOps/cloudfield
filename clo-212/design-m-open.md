# Release M: open questions and wording awaiting a decision

Kept by the release M lead. One row per item; a decided row is removed in
the commit that applies it. State on 2026-12-15.

## Questions

| # | Question | The lead's pick | Waits on |
| --- | --- | --- | --- |
| 1 | Carry's question 44: where does a widening rule record the method classes it covers, a side table or the predicate's `class` field? | The predicate's `class` field, before the widening half ships. The predicate is the one record the gate, the rule events, Settings → Rules and delete read. A side table is fine while it is unreleased | Liaison |
| 2 | Which release builds each of the three joins between memory and workspace context? | M2 joins the memory tools to the level resolver, in the commit that replaces M1's fixed level. W2 calls the memory flush when it replaces a conversation, and puts memory writes under its audit wrapper: both are calls inside W's own code to functions M1 exports | Liaison |
| 4 | Where do a waiting rule chip's words live? | In the stored request only: the chip's conversation item holds the request id, state and level, and the app reads the words by request id. Clearing the request then clears every view. Being built on this pick | Liaison |
| 3 | Does M2's first pull request carry the `-assistant-screens` switch, the server clear for a dismissed rule request, and Forget covering it (`TestDismissedRuleRequestKeepsNoWords`)? | Yes. Decided 2026-12-15; row stays until the pull request is open | Nothing |

## Wording and lines for Varsh before `-assistant-memory` is switched on

| # | Where | What is awaited |
| --- | --- | --- |
| W1 | `docs/assistant.md`, Preferences | The promise about what the Assistant keeps, as rewritten for memory |
| W2 | `docs/privacy.md`, the Assistant's memory | The four lines on what is stored, for how long, who reads it and what Forget removes |
| W3 | W-100, the banner that names a size | The banner names 6 KiB; rules are left out of `MEMORY.md` only near 16 KiB. One number to show |
| W4 | The shared segmented control | A restyle, with before and after pictures at phone width |
| W5 | Guide for option on, and M2 | The rule for what kinds of content the Assistant may write to memory, to be enforced by the server |

## Wording M2 adds

| # | Where | Line | Waits on |
| --- | --- | --- | --- |
| M2-1 | `aether-server -help`, option `-assistant-screens` | "announce release M2's screens to clients; takes effect only while -assistant-memory is on (default off until release M2's proof)" | Liaison |
| M2-2 | `docs/assistant-memory.md`, what Dismiss does | "Dismiss removes the chip and clears the words and reason of the request." | Liaison |
| M2-3 | `docs/privacy.md`, Forget | One sentence: a Forget also closes the member's rule requests that still wait for Save rule and clears their words and reason | Liaison |
