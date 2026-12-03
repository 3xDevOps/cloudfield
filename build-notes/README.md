# Edge build notes

Working notes of the edge build (steps 3 to 5 of
`docs/plans/2026-12-03-edge-at-scale.md` on main), left for the next lead by
session run-qb65w1en5q. Paths under `/tmp/edge-build/` in these files are
that session's sandbox; the files they name are here or are not published.

| File | What it is |
| --- | --- |
| `step3-design.md` | Step 3 (a restart that recovers): the seven pull requests, their tests and the storm test |
| `LEAD-DECISIONS.md` | The lead's answers to the step 3 design's questions and the owner's approved wording; they override the design |
| `step5-design.md` | Step 5 (relayed bytes, top users, blocks): eight pull requests, the owner's decisions with the designer's picks, and a proposal outside step 5 that is not approved |
| `BUILDER-RULES.md` | The brief every builder subagent got for one pull request |
| `FINISHER-RULES.md` | The brief for proof, description, ready and merge queue of one reviewed pull request |
| `AZURE-RULES.md` | The conditions the liaison set for the two storm machines; the permission does not pass to the next lead |
| `omp-brief-example.md` | The second reviewer's brief for #1711, the template for the next ones |
| `reviews.md` | How each pull request was gated, and what the second reviewer found that the first passed |
| `handoff-owed-issues.md` | Work owed from #1441 and #1415, in order |
| `real-edge-proof/README.md` | The real-process proof: the one command, options, stand-ins, what it does not show |
| `real-edge-proof/run-proof.sh` | The proof script |
| `real-edge-proof/fakegh/` | The fake GitHub the proof signs in with |
| `real-edge-proof/proof-1629.md`, `proof-1635.md`, `proof-1657.md` | Transcripts of the proofs of #1629, #1635 and #1657 |
