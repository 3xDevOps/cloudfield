# Automations

A workspace's templates and what launches each one: a person, a schedule or a tool's web request.

## Sub-features

- `automations-template` saves, lists and deletes a template.
- `automations-trigger` connects a tool to a template, changes its limit or key, and disconnects it.

## How to get to it (user POV)

- The dashboard: `Automations` in `Main navigation`, on a phone under `More pages`. `Trigger on web request` connects a tool; a template's `Launches when` opens what launches it.
- The terminal: `cloudfield template save|list|delete`, `cloudfield trigger set|list|delete`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md).

- **Save.** `$H cli <run> -- cloudfield template save fix-errors --agent mock --task "Fix it."` prints `template fix-errors (mock, background)`. Its card shows on the page with `By hand`.
- **Connect, refused.** The baseline server has no edge: `$H cli <run> -- cloudfield trigger set fix-errors datadog` fails with `this server has no edge`, and `Trigger on web request` shows the same reason and no tool.

## Gotchas

- `web/e2e/triggers.spec.ts` connects a tool on a server with an edge address, and `internal/edge/edgetest/trigger_test.go` sends requests through a real edge.
