# Member colors

Each member has a color per dashboard theme, drawn by the server when they join: readable on that theme's background and kept apart from every other member's. A member may choose one color for both themes, which moves any drawn color too close to it, and hand the choice back to the server.

## Sub-features

- `member-colors-list` shows every member's dark and light color and whether it is `auto` or `chosen`: `cloudfield member list`.
- `member-color-choose` chooses a color for both themes: `cloudfield member color <#rrggbb>`.
- `member-color-auto` hands the choice back to the server: `cloudfield member color auto`.

## How to get to it (user POV)

- The terminal: `cloudfield member list`, `cloudfield member color <#rrggbb> [<member-id>]`, `cloudfield member color auto [<member-id>]`.
- The dashboard shows the dark or light color on avatars and session rows; it has no control for automatic yet.
- In a drive, `rpc('member.color', { color })` or `rpc('member.color', { automatic: true })`, and `rpc('member.list', {})` as the second view.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md), launched with `$H launch --second-member`, so the list holds alice and bob.

- **List.** `$H cli <run> -- cloudfield member list` prints a row per member with `COLOR` (dark theme), `LIGHT` and `PICK` `auto`, two different colors per member.
- **Choose.** `$H cli <run> --as bob -- cloudfield member color '#<alice's COLOR>'` prints `colored <bob's id> bob #<color> (light theme #<color>), chosen`. `member list` then shows bob `chosen` with that color in both columns, and alice, whose drawn dark color it was, with a new `COLOR` and `PICK` still `auto`.
- **Automatic.** `$H cli <run> --as bob -- cloudfield member color auto` prints `colored <bob's id> bob #<dark> (light theme #<light>), auto`; alice's colors do not move back.
- **Refused.** `cloudfield member color red` fails before it calls the server: `invalid color "red": want #rrggbb or auto`.
- **Someone else's.** `$H cli <run> --as bob -- cloudfield member color '#<color>' <alice's id>` fails with `rpc error -32001: member.color: only the member themself or a super admin may do this`.

## Gotchas

- Code: `internal/attribution/assign.go` (`Assign`, the drawing), `internal/store/member_colors.go` (`SetMemberColor`, the join draw in `insertMember`, the migration), `internal/sshd/color.go` (`member.color`), `cmd/aether/membercolor.go`.
- `cli` runs no terminal, so names print without color; the hex columns are the proof.
- A chosen color never moves; only drawn colors make way.
