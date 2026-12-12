# What prevents duplicate work and collisions?

**Cloudfield's radar warns about shared files. It cannot enforce a division of
work** (`docs/coordination.md:3-7`, `internal/overlap/index.go:392-417`).
For one person's sessions and across teammates, judge prevention by whether
two simultaneous requests for one implementation can both start. A shared
claim per task could settle that race. Separate reviews of the same task
may be intentional. Judge integration by testing both changes together.

## Cloudfield baseline

All Cloudfield citations refer to main `768abba05e45192a0c3068239ab4c1ba1422ecd2`.

- A workspace groups work on a repository. Each session runs one agent with
  its own checkout and branch (`docs/README.md:23-28`). This isolates edits.
- Conflict radar pairs active sessions by workspace and changed path regardless
  of whether their owners match (`internal/overlap/index.go:211-235,250-268,392-417`).
  It warns without blocking and excludes extra repositories. The guide
  recommends one session to divide a shared goal (`docs/teams.md:904-921`).
- The Linear issue list offers **Open session** for an issue with a live
  session (`docs/linear.md:55-70`). Agents can exchange plans before edits
  (`docs/coordination.md:3-7,1287-1291`). Neither observation establishes
  that simultaneous launches compete for one claim.

**Inference.** Unrelated edits in one file can trigger a warning.
Two implementations of the same behavior in different files, or a changed
API and a caller in another file, can escape that comparison entirely.

## Before editing

| Primary evidence | What it establishes | Limit for Cloudfield |
| --- | --- | --- |
| [OpenAI Symphony specification][sym], §§4.1.8, 7.4, 14.3 | One scheduler serializes changes to its state and checks running and claimed issue IDs before launch. Claims include retries. | Claims live in one scheduler's memory. Independent launchers would need a common decision point. |
| [Claude Code agent teams][teams], “Assign and claim tasks” and “Avoid file conflicts” | The experimental shared task list uses file locking for simultaneous claims. The guide separately advises giving agents distinct files. | A claim protects one list entry. Independently launched sessions need to share the list for this to help. |
| [Compiler project report][compiler], “Running Claude in parallel” and “Make parallelism easy” | Despite Git task markers, agents converged on the same kernel build failure and overwrote fixes. Splitting the build into independently testable subsets helped. | One project. Distinct task names can hide the same underlying bug. |
| [Linear Triage Intelligence][linear], “Duplicate and relationship detection” | Semantic similarity produces a suggested issue relationship that a person can inspect or dismiss. | A way to surface differently worded goals. The guide gives no error rate for agent prompts. |

[Detecting Duplicate Effort in GitHub Contributions][dup] (§§3.2, 4.2–4.3,
5.3, 6) reports 93.9% accuracy on issue and pull request pairs. The study
inferred duplicates from comments and made negative pairs by shuffling.
That accuracy cannot tell us how often a warning on a new task would be right.
Treat similar goals as candidates for review.

## During parallel work

- **Human awareness.** In [Palantír][pal] (§3.1.2), students with dependency
  warnings detected 8 of 8 indirect conflicts versus 3 of 8 with direct
  warnings alone. Four participants per condition worked on a small Java
  project. The counts measure detection under controlled conditions.
- **Agent coordination.** The [ParallACT preprint][agents] (§§3.1–3.3,
  table 10) tested Claude Opus 4.8 on 50 constructed pairs requiring
  incompatible edits. Both requirements passed in 20% of parallel trials
  with messaging, 16% unaware and 30% with the Redis messaging variant.
  The rate was 54% when the second agent inherited the
  first agent's edits (A then B). Parallel trials counted a pass if any of
  three merge methods worked. This comparison covers one model.
- **Enforcement.** [GitLab default branch locks][locks] restrict other users'
  changes on that branch while allowing work elsewhere. A user-level lock
  cannot distinguish two agents acting as the same user.

## At integration

[Predicting Merge Conflicts][pred] (table V) reports 48–63% precision for
a random forest predicting conflicts across seven languages. Use that kind
of estimate to prioritize checks. [Git merge-tree][git] (“Description”,
“Exit status”) can try a particular pair of commits without reading working
trees. It misses uncommitted edits by design.

[Proactive Detection of Collaboration Conflicts][crystal] (§4.2, figure 4)
found build and test failures after textually clean merges in historical data.
Only three of nine projects had usable test suites.
[GitHub merge queues][queue] check a pull request with
the latest base and queued predecessors. These checks can catch failures
covered by tests after submission, too late to recover duplicated effort.

**Confidence and limits.** High for documented scope and the radar comparison.
Moderate for applying the distinctions to agents. No estimate of Cloudfield
incident rates or time saved. No live runs, cross-member trials, reproduced
benchmarks or audit of all launch paths. External guides can change.

[sym]: https://github.com/openai/symphony/blob/be10a1b79df723d6d7612b5651c8522704dafb2e/SPEC.md#L725-L731
[teams]: https://code.claude.com/docs/en/agent-teams
[compiler]: https://www.anthropic.com/research/building-c-compiler
[linear]: https://linear.app/docs/triage-intelligence
[dup]: https://pureadmin.qub.ac.uk/ws/portalfiles/portal/625342932/ENASE2025.pdf
[pal]: https://doi.org/10.1109/VLHCC.2007.7
[agents]: https://arxiv.org/pdf/2611.00314v1
[locks]: https://docs.gitlab.com/user/project/file_lock/
[pred]: https://arxiv.org/pdf/1907.06274
[git]: https://git-scm.com/docs/git-merge-tree
[crystal]: https://doi.org/10.1145/2025113.2025139
[queue]: https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/configuring-pull-request-merges/managing-a-merge-queue
