# Knowledge layer: evidence

Evidence for [../2026-12-04-knowledge-layer.md](../2026-12-04-knowledge-layer.md).

The `today-*` files were collected on 2026-12-04 by reading agents working from
`main` at f21f8644a. Each statement cites a file and line. The lead checked the
statements the plan relies on against the code before using them. Anything
not confirmed is marked UNVERIFIED in place. Line numbers drift as `main`
moves, so read the cited code before relying on a line.

| File | What it holds |
| --- | --- |
| [today-store.md](today-store.md) | The `memory` table, search, the brief, outcome notes, the secret scan, removal, events, access rules, methods. Also the original team memory plan's decisions and what the code does differently |
| [today-delivery.md](today-delivery.md) | How the role card and brief reach each agent, and what survives compaction, restart, wake, takeover, subsessions, spares, mode switch and account move |
| [today-preferences-export.md](today-preferences-export.md) | Private preferences, the Assistant's use of memory and its authority, and export and import |
| [today-coordination.md](today-coordination.md) | Mail, reports, run state, subsessions, events, GitHub polling, roles, Always allow, server limits |
| [today-dashboard.md](today-dashboard.md) | Dashboard routes, the Memory page, run Details, components, tokens, how screenshot specs stub data |
| [outside-evidence.md](outside-evidence.md) | Vendor documentation and papers, each marked VERIFIED, PARTLY or NOT FOUND, with what could not be read |
| [operating-evidence.md](operating-evidence.md) | What went wrong when about twenty lead sessions coordinated through team memory for two days, and which part of the plan answers each failure |

The mocks are on the branch `assets/knowledge-layer-mocks`, together with the
throwaway page and the script that rendered them.
