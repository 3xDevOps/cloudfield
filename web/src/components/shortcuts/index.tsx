import { Fragment, useId } from 'react'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { useAssistantAvailable } from '@/components/assistant/button'
import { Kbd } from '@/components/ui/kbd'
import { SectionLabel } from '@/components/ui/section-label'
import { Button } from '@/components/ui/button'
import { useReturnFocus } from '@/lib/hooks'
import type { KeyScope } from '@/lib/key-scope'
import {
  formatKeys,
  isSingleKey,
  keybindings,
  listed,
  shortcutLabel,
  useKeybindings,
} from '@/lib/keybindings'
import { cn, focusRingInset } from '@/lib/utils'
import { useStore } from '@/store'

const scopeNames: Record<KeyScope, string> = {
  global: 'Everywhere',
  run: 'In a session',
  browser: 'In a session’s Browser',
  card: 'On a focused board card',
  request: 'On a request card',
  'needs-you': 'On Needs you',
  review: 'On Review',
  composer: 'In the composer',
  launch: 'In New session',
}

/** A row's keys, written `A then B` for a sequence, `A or B` for alternatives and `A to B` for a range. */
type Entry = [keys: string, description: string]

interface Group {
  name: string
  /** Where the group's keys answer, when its name alone does not say. */
  when?: string
  entries: Entry[]
}

/** The keybinding table, grouped by scope, minus what does nothing here; two keys for one action share a row. */
function bindingGroups(singleKeys: boolean): Group[] {
  return (Object.keys(scopeNames) as KeyScope[])
    .map((scope) => {
      const rows = new Map<string, string>()
      for (const binding of keybindings) {
        if (binding.scope !== scope || !listed(binding) || (!singleKeys && isSingleKey(binding)) || /^tile-focus-[2-9]$/.test(binding.id)) continue
        const keys = `${shortcutLabel(binding.id)}${binding.id === 'tile-focus-1' ? ' to 9' : ''}`
        const other = rows.get(binding.label)
        rows.set(binding.label, other ? `${other} or ${keys}` : keys)
      }
      return { name: scopeNames[scope], entries: [...rows].map(([description, keys]): Entry => [keys, description]) }
    })
    .filter((group) => group.entries.length > 0)
}

// Keys the focused control owns itself, outside the table; the assistant's resize handle only while it shows.
const localGroups = (assistant: boolean): Group[] => [
  {
    name: 'Tabs and dividers',
    when: 'When a tab strip or a resize handle has focus',
    entries: [
      ['← or → or Home or End', 'Move along a tab strip; Enter or Space opens the focused tab'],
      [
        '← or → or ↑ or ↓',
        `Resize ${assistant ? 'the sidebar, the assistant' : 'the sidebar'} or a terminal 16px a press; Home and End are its limits, Enter collapses the sidebar`,
      ],
    ],
  },
  {
    name: 'Sidebar',
    when: 'On a session that has focus',
    entries: [[formatKeys('$mod+Enter'), 'Open the session to the side of the focused tile']],
  },
  {
    name: 'Changes',
    when: 'On a line number that has focus',
    entries: [
      [`${formatKeys('ArrowUp')} or ${formatKeys('ArrowDown')}`, 'Move between the lines of a file'],
      [`${formatKeys('Shift+ArrowUp')} or ${formatKeys('Shift+ArrowDown')}`, 'Select a range of lines'],
      [formatKeys('Enter'), 'Comment on the line or the range'],
      [formatKeys('$mod+Enter'), 'Pin the comment being written; Esc closes an empty one'],
    ],
  },
  {
    name: 'Files',
    when: 'Anywhere on the Files page; in a session, while focus is in Files',
    entries: [
      [formatKeys('$mod+P'), 'Go to a file by its name'],
      [formatKeys('$mod+Shift+F'), 'Find text in every file of the location'],
      [formatKeys('$mod+S'), 'Save the open file'],
      [formatKeys('Alt+KeyZ'), 'Turn word wrap on or off in the editor'],
    ],
  },
  {
    name: 'Terminal',
    when: 'In the terminal that has focus',
    entries: [
      ['Ctrl+Shift+C', 'Copy; a plain Ctrl+C copies too when text is selected'],
      ['Ctrl+Shift+V', 'Paste; a plain Ctrl+V works as well'],
      ['Ctrl+Shift+F', 'Find; Enter for the next match, Shift+Enter back, Esc closes'],
      [`${formatKeys('$mod+=')} or ${formatKeys('$mod+-')}`, `Resize every terminal; ${formatKeys('$mod+0')} restores the default`],
    ],
  },
]

