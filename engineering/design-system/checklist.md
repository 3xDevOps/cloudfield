# UI checklist

Go through this list before a UI change is called done; a reviewer ticks it on the pull request. Each line names the
rule and links the page that owns it.

## Tokens and components

- [ ] Every colour, size, radius, shadow, duration and curve is a token: no hex, `rgb`, Tailwind palette colour,
      arbitrary size or literal time in the code ([tokens.md](tokens.md)).
- [ ] A new value is a new token in both themes, in `cn()`, with its contrast pairs, and on
      [tokens.md](tokens.md#adding-a-token).
- [ ] Built from [components.md](components.md) with `variant`, `size` or `tone`; no restyled component, no bare
      `<button>` outside `web/src/components/ui/`; a new shared part is listed there.
- [ ] Icons come through `web/src/components/icons.ts`, one icon per idea ([foundations.md](foundations.md#icons)).
- [ ] A change to a component with an edge copy is repeated in `internal/edge/service/templates/edge.css`
      ([components.md](components.md#the-edge)).

## Colour and actions

- [ ] One ink (`primary`) button per view, and Cancel is never it ([controls.md](controls.md#one-main-action-per-view)).
- [ ] Peach shows only Needs you (mark, badge, count, countdown, a request card's ring): never a button fill, a link, a
      warning or decoration ([foundations.md](foundations.md#ink-peach-and-sky)).
- [ ] A warning is `--state-warning` with `TriangleAlert`, its text in `--text`; never peach
      ([foundations.md](foundations.md#warning)).
- [ ] Common actions are visible buttons beside what they act on; a menu or a hover-only control holds only rare ones
      ([controls.md](controls.md#surface-the-common-actions)).
- [ ] A control that cannot act fades to `--opacity-muted` and its tooltip says why
      ([controls.md](controls.md#every-control)).
- [ ] A state colour only reports that state; a member or agent colour never stands in for one
      ([foundations.md](foundations.md#state-colours)).
- [ ] Text holds 4.5:1 and marks and edges 3:1 on every surface they sit on; `--icon-faint` text only on `--chrome` and
      `--canvas` ([foundations.md](foundations.md#contrast)).

## Identity and status

- [ ] Agents show their makers' real logos, people their avatar, workspaces their icon; no generic bot or user icon for
      a known agent or person ([status-identity.md](status-identity.md)).
- [ ] No stripe, border or bar down the left edge of a card, row, callout, banner, quote or selected item
      ([foundations.md](foundations.md#no-left-edge-stripes)).
- [ ] No dot of any kind for status, thinking, presence, unread, control or updates. A state uses the shared status
      mark and state badge, never one drawn by hand; thinking is the sliding Working mark and a shimmering word
      ([foundations.md](foundations.md#no-glowing-dots), [status-identity.md](status-identity.md#status-marks)).
- [ ] Selected is `--selection` over the whole item with its text at weight 500; hover changes only the fill; no ring
      on a selected row ([foundations.md](foundations.md#surfaces)).
- [ ] A control that is on, chosen or current takes `bg-chosen` and `shadow-chosen` through its shared component, with
      its label and icon in `--text`; hover leaves it as it is ([controls.md](controls.md#on-chosen-and-current)).
- [ ] No state told by colour alone; a new state went through [Adding a state](status-identity.md#adding-a-state).
      Anything that is not a session shows its state as [other objects](status-identity.md#other-objects) do.

## Alignment and layout

- [ ] In every pill, button, chip, tab and row the mark and the word sit level and the label sits in the middle of its
      box, checked on a 2x crop in Chromium; every flex `<button>` names its `items-*` class
      ([foundations.md](foundations.md#alignment)).
- [ ] The screen uses its page template, and bars, rows and controls take their named heights
      ([layout.md](layout.md#page-templates), [tokens.md](tokens.md#size)).
- [ ] Every bordered or filled box has even inner space: top matches bottom and left matches right within 1px,
      measured to its letters, icons and the controls that draw a box. `boxSpacingProblems` (`web/e2e/layout-scan.ts`) checks every page at
      1440px and on a phone; a box that is uneven on purpose is listed there with the page that says why.
- [ ] Long names truncate or wrap cleanly; times, counts and buttons never wrap or get pushed out
      ([foundations.md](foundations.md#numbers-and-long-text)).
- [ ] At 1180, 1440 and 1920px wide nothing clips, overlaps or stretches, and capped columns stay centred
      ([layout.md](layout.md#widths)). `web/e2e/desktop-layout.spec.ts` scans every page from 1024 to 2560px for
      sideways scroll, text cut without an ellipsis and page titles out of line.
- [ ] Checked with the Larger text size, a very long or unbroken name and a right-to-left name
      ([foundations.md](foundations.md#numbers-and-long-text)).
- [ ] The phone layout (under 768px) works at 360 and 412px: every action reachable, 44px touch targets, no sideways
      page scroll ([layout.md](layout.md#phone)).

## Words

- [ ] Every term is the glossary's, one name per thing ([wording.md](wording.md#glossary)).
- [ ] Sentence case; buttons are a verb and an object; never Yes, No or OK ([wording.md](wording.md#buttons)).
- [ ] At most one line of help; detail in a "How it works" fold, a hover card or a guide link, never in a tooltip
      ([wording.md](wording.md#fold-detail-away)).
- [ ] The consequence of a risky or irreversible choice stays on the surface ([wording.md](wording.md#never-fold)).
- [ ] The real error, word for word, then the way out ([wording.md](wording.md#errors)).
- [ ] Facts on a line are joined with " / ", never a middle dot; next to a path, branch, URL, date, fraction or ratio a
      word or a comma joins them ([wording.md](wording.md#separators-in-text)).
- [ ] No em dash; an ellipsis is the single character "…".
- [ ] Times, durations, sizes and money come from `web/src/lib/format.ts`; changing digits use `tabular-nums`
      ([wording.md](wording.md#numbers-and-time)).

## States

- [ ] Empty: says what fills the place and offers the one action that does ([surfaces.md](surfaces.md#empty-states)).
- [ ] Loading: nothing for a fast load, then a skeleton shaped like the result; data on screen stays during a refresh
      ([surfaces.md](surfaces.md#loading)).
- [ ] Error: the real error where the problem is, with Retry ([surfaces.md](surfaces.md#banners-and-callouts)).
- [ ] Busy, disabled and read-only look as [controls.md](controls.md#buttons) and [forms.md](forms.md#fields)
      draw them.
- [ ] Checked in the light theme after the dark one, and in Chromium's forced-colors emulation: every edge still
      shows, through the transparent border each shadow-edged surface carries, never a `--seam` border under a shadow,
      and every selected, current or pressed item and every filled button keeps its edge
      ([foundations.md](foundations.md#surfaces-and-elevation)).

## Keyboard and focus

- [ ] Every action works from the keyboard; tab order follows the page; no positive `tabIndex`
      ([layout.md](layout.md#focus-and-keyboard)).
- [ ] The focus ring shows after keyboard navigation only, inset inside a clipped list.
- [ ] `Esc` closes the topmost thing only; dialogs, sheets and the palette trap focus and return it
      ([layout.md](layout.md#escape-and-focus-return)).
- [ ] Every icon button has a `label`; shortcuts print the platform's keys ([controls.md](controls.md#keycaps)).

## Motion and performance

- [ ] Motion answers a person's action or marks something live; nothing animates on first load, hydration, a replay
      or a session switch, except a session's first opening in a window ([motion.md](motion.md#principles)).
- [ ] Loops animate only `transform` and `opacity`, an SVG drawing through its outer `<svg>` or an HTML wrapper
      ([motion.md](motion.md#what-may-animate)).
- [ ] Under emulated reduced motion every animation stops and the final state shows at once
      ([motion.md](motion.md#reduced-motion)).
- [ ] The idle budget holds, measured as [motion.md](motion.md#measuring) says: at rest, under 60ms of main-thread work
      and 0 layouts a second with motion on, close to 0ms with reduced motion; `document.getAnimations()` lists only
      `transform` and `opacity` loops on live things; a drag commits React once, on release.

## Pictures and review

- [ ] The pull request opens with `## What it looks like`: dark-mode pictures at desktop and phone width, before and
      after where there was a before, test data only, on a branch that holds nothing else and linked by commit, then
      two plain lines on what a person can now do (`engineering/testing.md`, "Pictures for a pull request").
- [ ] A fresh-context reviewer gave the design review on dark pictures at the affected widths; each point is applied
      or answered, and the pictures are re-shot (`AGENTS.md`).
- [ ] A user-visible change updates its guide in `docs/` in the same pull request.
- [ ] A change to a token, rule or component updates its page in this folder in the same pull request
      ([README.md](README.md#changing-the-system)).

## What the tests enforce

`web/src/design-system.test.ts` scans every non-test source file under `web/src` and fails on:

| Rule | Fails on |
| --- | --- |
| Type scale | `text-xs` to `text-9xl`, `text-base`, or an arbitrary size such as `text-[13px]` |
| Token colours | Tailwind palette colours (`bg-gray-100`, `text-white`) or arbitrary hex, `rgb`, `hsl` or `oklch` colours |
| Sentence case | `uppercase`; the eyebrow's case lives in the `text-eyebrow` utility |
| No HeroUI | Any `@heroui/` import |
| Icons through `components/icons` | A `lucide-react` import outside `web/src/components/icons.ts` |
| One name per icon | lucide aliases such as `XIcon`, `Loader2`, `AlertTriangle` or `MoreHorizontal` |
| No bare buttons | `<button` outside `components/ui/`; use `Button` |
| No opacity on rows | `opacity-*` in `components/shell/` and `routes/board/`; a receding row uses `text-recede` |
| No `group-has` or `peer-has` | Either prefix: it compiles to a `:has()` Chromium re-checks on DOM changes far away |
| Token names | Colour names that are not tokens and render nothing, such as `bg-background`, `text-primary`, `border-input` |
| Retired tokens | `shadow-button-hover`, `--title-size`, `font-title`, `--blur-fade`, `duration-270`, `animate-thinking`, `duration-1200`, `agent-cursor`, which render nothing |

The colour rule reads class names only: a hex value in a style prop, a constant or plain CSS passes the test and is a
review rule ([tokens.md](tokens.md#where-tokens-live)). It also fails when a `:has()` in `index.css` or `motion.css` is
not anchored to an element, when `bg-selection` or `bg-chosen` there loses its forced-colors edge or `bg-chosen`'s
edge would hide a focus ring, when a looping keyframe there animates anything but `transform` and `opacity`, when an
icon is not drawn at stroke 1.75, or when a `text-*` or `bg-*` class in `components/ui/` names no token.

In both themes it checks these contrast pairs: `--text` and `--text-muted` on every surface and on `--selection` over
`--chrome`, `--canvas`, `--soft` and `--raised`;
`--text-recede` and `--text-unread` on `--chrome` and `--hover-chrome`; `--icon-faint` on `--chrome` and `--canvas`;
`--accent-text` on `--canvas` and `--chrome`; each state colour, the warning and the diff colours as text on `--canvas`;
each state colour, the warning and the accent on its own soft fill; `--accent-mark`, `--control-border`, `--focus-ring`,
the agent tints, the chart series and a focused field's ring at 3:1 on the surfaces they sit on; `--text-muted` and
`--state-failed` on a neutral Trace span over `--chrome`; `--text` on a lane bar, on the sticky note and
over the control bar's dots. A selected row stands apart from one under the pointer (1.05:1) on `--canvas` and
`--chrome`. An on control's fill stands 1.5:1 from `--chrome`, `--canvas`, `--soft` and `--raised` and 1.2:1 from
the hover fill there, its ring 3:1, `--text` on it 4.5:1 and `--text-muted` 3:1; `--text` and `--text-muted` stand
1.7:1 apart. Member colours are data and are not checked. No agent tint may equal a state, accent or action colour, and no series a line chart uses (1 to 5
and 8) the action colour. A rule may list files that predate it; it fails when a listed file complies, so lists shrink.
