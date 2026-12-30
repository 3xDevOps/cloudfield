---
name: statechart
description: "Check a TLA+ model with TLC or a Lean 4 proof and draw it as Mermaid. Report shortest bug paths for TLA+, and plain-English lemma graphs, proof trees, gaps, failing steps, native code, and custom axioms for Lean 4. Use for /statechart."
disable-model-invocation: true
---

# Statechart

Draw how a TLA+ system moves between states or how a Lean 4 proof works, in the operator's words.

## Run

`scripts/statechart` runs `scripts/statechart.ts` with the first matching runtime in this order. It accepts Node 22.18 through 22.x or 23.6+, Bun 1.1.5+, then Deno 2.0+. On native Windows, use `node --disable-warning=ExperimentalWarning "<skill dir>/scripts/statechart.ts"` with Node 22.18 to 22.x, or Node 23.6 or later. The first positional argument picks TLA+ or Lean 4 mode. `--out DIR` must be new or empty in both modes.

### TLA+ models

Work in a scratch folder outside the repo, write a TLA+ spec and its config, and run:

```sh
"<skill dir>/scripts/statechart" SPEC.tla [--config FILE] [--view FILE] [--out DIR]
```

Without `TLA2TOOLS`, the command looks up `tla2tools` 1.7.4 and Temurin 25 with mise and runs `mise install` if either lookup fails. Downloads need network access. To bypass mise, set `TLA2TOOLS` to the absolute path of `tla2tools.jar` and `JAVA` to the absolute path of a Java 11 or later binary (default `java` on `PATH`). If a Cloudfield session reports `failed to sync dir: ~/.local/share/mise/installs: Operation not supported (os error 95)` on a shared home, set `MISE_DATA_DIR` to a private directory on the session's local disk, for example under `/tmp`. `--tactics` applies only to `.lean` files and exits 2 on `.tla` inputs.

### Lean 4 proofs

Run against a `.lean` file pinned to Lean `v4.34.1`, or a standalone `.lean` file with no `lean-toolchain`:

```sh
"<skill dir>/scripts/statechart" FILE.lean THEOREM [--view FILE] [--tactics] [--out DIR]
```

- `THEOREM` takes a full declaration name or a unique dotted suffix in `FILE.lean`. The extractor accepts theorems and axioms. Unsafe declarations and other definitions exit 2.
- Point `--out` at a scratch folder outside the repo so charts stay out of your checkout. Without `--out`, output goes to `<short-theorem>-proof` beside `FILE.lean`, with runs of characters outside `[A-Za-z0-9._-]` replaced by `_`.
- `--view FILE` applies a plain-English view module to `lemmas.mmd` and `proof.mmd`.
- `--tactics` shows clipped Lean tactic lines in `proof.mmd` boxes unless the view supplies branch text.
- `--config` applies only to TLA+ specs and exits 2 on `.lean` inputs.
- Toolchain lookup checks `LEAN_SYSROOT` if set. Otherwise it probes `lean` and `lake` on `PATH` from the package root, with a pinned mise `http:lean` fallback on Linux and macOS (x64 or arm64). The version check applies to `lean`. An unsupported pin or detected Lean version mismatch exits 2.
- Runs on a Lake package call `lake setup-file` in place. It can write package state. Check `.lake/` and `lake-manifest.json` for changes. Copy the Lake package into a temporary folder first so `.lake/` stays out of your checkout.

## TLA+ workflow

### Write the spec

- Write each state predicate the operator agrees to as an `INVARIANT`. A rule can check a screen, a result, a stored value, or a message. Add any variable a rule needs, and never weaken a rule to make it hold.
- Write `Next` as a disjunction of actions, such as `YouPressPlay \/ YouPressStop`. Check that TLC reports the distinct action names you need in `step()`.
- With deadlock checking enabled (the default), an explored state with no successor breaks `NoDeadlock`, even when it is a valid end state. If an `INVARIANT` or `PROPERTY` already uses `NoDeadlock`, the rule name is `CHECK_DEADLOCK`. Add a no-op end-state action to `Next`, such as `Done == phase \in {"paid", "failed"} /\ UNCHANGED vars`, and label it in `step()`.

### Pick the TLA+ chart

Put the operator's state labels, arrow labels, phases, colors, and title in a `--view FILE` module. Its `state(vars)` export picks the chart shape:

- A string draws a flat chart: `export const state = (v) => (v.paid ? "Paid" : "Paying");`
- An array draws parent states: `export const state = (v) => v.main.split(".");`
- An object requests one parallel region per key. Keep the same keys in order. If the region check detects misleading transitions, the chart falls back to parent states. For example, `export const state = (v) => ({ Playback: v.playback, Volume: v.volume });`

