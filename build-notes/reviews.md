# How each pull request was gated

Every code pull request got, before `gh pr ready`:

1. Round 1 on the whole diff by two reviewers that did not write it, both
   given the pull request and not the author's reasoning: a fresh-context
   Opus subagent, and omp with model `openai-codex/gpt-6.2-astra` run as
   team note note-zsvnh0gxyq says (the note names the account to use).
   `omp-brief-example.md` is the brief given to omp for #1711; write each
   brief the same way: goal, what to press on, the three-part rule for a
   real finding, and "every finding in the summary".
2. A further Opus round on the fixes whenever a fix changed behaviour.
3. A security pass by another fresh Opus reviewer after the rounds. Code
   that changes what a server or relay trusts (step 4) gets two security
   reads by two different fresh reviewers.
4. The real-process proof (`real-edge-proof/`), then ready and the merge
   queue (`FINISHER-RULES.md`).

| Pull request | Round 1 | Later rounds | Security |
| --- | --- | --- | --- |
| #1514 (plan) | three Opus reviewers on the draft, then on the pull request an Opus reviewer (1 fixed) and omp (20 fixed) | Opus re-checks of each revision | in round 1 (an Opus security engineer) |
| #1629 | Opus 1 real (test flake); omp 2 | Opus round 2: wording only | one pass, no real finding |
| #1635 | Opus none; omp 2 (tests) | none needed (test-only fixes) | one pass, no real finding |
| #1644 (step 4 plan) | Opus 10; omp 14; all fixed | Opus round 2: 6 fixed | the plan is the threat model; each step 4 code pull request gets its own |
| #1657 | Opus none; omp 5 | Opus round 2: fixes hold | two reads: first fixed 1 (docs), second none |
| #1711 | Opus none (three test cases worth adding) | omp owed | owed |

The Reviews table in each pull request's description has the answers.

## What omp found that the Opus reviewer passed

From the round-1 omp reports, one line each.

- #1629: callers with no deadline (`UseSession` from page requests) could
  wait several 5 s busy timeouts behind the single writer instead of
  failing together; fixed with a bounded writer acquisition.
- #1635: the new tests' startup probe could publish the relay down after
  the test published it up (`carriedEnv` stub answers 503 until the
  fingerprint is set), failing a correct relay.
- #1635: `go test -run /ownerless` ran the new parent test with none of its
  seeds and failed its aggregate checks.
- #1657: the `edgescale` research build still set `regional.Config.EdgeKey`
  and broke; `go build ./...` does not build that tag.
- #1657: the rollback docs did not name the setting that wins
  (`--public-key`, `CLOUDFIELD_EDGE_PUBLIC_KEY`) over
  `AETHER_EDGE_PUBLIC_KEY`.
- #1657: a two-key value with a CR or LF after the comma was accepted,
  because base64 decoding ignores line breaks.
- #1657: `TestRegionalProbeReasons` depended on table construction time and
  row order.
- #1657: the docs promised an older server falls back to the edge when it
  skips a relay; it can pick another relay instead.
- #1644 (step 4 plan), findings with no Opus counterpart: the threat
  table's row for the online signing key alone; the lasting effect and the
  real threshold of an accepted introduction; a restored stale issuer
  ledger reissuing a used number; gating the advertised protocol and
  `upgrade.json` together, and the updater's revert during an install; the
  stopped `key retire` command learning the relay list; commands not yet
  built not marked as such; introduction counting enabled before its
  notice ships, and who may raise the install floor.

The Opus reviewer found the #1629 test flake that omp also found, and on
#1644 most of omp's remaining findings in its own words.
