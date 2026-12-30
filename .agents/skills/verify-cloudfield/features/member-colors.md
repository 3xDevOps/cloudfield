# Member colors

The server draws two colors at join, aiming to separate members. Automatic `color` is readable on both backgrounds and serves as the fallback. `color_dark` is for dark mode. Chosen colors can coincide. A member may choose one color for both themes, which moves any drawn color too close to it, and hand the choice back to the server.

## Sub-features

- `member-colors-list` runs `cloudfield member list`. Check `ID NAME ROLE PENDING COLOR DARK PICK` and the `auto` or `chosen` value under `PICK`.
- `member-color-choose` chooses a color for both themes: `cloudfield member color <#rrggbb>`.
- `member-color-auto` hands the choice back to the server: `cloudfield member color auto`.

## How to get to it (user POV)

- The terminal: `cloudfield member list`, `cloudfield member color <#rrggbb> [<member-id>]`, `cloudfield member color auto [<member-id>]`.
- The dashboard uses `color_dark` on dark themes when available and supported, otherwise `color`. In `Your colour`, the `Colour` radio group offers `Automatic, from your picture` and `Choose your own`.
- In a drive, `rpc('member.color', { color })` or `rpc('member.color', { automatic: true })`, and `rpc('member.list', {})` as the second view.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md), launched with `$H launch --second-member`, so the list shows `admin` (alice) and `bob`.

- **List.** `$H cli <run> -- cloudfield member list` prints a row per member with `COLOR` (both themes), `DARK` and `PICK` `auto`. Check both columns.
- **Choose.** Set `admin_color` to the `admin` row's `COLOR` including `#`. `$H cli <run> --as bob -- cloudfield member color "$admin_color"` prints `colored <bob's id> bob #<color> (dark theme #<color>), chosen`. `member list` then shows bob `chosen` with that color in both columns, and alice, whose drawn color it was, with a new `COLOR` and `PICK` still `auto`.
- **Automatic.** `$H cli <run> --as bob -- cloudfield member color auto` prints `colored <bob's id> bob #<color> (dark theme #<dark>), auto`; alice's colors do not move back.
- **Refused.** `cloudfield member color red` fails before it calls the server: `invalid color "red": want #rrggbb or auto`.
- **Someone else's.** `$H cli <run> --as bob -- cloudfield member color '#<color>' <alice's id>` fails with `rpc error -32001: member.color: only the member themself or a super admin may do this`.

## Gotchas

- Code: `internal/attribution/assign.go` (`Assign`, the drawing), `internal/store/member_colors.go` (`SetMemberColor`, the migration), `internal/store/sqlite.go` (join draw in `insertMember`), `internal/sshd/color.go` (`member.color`), `cmd/cloudfield/membercolor.go`.
- By default `cli` uses pipes, so names print without color; the hex columns are the proof.
- When redrawing automatic colors, check that the chosen color stays fixed for that theme (`internal/store/member_colors.go`).