Label states with what the operator sees or cares about, such as "Paying" or "Lease held, write pending", without variable names. In `vars`, a TLA+ sequence is an object keyed from 1, so `v.pc[1]` is `pc[1]`. A set is an array.

Export `step(action, from, to)` to label arrows from the TLC action name and the before and after `vars`. Write what the operator sees happen, such as "you press play" or "the connect fails", without code or TLA+ action names. Give two actions the same label when they produce the same chart transition so they share one arrow.

When a step requires a condition, append it in brackets in the operator's words, such as `you press play [while the file loads]`. In a regions chart, omit brackets for other regions. The command adds other-region conditions when it can express them. A label ending in `]` suppresses that suffix. When an unlabeled value decides the target state, name the outcome in the label, such as "the roster read fails".

The view can also export the following properties. `group` requires `colors`.

- `group(vars)` returns a phase name. A chart state gets no color when its model states belong to different groups.
- `colors` maps each group name to `blue`, `orange`, `purple`, `yellow`, `teal`, `tan`, or `pink`.
- `title` sets the chart heading.

Make `state()`, `group()`, and `step()` depend only on their arguments. The command calls `state()` and `group()` at most once per model state, calls `step()` at most once per step, and reuses those answers for both the chart and `report.md`.

The chart usually omits steps within one state label. A single region retains bug-path steps as loops. Split a label when the operator must see such a step.

Aim for 20 arrows or fewer. First coarsen `state()` labels. Merge values that behave alike, and drop details the operator does not need, such as an in-flight call whose return changes nothing. Keep every bug-path state and every mark. Never turn a `breaks` state into `mayBreak` or merge states that break different rules. If the chart is still too busy, return `null` from `step()` for unneeded steps, such as a universal reset or a duplicate arrow. When you hide steps, follow four rules:

- Keep every chart state reachable by arrows from a start state.
- Keep at least one outgoing arrow from every chart state that can step in the model.
- Hide all steps behind an arrow, or none of them, so you do not narrow its condition.
- List the hidden steps in the hand-off.

### Read the TLA+ report

- For a marked state, `breaks` means all represented states violate at least one common rule. Otherwise the mark is `mayBreak`. The Legend lists broken rules per mark and merges multiple rules onto one mark, so state in the hand-off which state breaks which rule. In a regions chart, a state gets a mark when every combination of region states that includes it can break a rule. When a combination can break a rule and none of its states has a mark, every state in that combination gets a mark.
- The drawing run can explore beyond invariant violations, so a full chart may include later states. Without a bound, exploration may never finish. Keep constants small or add a `CONSTRAINT`.
- With `VIEW` or `SYMMETRY`, TLC collapses equivalent states into one representative. An arrow can point to that representative instead of the state the step reached, and `report.md` warns about this possibility when there is a chart.
- TLC checks invariants on states past a `CONSTRAINT` or `ACTION_CONSTRAINT`, but does not explore them or check them for deadlock. The chart draws a past-bound state only when a shortest bug path ends there, and `report.md` gives that path. TLC also checks invariants after steps excluded by `ACTION_CONSTRAINT`, even when another path reaches the next state. The chart draws an excluded step only when a shortest bug path ends with it.
- The command runs TLC with one worker on the config as written. It can rerun remaining rules or isolate temporal properties. Until exploration completes, reruns use a 100,000-distinct-state constraint. If a rerun hits that cap or stops on an error, `report.md` lists skipped rules under "Rules not checked" and the chart leaves them unmarked. Those rules may hold or break. Remove broken rules from the config or shrink the model to check them. A capped run uses `ChartBound` and can produce another counterexample. Use the trace for the specific `PROPERTY` run.
- `tlc.out` is a plain-text rendering of the first verdict run. For a broken `PROPERTY` or an undrawn broken rule, `tlc-RULE.out` renders the run that found it.

## Lean 4 workflow

By default the command elaborates `FILE.lean` once and writes up to four files into `--out`:

