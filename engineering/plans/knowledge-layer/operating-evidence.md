# Operating evidence: two days of lead sessions on team memory

Source: an account from the owner's liaison, who coordinated about twenty lead
sessions through Cloudfield's team memory on one server for two days in
December 2026. Each lead was an agent session that ran its own subsessions.
This is a first-hand account, not a log extract. No names, hosts or session
ids are reproduced.

| # | Observation | Cause in today's product (see the `today-*` files) | Plan section |
| --- | --- | --- | --- |
| 1 | The team's working rules could not travel through memory. A block of about 6 KB was pasted into every session's task. When a rule changed, it was re-sent by message to about ten live sessions | A pin carries only its title (at most 120 bytes) within a 1024-byte workspace budget, and the brief is 3072 bytes at most ([today-store.md](today-store.md) §2, §4). Nothing updates a running session ([today-delivery.md](today-delivery.md) §1) | 4, 5, 7 |
| 2 | Leads did not read unpinned notes unless given the note's id | Unpinned notes reach an agent only through search ([today-store.md](today-store.md) §4) | 5 |
| 3 | The same question, whether a fourth review round was allowed, was answered about fifteen times | No standing answers. Answer notes have a schema but no writer ([today-store.md](today-store.md) §5) | 8.4 |
| 4 | A "hold" and a later "go" crossed in flight, and one lead acted on the stale one | Mail is ordered by arrival, and nothing supersedes a message ([today-coordination.md](today-coordination.md) §1) | 7.3 |
| 5 | A preference to launch sessions freely kept being applied until the server ran out of capacity | No per-member session cap. The admission gate checks disk and memory, and the per-parent cap of 8 multiplies across leads ([today-coordination.md](today-coordination.md) §4, §6) | 8.3, decision 8 |
| 6 | Questions put inside reports were missed | A report summary is not a needs-input ask ([today-coordination.md](today-coordination.md) §2) | Assistant plan |
| 7 | A lead that asked a question sat idle until the answer arrived | Asks do not block in the server, and the card tells the agent to wait in its turn ([today-coordination.md](today-coordination.md) §1) | Assistant plan; 8.4 removes repeat asks |
| 8 | Outcome notes, one per session, crowded search | One `outcome` note per success or failure report ([today-store.md](today-store.md) §5) | 12 |
