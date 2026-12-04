# Brief for a reviewer of the plan

You did not write any of this. Read `../evidence/COLLECTOR-RULES.md`
first and obey it. You edit nothing except your own review file.

The plan under review is `docs/plans/2026-12-03-edge-at-scale.md`: a
verdict on whether the Cloudfield edge (`docs/edge.md`) is what a
fast-growing company should bet on: keep, evolve or replace, part by
part, with ranked steps and decisions for the owner. Its evidence is in
`research/2026-12-03-edge-at-scale/` (`evidence/01` to `07`, `model/`,
`measure/`). The owner has decided nothing. Neither "keep" nor "change"
is the expected answer; your job is to find where the plan is wrong.

Attack it from your role (given in your prompt). For each finding give:

1. The sentence or table cell of the plan it is about (quote it).
2. Why it is wrong, unsupported, or missing, with evidence: a file and
   line of this repository that you opened, a number in an evidence file
   that the plan misquotes, a run of the model
   (`python3 research/2026-12-03-edge-at-scale/model/model.py ...`), or a
   URL you fetched today. Opinion without evidence is not a finding.
3. What the plan should say instead.
4. Severity: **changes the verdict or a ranked step**, **changes a
   number or a sentence**, or **note**.

Also check: every number in the plan against the evidence file or model
output it comes from; that each "measured" claim says where and on what;
that nothing is stated as fact that the evidence marks as inference or
not established; that the two strengths (end-to-end SSH the relay cannot
read; anyone can run their own edge) survive every recommended step; and
that the recommended steps do not collide with the open pull request
#1418 or the merged regional-relay design.

Say what you checked and found sound, briefly, so the lead knows the
coverage. Do not pad: a finding that is style, a hypothetical nobody
would hit, or "could be stricter" is not a finding.

Write the review to the file named in your prompt. Return to the lead at
most 15 lines: each finding in one line with its severity.