- `lemmas.mmd` draws a `flowchart TD` with a budget of 60 lemma nodes. Unproven paths can exceed it. Default labels can include a clipped docstring above the short name. With edges, the legend says `Arrows mean uses`. Solid arrows show proof dependencies, possibly through hidden lemmas. `via def` marks paths through user definitions, opaques or inductives. Thick edges trace shortest unproven paths and take precedence over dotted styling.
- `proof.mmd` draws the proof tree `flowchart TD` when extraction yields roots and tactic steps. It targets 40 blocks but keeps marked subtrees visible. Boxes omit type and binder preambles and strip repeated parent prefixes like `mp.` from nested splits. They translate the standard Lean case tags `mp`, `mpr`, `inl`, `inr`, `zero`, `succ`, `nil`, `cons`, `true`, and `false` into plain English. By default, boxes summarize claims, new local assumptions, invoked lemmas, and outcomes such as `Proven`, `Unproven gap (sorry)`, `Failing step`, `Open goal`, or `Depends on unproven gap`.
- `report.md` lists the audit verdict, shortest unproven paths, full axiom list, untruncated hypotheses, goals, and tactic scripts per block, lemma statements, and Lean diagnostics scoped to the target theorem.
- `facts.json` stores `format: 1` JSON from `scripts/lean/Extract.lean`.

### Write a Lean 4 view

Put plain-English titles, claim summaries, group names, and branch descriptions in a `--view FILE` module:

- `title` is a string or `{ lemmas?: string, proof?: string }`.
- `lemma(info)` returns a plain-English string, `{ label, group?, hide? }`, `null` to hide a clean supporting lemma, or `undefined`.
- `group(info)` returns a plain-English subgraph title to replace raw module names, `null`, or `undefined`.
- `branch(info)` returns a plain-English string or `{ label, detail? }` for a proof-tree node, or `undefined`. `info` carries stable `id` values like `"root"` and `"root.0"`, plus `goal`, `newHyps`, `tactics`, `lemmas`, `status`, `caseTag`, `rawCaseTag`, `depth`, `isRoot`, `isLeaf`, and `times`. When `times > 1` folds branches with different goals, `info.goal` is `""` and `info.newHyps` is empty.
- `caseLabel(tag, info)` returns a plain-English edge label for a split branch, or `undefined`.

For trusted modules, the view API enforces these rules. View files execute as code.

- A view can never hide the target theorem, any node with `sorry` or a failing step, any custom axiom, any native computation node, or any lemma that depends on an unproven gap or axiom. If a view tries to hide one, the command exits 2.
- A view can never change trust classes or turn an unproven branch green. Status classes, red or amber shapes, thick edges, and trust badges always come from Lean facts.
- When a view hides a clean supporting lemma, the compiler bridges transitive dependency edges across it, preserves all axioms so `checkAxioms` still agrees with `Lean.collectAxioms`, and records the hidden count in the chart legend and `report.md`.

### Exit codes and trust boundary

- Exit `0` means a closed proof that uses at most `propext`, `Classical.choice`, and `Quot.sound`.
- Exit `1` means an audit finding: `sorry`, a failing step in the target theorem, an open goal, unchecked native code such as `native_decide` or `Lean.ofReduceBool`, or a custom axiom.
- Exit `2` means invalid arguments, a bad `--view` export or soundness violation, an unsupported Lean pin, a `module`-header file, a missing or ambiguous theorem, or a `checkAxioms` or `checkTree` invariant failure.
- Exit `130` or `143` means `SIGINT` or `SIGTERM` stopped the run. The launcher attempts worker cleanup and publishes no result directory. Package or toolchain writes can remain.

Tactic extraction elaborates package code, so Lean charts explain proofs and do not replace a standalone build or axiom verification gate.

## Show the chart

Show `chart.mmd` for TLA+, or `lemmas.mmd` first with `proof.mmd` as an optional drill-down for Lean 4, as `mermaid` code blocks.

For TLA+, the full chart budget is 500 distinct states. Above it, the command draws available bug paths only and writes no `chart.mmd` when no paths are available. Check `report.md` for skipped rules, traces and any complete state count. Shrink the model to draw the whole graph.

Render charts with Pele per `references/render.md` when the operator asks for an image or a chart is too large to read as text. Do not use another renderer unless the operator asks for it.

## Hand off

Give the operator each chart, its Mermaid text, and the command to regenerate the files into a new `--out` folder.

- For TLA+, add one line per bug with the rule, the operator's sentence for that rule, and the numbered path from `report.md` or its referenced TLC output. State what the model leaves out and any steps hidden by `--view`.
- For Lean 4, lead with the plain-English lemma chart `lemmas.mmd` and include `proof.mmd` as an optional drill-down. List each unproven path and the exit verdict from `report.md`, and note any supporting lemmas hidden by `--view`.

When a TLA+ model describes code, replay each bug path against the real code as a test or live repro, one step per action. If a bug does not occur, treat the model as wrong until you prove otherwise.