function ShortcutKeys({ value }: { value: string }) {
  return (
    <span className="flex min-w-0 shrink-0 flex-wrap items-center justify-end gap-1 text-ui-xs text-muted" aria-label={value}>
      {value.split(/ (then|or|to) /).map((part, index) => (
        <Fragment key={`${part}-${index}`}>{index % 2 ? <span>{part}</span> : <Kbd>{part}</Kbd>}</Fragment>
      ))}
    </span>
  )
}

function ShortcutRow({ value, description }: { value: string; description: string }) {
  return (
    <div role="listitem" className="flex min-h-9 min-w-0 flex-wrap items-center justify-between gap-x-4 gap-y-1 border-b border-seam py-1.5 last:border-b-0">
      <span className="min-w-0 flex-[1_1_16rem] text-ui text-text">{description}</span>
      <ShortcutKeys value={value} />
    </div>
  )
}

function ShortcutGroup({ id, name, when, entries }: Group & { id: string }) {
  return (
    <section id={id} aria-labelledby={`${id}-name`}>
      <div className="sticky top-0 z-10 bg-raised pt-3 pb-1">
        <SectionLabel as="h3" id={`${id}-name`}>{name}</SectionLabel>
        {when && <p className="text-ui-sm text-muted">{when}</p>}
      </div>
      <div role="list">
        {entries.map(([value, description]) => (
          <ShortcutRow key={value} value={value} description={description} />
        ))}
      </div>
    </section>
  )
}

export function ShortcutsDialog() {
  const open = useStore((s) => s.shortcutsOpen)
  const setOpen = useStore((s) => s.setShortcutsOpen)
  const singleKeys = useStore((s) => s.singleKeyShortcuts)
  const assistant = useAssistantAvailable()
  useKeybindings('global', { shortcuts: () => setOpen(true) })
  const returnFocus = useReturnFocus()
  const id = useId()
  const groups = [...bindingGroups(singleKeys), ...localGroups(assistant)]

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogContent
        className="h-[min(660px,calc(100dvh-48px))] max-w-205 grid-rows-[auto_minmax(0,1fr)] gap-0 overflow-hidden p-0 max-md:h-[calc(100dvh-52px)]"
        onCloseAutoFocus={returnFocus.onCloseAutoFocus}
        onOpenAutoFocus={(event) => {
          returnFocus.onOpenAutoFocus()
          event.preventDefault()
          ;(event.currentTarget as HTMLElement).focus()
        }}
      >
        <DialogHeader className="mb-0 border-b border-seam px-4 pt-4 pr-12 pb-3.5">
          <DialogTitle>Keyboard shortcuts</DialogTitle>
          <DialogDescription>
            Single keys work when no field is focused. Shortcuts with Ctrl or Cmd also work in the terminal. Every command is in the command palette ({shortcutLabel('palette')}).
            {!singleKeys && ' Single-key shortcuts are off in Settings > Appearance.'}
          </DialogDescription>
        </DialogHeader>
        <div className="grid min-h-0 min-w-0 md:grid-cols-[13rem_minmax(0,1fr)]">
          <nav aria-label="Shortcut groups" className="min-h-0 overflow-y-auto border-r border-seam p-2 max-md:hidden">
            {groups.map((group, index) => (
              <Button
                key={group.name}
                variant="ghost"
                className="h-8 w-full justify-between gap-2 px-2.5 font-normal"
                onClick={() => document.getElementById(`${id}-${index}`)?.scrollIntoView({ block: 'start' })}
              >
                <span className="min-w-0 truncate">{group.name}</span>
                <span className="shrink-0 text-ui-sm text-muted tabular-nums">{group.entries.length}</span>
              </Button>
            ))}
          </nav>
          <div tabIndex={0} className={cn(focusRingInset, 'min-h-0 min-w-0 overflow-y-auto px-4 pb-3')}>
            {groups.map((group, index) => (
              <ShortcutGroup key={group.name} id={`${id}-${index}`} {...group} />
            ))}
          </div>
        </div>
      </DialogContent>
    </Dialog>
  )
}
