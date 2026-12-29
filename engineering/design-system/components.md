# Components

Every shared part the pages draw, the component that draws it and where it lives. All files are in
`web/src/components/ui/` unless the row says otherwise. Reach for the component before writing markup, and pass its
props instead of restyling it. The page in the last column holds the part's anatomy and rules.

A part marked "none yet" has no shared component. Build it once in `web/src/components/ui/`, then name it here and on
its page in the same pull request. Never build a second copy of a part that has a row here.

## Controls

| Part | Component (file) | Props the pages use | Rules |
| --- | --- | --- | --- |
| Button, icon button | `Button` (`button.tsx`) | `variant`: `primary`, `secondary`, `ghost`, `danger`, `link`, `quiet`; `size`: `lg`, `md`, `sm`, `card`, `header`, or `icon`, `icon-sm`; `label` (required for an icon button), `hint`, `busy` | [controls.md](controls.md#buttons) |
| Copy button | `CopyButton` (`copy-button.tsx`) | `text`; `label` for the icon button, or words as `children` with `variant` and `size` | [controls.md](controls.md#buttons) |
| Label swap, icon swap | `TextSwap`, `IconSwap` (`text-swap.tsx`) | The state that keys the swap | [motion.md](motion.md#content-swap) |
| Field, text area | `Input` (`input.tsx`), `Textarea` (`textarea.tsx`), in `FormField` (`form-field.tsx`) with `Label` (`label.tsx`) | `FormField`: `label`, `optional`, `action` (a control at the label row's trailing end), `help`, `error` (replaces the help) | [forms.md](forms.md#fields) |
| Search field | `SearchField` (`input.tsx`) | The input's props; `className` places the box; `children` sit at its trailing end | [forms.md](forms.md#fields) |
| Time field | None yet | | [forms.md](forms.md#fields) |
| Select | `Select`, `SelectTrigger`, `SelectContent`, `SelectItem` (`select.tsx`) | `SelectTrigger`: `look`: `field`, `pill`, `quiet`, and `fold`; `SelectItem`: `description`, `detail` | [forms.md](forms.md#selects-and-comboboxes) |
| Popover and its field trigger | `Popover`, `PopoverContent`, `PopoverFieldTrigger` (`popover.tsx`) | `PopoverFieldTrigger`: `look`: `field`, `pill` | [surfaces.md](surfaces.md#popovers) |
| Checkbox | `Checkbox` (`checkbox.tsx`) | | [forms.md](forms.md#checkboxes) |
| Radio, choice card | `RadioGroup`, `Radio`, `ChoiceCard`, `RadioMark` (`radio.tsx`) | `ChoiceCard`: `label`, `description`, or a fuller body as children; `RadioMark` alone inside another surface that is the radio item | [forms.md](forms.md#radios-and-choice-cards) |
| Switch | `Switch` (`switch.tsx`) | `size`: `compact` in list rows and dense panels | [forms.md](forms.md#switches) |
| Slider | `Slider` (`slider.tsx`) | `value`, `min`, `max`, `step`; `onChange` for each step, `onRelease` to save | [controls.md](controls.md#sliders) |
| Segmented control | `RadioPills`, `RadioPillsItem` (`radio-pills.tsx`); the glide is `SlidingIndicator` (`sliding-indicator.tsx`) | | [controls.md](controls.md#segmented-controls) |
| Level | `LevelBars` (`level-bars.tsx`), `LevelTrack` (`level-track.tsx`) | `label`, `value`, `onValueChange`; `LevelBars`: `levels`, `emptyLabel`, `offScale`, `icon`, `fold`; `LevelTrack`: `stops`, each with `hint` and an optional `icon` and `tone="warning"` | [controls.md](controls.md#levels) |
| In-panel tabs | `Tabs`, `TabsList`, `TabsTrigger`, `TabsContent` (`tabs.tsx`) | `look`: `underline`, `segmented` | [controls.md](controls.md#tabs) |
| Count | `CountBadge` (`count-badge.tsx`) | `tone`: `needs-you`, `done` | [controls.md](controls.md#counts-and-tags) |
| Input chip | `InputChip` (`input-chip.tsx`) | `removeLabel` (Remove Session state), `onRemove` | [controls.md](controls.md#input-chips) |
| Tag | `Badge` (`badge.tsx`) | `tone`: a state's tone, `neutral` or `warning` | [controls.md](controls.md#counts-and-tags) |
| Keycap | `Kbd` (`kbd.tsx`) | | [controls.md](controls.md#keycaps) |
| Menu | `Menu`, `MenuTrigger`, `MenuContent`, `MenuItem`, `MenuCheckboxItem`, `MenuRadioGroup`, `MenuRadioItem`, `MenuShortcut`, `MenuLabel`, `MenuSeparator`, `MenuSub` (`menu.tsx`) | `MenuItem`: `tone="danger"`, `icon`, `description`; `MenuRadioItem`: `icon`, `description` | [controls.md](controls.md#menus) |
| Suggestion row | `SuggestionRow` (`suggestion-row.tsx`), an option of the list a text box opens while it keeps focus | `id`, `active`, `onPick` | [chat.md](chat.md#the-composer) |
| Tinted text in a text area | `TextareaMirror` (`web/src/components/textarea-mirror.tsx`) | `box`, `body`, `ranges`, each with its `fill` and an optional `color` | [forms.md](forms.md#mentioning-people) |
| Command palette items | `Command`, `CommandInput`, `CommandList`, `CommandGroup`, `CommandItem` (`command.tsx`) | | [controls.md](controls.md#command-items) |
| Tooltip | `Tooltip` (`tooltip.tsx`) | | [controls.md](controls.md#tooltips) |
| Resize handle | `Splitter` (`splitter.tsx`) | | [workbench.md](workbench.md#resizing) |

## Surfaces

| Part | Component (file) | Props the pages use | Rules |
| --- | --- | --- | --- |
| Card | `Card`, `CardTitle`, `CardControls` (`card.tsx`) | | [surfaces.md](surfaces.md#cards) |
| List row | `ListRow` (`list-row.tsx`) | | [surfaces.md](surfaces.md#rows-and-lists) |
| Inset list | `InsetList`, `InsetListItem` (`inset-list.tsx`) | | [surfaces.md](surfaces.md#inset-list) |
| Table | None yet: rows on a card | | [surfaces.md](surfaces.md#tables) |
| Fold | `Collapsible`, `CollapsibleTrigger`, `CollapsibleContent` (`collapsible.tsx`); the "How it works" fold is `HowItWorks` there | | [surfaces.md](surfaces.md#folds) |
| Panel header | `PaneHeader` (`pane-header.tsx`) | | [surfaces.md](surfaces.md#panels) |
| Side panel | `SidePanel`, `SidePanelToggle` (`web/src/components/shell/side-panel.tsx`) | `SidePanel`: `label`, `tab` (an icon and the view's name), `actions` | [layout.md](layout.md#main-panel-and-side-panel) |
| Page body | `PageBody` (`page-body.tsx`) | `width`: `settings` (a 658px column), `md`, `lg`, `xl` | [layout.md](layout.md#page-head) |
| Group heading | `SectionLabel` (`section-label.tsx`) | | [tokens.md](tokens.md#scale) |
| Settings section and row | `SettingsSection`, `SettingRow` (`web/src/routes/settings/layout.tsx`) | `SettingsSection`: `title`, `scope`, `description`, `tone="danger"`; `SettingRow`: `label`, `help`, `control`, `labelFor` | [layout.md](layout.md#page-templates) |
| Dialog | `Dialog`, `DialogContent`, `DialogHeader`, `DialogTitle`, `DialogDescription`, `DialogFooter` (`dialog.tsx`) | `DialogContent`: `variant` (`center`, `bottom`, `side`), `size` (`sm` 400px, `md` 480px, `lg` 640px) | [surfaces.md](surfaces.md#dialogs) |
| Alert dialog | `AlertDialog`, `AlertDialogContent`, `AlertDialogAction`, `AlertDialogCancel` (`alert-dialog.tsx`); the confirm that holds open while the server works is `Confirm` (`web/src/components/confirm.tsx`) | `AlertDialogContent` `size` (`sm` by default); `AlertDialogAction` `variant` (`primary` by default, `danger` for a loss); `AlertDialogFooter` `escapeHint` (`false` while the action runs or where Escape keeps nothing); `Confirm` `tone="danger"` | [surfaces.md](surfaces.md#dialogs) |
| Slide-out | `SlideOut` (`slide-out.tsx`) | | [surfaces.md](surfaces.md#sheets) |
| Toast | `Toaster` (`toast.tsx`) shows them; code calls `toast()` from `sonner` | | [surfaces.md](surfaces.md#toasts) |
| Banner, callout | `Callout`, `CalloutRow` (`callout.tsx`); a failure with Retry is `FailureCallout` (`failure-callout.tsx`) | `tone` (a session state's tone or `warning`), `title` (the sentence), the detail as children, `blockDetail` when that is a list, `actions`, `actionsBelow` when it holds a well; `icon={false}` for a notice folded to a row | [surfaces.md](surfaces.md#banners-and-callouts) |
| Icon tile | `IconTile` (`icon-tile.tsx`) | | [surfaces.md](surfaces.md#icon-tiles-and-wells) |
| Empty state | `EmptyState` (`empty-state.tsx`) | `icon`, `title`, the line as children, `action` | [surfaces.md](surfaces.md#empty-states) |
| Skeleton | `Skeleton` (`skeleton.tsx`) | Its size, as classes | [surfaces.md](surfaces.md#loading) |
| Spinner | `Spinner` (`spinner.tsx`) | `label`; `size` 12, 14, 16 or 20 | [motion.md](motion.md#loading) |
| Progress bar, meter | `ProgressBar` (`progress-bar.tsx`) | `value`, `max`, `role`: `meter` or `progressbar` | [surfaces.md](surfaces.md#loading) |
| Step bar, step list | `StepIndicator` (`step-indicator.tsx`) | `steps`, `current`, `failed`; a wizard's bar adds `results`, `reached`, `skipped` and `onJump` | [surfaces.md](surfaces.md#steps) |
| Frame outside the app | `OutsideFrame` (`web/src/components/shell/outside-frame.tsx`) | `leading` and `trailing` controls in its top bar | [layout.md](layout.md#outside-the-app) |
| Stat tile | `StatTile`, `StatUnit` (`stat-tile.tsx`) | `spark`, `warning`; `StatUnit` for the unit after the figure | [surfaces.md](surfaces.md#charts) |
| Chart | `ChartContainer`, `ChartTooltipContent`, `ChartLegend` (`chart.tsx`) | | [surfaces.md](surfaces.md#charts) |
| Code, code block, well | `Code`, `CodeBlock`, `well` (`code.tsx`) | `well`: the one surface class of every well | [surfaces.md](surfaces.md#code-and-diffs) |
| Drop zone | `DropZone` (`drop-zone.tsx`) | | [motion.md](motion.md#confirmations) |
| Scroll fade | `FadeStrip` (`fade-strip.tsx`) | | [surfaces.md](surfaces.md#rows-and-lists) |
| Live shimmer | `Shimmer` (`shimmer.tsx`) | | [motion.md](motion.md#loading) |
| Checkpoints of a start | `LaunchTrack`, `useCheckpoint` (`web/src/components/launch/launch-track.tsx`) | `at`, the step under way; `agent`; `id`, the session, keeps its times; `began` | [chat.md](chat.md#a-start) |
| Stream field | `StreamField` (`web/src/components/stream-field.tsx`) | `around` (returns the element it parts around), `strength` (`full`, `calm`), `enter`, `leave` (`surge`; `{ ripple }` and `{ comb }`, each a function of the field's own rectangle that answers the ring's start or the terminal's rows), `onGone` | [surfaces.md](surfaces.md#stream-field) |
| Server words | `ServerText` (`server-text.tsx`) | | [wording.md](wording.md#errors) |
| Relative time | `RelativeTime` (`relative-time.tsx`) | `at`, `compact` | [wording.md](wording.md#numbers-and-time) |

## Chat

| Part | Component (file) | Props the pages use | Rules |
| --- | --- | --- | --- |
| Request card | `RequestCard`, `RequestTimeBar`, `listedRequest` (`request-card.tsx`); answers `RequestActions`, `RequestAction`, numbered `AnswerRows`, `listedFooter` (`request-choice.tsx`); rows `RequestRows`, `RequestRow` (`request-section.tsx`) | `tone`, `badge`, `lineage` | [chat.md](chat.md#request-cards) |
| Steps in a turn | `StepsHeader`, `StepRow`, `StepLine`, `StepStatus`, `StepChip` (`steps.tsx`) | | [chat.md](chat.md#work-and-steps) |
| Messages and event rows | `MessageRow`, `AssistantRow`, `WorkGroup`, `EventRow` (`timeline.tsx`) | | [chat.md](chat.md#messages) |
| Markdown | `Markdown` (`markdown.tsx`) | | [chat.md](chat.md#messages) |
| Composer box | `ComposerBox`, `SendActions`, `StopButton`, `Tip` (`web/src/routes/run/composer-box.tsx`); the folds `toolFold`, `sendFold`, `shelfFold`, `toolSquare` (`composer-fold.ts`); a session's shelf and tray `SessionShelf`, `SessionTray` (`session-tray.tsx`); New session's box is `LaunchBox` (`web/src/components/launch/launch-box.tsx`) | `ComposerBox`: `label` (Message the agent, or Task), `placeholder`, `images`, `tools` (the row's controls that fold), `send` (Dictate and the send slot), `shelf`, `stop` (Interrupt, in the shelf), `tray`, `onSend` (Enter), `onEscape` (Esc in an empty box) | [chat.md](chat.md#the-composer) |
| Tray meters | `SessionMeters` (`web/src/routes/run/session-meters.tsx`), their Details rows `SandboxUse` (`details.tsx`), read through `useSystemStats` (`web/src/routes/insights/system/use-system-stats.ts`), one poll for the page | `active`: Chat is on screen | [chat.md](chat.md#the-composer) |
| Agent mail row | `MessageRow`, `MessageKindTile`, `Participants` (`web/src/components/messages/message-row.tsx`) | `flush` where the list pads its rows; `onThread`; `label` to rename a participant ("This session") | [chat.md](chat.md#work-and-steps) |

## Status and identity

| Part | Component (file) | Props the pages use | Rules |
| --- | --- | --- | --- |
| Status mark, state badge, state line, unread stroke | `StatusMark`, `StateBadge`, `StateLine`, `UnreadMark` (`status-dot.tsx`); a session's mark comes from `markOf` or `stateMark` in `web/src/lib/status.ts` | `tone`; `mark` (else the tone's own); `still`; `size` 12, 14, 16 or 20; `label` when it is the one copy of the word; `folded` on a badge with no room for its word | [status-identity.md](status-identity.md#status-marks) |
| Status pill and panel | `StatusPill`, `StatusPanel`, `StatusWatch` (`web/src/components/shell/status-pill.tsx`, `status-panel.tsx`) | `StatusPill` `compact` keeps the numbers alone | [screens.md](screens.md#the-status-pill) |
| Avatar | `Avatar` (`avatar.tsx`) | `name`; `member` (its `id`, `color`, `color_dark` and `picture`), never a colour; `presence` (`away`, `offline`); `control`; a size | [status-identity.md](status-identity.md#member-avatars) |
| Mention | `MentionText` (`web/src/components/mentions/mention-text.tsx`), a message's whole text with its mentions as chips, inline | `body`, `mentions` as the server sent them | [status-identity.md](status-identity.md#where-the-colour-shows) |
| Message text | `MessageText` (`web/src/components/mentions/message-text.tsx`), `MentionText` where the viewer reads the message itself; it marks their mention seen | `id` of the saved message, `body`, `mentions` | [dashboard-frontend.md](../dashboard-frontend.md#mentions) |
| People to mention | `PeopleList` in a popover, `PeopleRows` to lead a longer list (`web/src/components/mentions/people-list.tsx`), with `useMentionMenu` for the keys and `useMentionable` for the people | `id`, `people`, `active`, `onPick` | [forms.md](forms.md#mentioning-people) |
| Picked names in a box | `MentionTint` (`web/src/components/mentions/mention-tint.tsx`), beside the text area in a `relative` parent | `textarea`, `body`, `mentions` | [status-identity.md](status-identity.md#where-the-colour-shows) |
| Agent logo | `AgentGlyph` (`agent-glyph.tsx`) | The agent's registry key | [status-identity.md](status-identity.md#agent-logos) |
| Workspace icon | `WorkspaceIcon` (`workspace-icon.tsx`): the owner's picture, else the letter tile | `workspace` (its `id`, `name` and `icon`); `all` for All workspaces | [status-identity.md](status-identity.md#workspace-icons) |
| Icons | `web/src/components/icons.ts` | | [foundations.md](foundations.md#icons) |
| Helpers | `cn()`, `focusRing`, `focusRingInset`, `focusRingShown`, `fieldFocus`, `surface`, `field` in `web/src/lib/utils.ts` | | [layout.md](layout.md#focus-and-keyboard) |

## The edge

The edge's server-rendered pages repeat the measurements of `Button`, `Input`, `Label`, `Badge`, `InsetList`,
`Callout`, `EmptyState` and `Avatar` as plain CSS in `internal/edge/service/templates/edge.css`. A change to one of
them belongs there too, in the same pull request.

