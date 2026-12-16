# Release M: open questions and wording awaiting a decision

Kept by the release M lead. One row per item; a decided row is removed in
the commit that applies it. State on 2026-12-16, main at `306f321c2`.

## Design note: M-11b after W1 merged

M-11b was written to store a recommendation in two columns on `questions`
that W-14 would add. W1 merged with a table, `assistant_picks`, that holds
the answers of the Assistant's own turns and their agreement record; it has
no place for a recommendation made in a conversation. M-11b changes in four
places, and needs no migration:

- A `recommend` is stored as its own `present_requests` row (kind
  `recommend`, the question, its version, the option, the reason). The row
  is its writer's, so the recommendation is shown to that member only, and
  only while the question is open and at that version.
- The recommendation line beside a question is M's to build: one field on
  the question as listed to the member's own apps, drawn in the decision
  beside the asker's pick.
- A recommend marks the member's unanswered `assistant_picks` row for that
  question as seen, in the same transaction, so the question takes no part
  in the agreement record.
- The `-assistant-screens` option also gates the tool: with it off,
  `aether_present` offers and accepts the kind `rule` only.

The cut: pull request 1 joins the memory tools to the conversation's level
(M-14's join, design question 2); pull request 2 is the rest of M-11b.

## Questions

| # | Question | The lead's pick | Waits on |
| --- | --- | --- | --- |
| 10 | Is the changed M-11b above agreed? | Yes | Liaison |
| 11 | With the join, a rule request made at level server or person: saved at once, or still waiting for Save rule? | Still waiting in this pull request; saving at once is a write path with its own review | Liaison |
| 12 | With `-assistant-sandbox` on, does a present or memory write from a conversation at level team or outside ask first, as other state-changing calls do? | No: a present passes at every level (M-11a 3.7) and a memory write at those levels is quarantined, so neither asks | Liaison |
| 13 | Does a recommend take the question out of the agreement record whether or not the earlier pick was hidden? | Yes: the person saw a recommendation before answering | Liaison |
| 7 | After Dismiss, does the trace offer Undo? | For Varsh; not built | Varsh |
| 9 | Does the update row say whether a request waits, with an Update link? | Yes | Varsh |

## Wording awaited for pull request 2

| # | Where | Line | Waits on |
| --- | --- | --- | --- |
| M2-6 | The decision, beside the asker's pick | "Your Assistant recommends B" | Liaison |
| M2-7 | `open` button, default label for a page | "Open Memory", "Open Settings", "Open Insights", "Open Templates", "Open workspace" (the page's name as the sidebar shows it) | Liaison |

## Wording and lines for Varsh before `-assistant-memory` is switched on

| # | Where | What is awaited |
| --- | --- | --- |
| W1 | `docs/assistant.md`, Preferences | The promise about what the Assistant keeps, as rewritten for memory |
| W2 | `docs/privacy.md`, the Assistant's memory | The four lines on what is stored, for how long, who reads it and what Forget removes |
| W3 | W-100, the banner that names a size | The banner names 6 KiB; rules are left out of `MEMORY.md` only near 16 KiB. One number to show |
| W4 | The shared segmented control | A restyle, with before and after pictures at phone width |
| W5 | Guide for option on, and M2 | The rule for what kinds of content the Assistant may write to memory, to be enforced by the server |
| W6 | `docs/privacy.md` | The Assistant's own conversation files and a member's prompt in the queue: how long each is kept |
