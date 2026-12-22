# Dashboard design system

The Cloudfield dashboard runs in a browser, in the desktop app (Electron 33, Chromium 130) and in a phone layout, and
one design system draws all three. These pages hold its tokens, rules, components and words. Read them before you
build or change any UI, and build only from what they describe. They are the one guide to the dashboard's look: no
other guide restates them.

The dashboard moves to this system one screen at a time. Where a screen still differs from these pages, the pages
are the target: build new UI to them, and bring a screen you change closer to them.

Three terms recur. A session is one coding agent working on its own branch in its own sandbox. A workspace is a
repository and the base branch sessions start from. Needs you is everything waiting on a person: an agent's question,
a permission request, an approval. Every other term is in the [glossary](wording.md#glossary).

## Principles

Every rule in these pages follows from one of these.

1. **Calm, dark, Cloudfield's own colours.** The dashboard is a dense work tool, designed dark first: navy panels
   inset on a darker frame, pastel state colours, no gradient, glow or blur outside the stream field
   ([foundations.md](foundations.md#colour-roles)).
2. **Ink acts, peach waits.** The one main button in a view is ink, the light text colour. Peach means Needs you: what
   waits on a person, never something to press. Yellow warns. Sky is for links, info and focus
   ([foundations.md](foundations.md#ink-peach-and-sky)).
3. **States read by shape and word, never by a dot.** A state is a status mark drawn from short strokes plus its
   word; presence is the avatar's ring and unread the title's weight
   ([status-identity.md](status-identity.md#status-marks)).
4. **Nothing on the left edge.** Selection, state and severity fill the whole item or use a mark, badge or tile;
   never a stripe down a box's left edge ([foundations.md](foundations.md#no-left-edge-stripes)).
5. **Common actions on the surface.** The actions people use most are visible buttons beside what they act on;
   menus hold the rare ones ([controls.md](controls.md#surface-the-common-actions)).
6. **Real identity.** An agent is its maker's logo, a person their avatar ringed in their member colour, a workspace
   its icon ([status-identity.md](status-identity.md)).
7. **Short words.** A label and at most one line of help; detail folds away; one name per thing; the real error,
   word for word ([wording.md](wording.md)).
8. **Everything level, nothing deformed.** Mark and word sit level and labels sit in the middle of their box. Long
   names truncate; nothing clips, overlaps or stretches from 360px to 1920px and beyond
   ([foundations.md](foundations.md#alignment), [layout.md](layout.md#widths)).
9. **Flexible panels.** A session's tools form a workbench: several panels open at once, split, dragged and expanded
   ([workbench.md](workbench.md)).
10. **Cheap at rest.** An idle page does next to nothing. Only live things move, with `transform` and `opacity`, and
    reduced motion stops all of it ([motion.md](motion.md#idle-budget)).

## Pages

| Page | Holds |
| --- | --- |
| [tokens.md](tokens.md) | Every token by name and value: colour, type, radius, shadow, size, motion, component values; how to add one. |
| [foundations.md](foundations.md) | Colour roles, contrast, type, alignment, shape, surfaces and elevation, density, icons, the two bans. |
| [motion.md](motion.md) | Motion patterns and where each is used, live loops, the launch splash, reduced motion, the idle budget. |
| [components.md](components.md) | Every shared component: the part it draws, its file, the props the pages use. |
| [controls.md](controls.md) | Buttons, row actions, matching a control to a choice, segmented controls, levels, tabs, chips, filtering, counts, keycaps, menus, tooltips, hover cards. |
| [forms.md](forms.md) | Form layout, fields, the time field, selects, checkboxes, radios, switches. |
| [surfaces.md](surfaces.md) | Cards, rows, tables, icon tiles and wells, panels, dialogs, sheets, popovers, toasts, notices, empty states, loading, steps, diffs, charts, lanes. |
| [chat.md](chat.md) | A session's chat: the composer, messages, steps, request and moment cards, the dock. |
| [status-identity.md](status-identity.md) | Session states, whose move, the Needs you rule, actions by state, the state badge, other objects, status marks, presence and unread, avatars, member colours, workspace icons, agent logos. |
| [status-marks.md](status-marks.md) | The status marks: their drawings, motion, sizes and alignment; adding a mark. |
| [layout.md](layout.md) | The app frame, page templates and the page head, widths, the phone layout, overlays, focus and keyboard. |
| [workbench.md](workbench.md) | A session's page: its toolbar, chat card and panels, and how they open, move, resize and fold. |
| [wording.md](wording.md) | Voice, the glossary, where detail goes, buttons, notices, errors, numbers and time, separators in text. |
| [screens.md](screens.md) | Each area of the app: its job, template, pieces, states and decisions. |
| [checklist.md](checklist.md) | What to check before a UI change is done, and what the tests enforce. |

Each rule has one home, on the page the table names; other pages link to it.

## How to add or change UI

1. Read the screen's section in [screens.md](screens.md), then find its template in
   [layout.md](layout.md#page-templates). A new screen picks the template that matches its job, takes its page head
   and workspace scope from [layout.md](layout.md#page-head), and finds its place in the frame by
   [layout.md](layout.md#top-bar): most new areas are a view of an existing one. Add its section to screens.md.
2. Compose it from the shared components in [components.md](components.md), as [controls.md](controls.md),
   [forms.md](forms.md) and [surfaces.md](surfaces.md) draw them. Pass `variant`, `size` or `tone`; never restyle a
   component in place. A part with no component yet is built once in `web/src/components/ui/` and added to
   components.md.
3. Use tokens only: no literal colour, size, radius, shadow, duration or curve ([tokens.md](tokens.md)). A value the
   tokens lack is a new token, added as [tokens.md](tokens.md#adding-a-token) says.
4. Write every word by [wording.md](wording.md): the glossary's names, verb-first labels, one help line, the real error.
5. Cover every state: empty, loading, error, long names, a window of 1180, 1440 and 1920px, the phone layout, keyboard
   and focus, reduced motion.
6. Go through [checklist.md](checklist.md).
7. Take dark-mode pictures at desktop and phone width for the pull request (`engineering/testing.md`, "Pictures for a
   pull request") and get the design review that `AGENTS.md` asks for.

## Changing the system

The system changes in the same pull request as the code that needs the change, never as a one-off in one screen.

- **A value.** Change the token in `web/src/index.css` or `web/src/motion.css` and its row in
  [tokens.md](tokens.md). Every screen that names the token follows.
- **A rule.** Change it on the page that owns it, and fix the pages that link to it. Do not restate it elsewhere,
  here or in any other guide.
- **A component.** Change it in `web/src/components/ui/` and on its page. Some have a copy in the edge's own pages
  ([components.md](components.md#the-edge)); change it there too.
- **A heading.** Other documents link to headings, so keep them short and stable. When one must change, fix every
  link to it in the same pull request.
- Show the screens a system change touches in the pull request's pictures, so the design review sees its reach.

## Where the code lives

| Path | Holds |
| --- | --- |
| `web/src/index.css`, `web/src/motion.css` | The tokens |
| `web/src/components/ui/` | The shared components ([components.md](components.md)) |
| `web/src/components/icons.ts` | Icons and one-colour agent marks |
| `web/src/lib/utils.ts` | `cn()`, `focusRing`, `fieldFocus`, and the `surface` and `field` helpers |
| `web/src/lib/motion.ts`, `web/src/lib/hooks.ts` | Script motion and the reduced-motion query |
| `web/src/lib/status.ts` | Each session state's word, colour, mark, group and sentence |
| `web/src/lib/needs-you.ts` | What lists under Needs you, and each item's action |
| `web/src/lib/format.ts` | Times, durations, sizes and money |
| `web/src/design-system.test.ts` | The checks that enforce this system ([checklist.md](checklist.md#what-the-tests-enforce)) |
