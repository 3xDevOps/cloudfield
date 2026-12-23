import { Fragment, useRef, useState } from 'react'
import type * as React from 'react'
import { Ellipsis, LoaderCircle, User } from '@/components/icons'
import { RunCommandConfirmation } from '@/components/run-command-confirmation'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Menu, MenuContent, MenuItem, MenuLabel, MenuSeparator, MenuTrigger } from '@/components/ui/menu'
import { handoffCommands, runCommands, useCommandRunner } from '@/lib/commands'
import type { Command, RunCommandContext } from '@/lib/commands'
import { runLabel } from '@/lib/status'
import { useStore } from '@/store'
import { useCapability, useSelf, useStale } from '@/store/hooks'
import { stillWaiting } from '@/store/optimistic'
import type { RunRecord } from '@/store/runs'
import { UnreadMark } from '@/components/ui/status-dot'

const replaced = new Set(['inject'])
const closing = new Set(['release', 'close', 'kill', 'delete'])
// A row lists its closing verbs first, so the way to put a session away without deleting it sits beside Delete.
const rowClosing = new Set([...closing, 'archive', 'restore'])

export interface ExtraItem {
  id: string
  label: string
  Icon: React.ComponentType<{ className?: string }>
  onSelect: (returnTo: HTMLElement | null) => void
  description?: string
  /** A muted line above the item. */
  heading?: string
  disabled?: boolean
  /** Words for an accent dot on the item and the More button, such as `new answer`. */
  dot?: string
}

export interface MenuPoint {
  x: number
  y: number
  /** What had focus before the menu opened, a keyboard opener for instance. */
  returnTo: HTMLElement | null
}

export function RunActions({ run, leading, views = [], extra = [], compact = false, at, onAtClose, row = false, returnTo }: {
  run: RunRecord
  /** A session action kept above even the phone's list of views. */
  leading?: ExtraItem | null
  /** Places to go, listed above the commands under their own label. */
  views?: ExtraItem[]
  extra?: ExtraItem[]
  compact?: boolean
  /** Opens the same menu at this viewport point, as a right-click does. */
  at?: MenuPoint | null
  onAtClose?: () => void
  /** A session's row in a list: no More button, the closing verbs first, and Send a message, which the session's own page leaves to its composer. */
  row?: boolean
  /** Where focus goes back to with no More button, read when it returns: the row may have been redrawn since. */
  returnTo?: () => HTMLElement | null
}) {
  const paused = useStore((s) => s.pausedRuns[run.id])
  const predicting = useStore((s) => Boolean(s.predicting[run.id]))
  const waiting = useStore((s) => s.predicting[run.id]?.waiting === true)
  const members = useStore((s) => s.members)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const cap = useCapability()
  const self = useSelf(run.workspace_id)
  const stale = useStale()
  const perform = useCommandRunner()
  const [asking, setAsking] = useState<Command | null>(null)
  const [handoff, setHandoff] = useState(false)
  // The ref locks synchronously, including two activations before React paints.
  const inFlight = useRef(false)
  const [running, setRunning] = useState<string | null>(null)
  const [menuOpen, setMenuOpen] = useState(false)
  const trigger = useRef<HTMLButtonElement>(null)
  const openingDialog = useRef(false)

  const dot = [...views, ...extra].find((entry) => entry.dot)?.dot
  const context: RunCommandContext = { run, paused, cap, members, self, steerOthers, predicting, stale }
  const commands = runCommands(context).filter((command) => row || !replaced.has(command.id))
  const handoffs = handoffCommands(context)
  const last = row ? rowClosing : closing
  const everyday = commands.filter((command) => !last.has(command.id))
  const ending = commands.filter((command) => last.has(command.id))

  const start = (command: Command) => {
    if (inFlight.current || command.disabled) return
    if (command.predict && !command.closes) {
      void perform(command)
      return
    }
    inFlight.current = true
    setRunning(command.id)
    void perform(command).finally(() => {
      inFlight.current = false
      setRunning(null)
    })
  }

  const restoreFocus = (event: Event) => {
    event.preventDefault()
    ;(trigger.current ?? returnTo?.())?.focus()
  }

  const extraItem = (entry: ExtraItem) => (
    <Fragment key={entry.id}>
      {entry.heading && <MenuLabel className="text-ui-sm font-normal">{entry.heading}</MenuLabel>}
      <MenuItem
        disabled={entry.disabled}
        description={entry.description}
        icon={<entry.Icon aria-hidden />}
        onSelect={() => entry.onSelect(trigger.current)}
      >
        {entry.label}
        {entry.dot && <UnreadMark label={entry.dot} className="ml-auto" />}
      </MenuItem>
    </Fragment>
  )

  const item = (command: Command) => (
    <MenuItem
      key={command.id}
      tone={command.confirm?.danger && command.id !== 'release' ? 'danger' : undefined}
      disabled={running !== null || command.disabled}
      onSelect={() => {
        if (inFlight.current || command.disabled) return
        openingDialog.current = Boolean(command.confirm) || !command.done
        if (command.confirm) setAsking(command)
        else start(command)
      }}
    >
      <command.Icon aria-hidden />
      {command.label}
    </MenuItem>
  )

  // An item that moved focus on purpose, into a dialog or a field, keeps it.
  const keepDialogFocus = (event: Event) => {
    const focused = document.activeElement
    const moved = focused && focused !== document.body && !(event.currentTarget as Node).contains(focused)
    if (!openingDialog.current && !moved) return
    openingDialog.current = false
    event.preventDefault()
  }

  const items = (
    <>
      {waiting && (
        <MenuItem disabled icon={<LoaderCircle className="animate-spin motion-reduce:animate-none" aria-hidden />}>
          {stillWaiting}
        </MenuItem>
      )}
      {stale && <MenuItem disabled>Reconnect to act</MenuItem>}
      {row && <MenuLabel className="max-w-64 truncate text-ui-sm">{runLabel(run)}</MenuLabel>}
      {row && ending.map(item)}
      {row && ending.length > 0 && <MenuSeparator />}
      {leading && <>{extraItem(leading)}<MenuSeparator /></>}
      {views.length > 0 && (
        <>
          {!row && <MenuLabel>Views</MenuLabel>}
          {views.map(extraItem)}
          <MenuSeparator />
        </>
      )}
      {everyday.map(item)}
      {handoffs.length > 0 && (
        <MenuItem
          disabled={running !== null || stale}
          onSelect={() => {
            if (inFlight.current) return
            openingDialog.current = true
            setHandoff(true)
          }}
        >
          <User aria-hidden />
          Hand off…
        </MenuItem>
      )}
      {extra.length > 0 && (everyday.length > 0 || handoffs.length > 0) && <MenuSeparator />}
      {extra.map(extraItem)}
      {!row && ending.length > 0 && <MenuSeparator />}
      {!row && ending.map(item)}
    </>
  )

  return (
    <>
      {!row && (
      <Menu
        open={menuOpen}
        onOpenChange={(open) => {
          // Views stay reachable while a command runs; the commands themselves are disabled.
          if (open && inFlight.current && views.length === 0) return
          setMenuOpen(open)
        }}
      >
        <MenuTrigger asChild>
          {compact ? (
            <Button ref={trigger} variant="ghost" size="icon" label={dot ? `More, ${dot}` : 'More'} aria-disabled={(running !== null && views.length === 0) || undefined}>
              {running !== null ? <LoaderCircle className="animate-spin motion-reduce:animate-none" /> : <Ellipsis />}
              {dot && <UnreadMark className="pointer-events-none absolute top-1 right-0.5 coarse:top-3 coarse:right-2" />}
            </Button>
          ) : (
            <Button ref={trigger} variant="ghost" size="sm" aria-disabled={running !== null || undefined}>
              {running !== null ? <LoaderCircle className="animate-spin motion-reduce:animate-none" aria-hidden /> : <Ellipsis aria-hidden />}
              More
            </Button>
          )}
        </MenuTrigger>
        <MenuContent align="end" onCloseAutoFocus={keepDialogFocus}>
          {items}
        </MenuContent>
      </Menu>
      )}

      {at && (
        <Menu key={`${at.x},${at.y}`} open modal={false} onOpenChange={(open) => !open && onAtClose?.()}>
          <MenuTrigger asChild>
            <span aria-hidden className="pointer-events-none fixed size-0" style={{ left: at.x, top: at.y }} />
          </MenuTrigger>
          <MenuContent
            aria-label="Session actions"
            aria-labelledby={undefined}
            align="start"
            sideOffset={0}
            onCloseAutoFocus={(event) => {
              const opening = openingDialog.current
              keepDialogFocus(event)
              if (opening || event.defaultPrevented) return
              event.preventDefault()
              const to = at.returnTo ?? returnTo?.()
              if (to?.isConnected) to.focus()
            }}
          >
            {items}
          </MenuContent>
        </Menu>
      )}

      {asking?.confirm && (
        <RunCommandConfirmation
          run={run}
          command={{ ...asking, confirm: asking.confirm }}
          onConfirm={() => start(asking)}
          onClose={() => setAsking(null)}
          onCloseAutoFocus={restoreFocus}
        />
      )}

      {handoff && (
        <Dialog open onOpenChange={() => setHandoff(false)}>
          <DialogContent onCloseAutoFocus={restoreFocus}>
            <DialogHeader icon={<User />}>
              <DialogTitle>Hand off this session</DialogTitle>
              <p className="truncate text-ui font-medium text-text" title={runLabel(run)}>{runLabel(run)}</p>
              <DialogDescription>Whoever you pick owns it from here on.</DialogDescription>
            </DialogHeader>
            <InsetList aria-label="Hand off to">
              {handoffs.map((command) => (
                <InsetListItem
                  key={command.id}
                  aria-disabled={running !== null || undefined}
                  className="min-h-10 py-2 text-ui coarse:min-h-11"
                  onOpen={() => {
                    if (inFlight.current) return
                    setHandoff(false)
                    start(command)
                  }}
                >
                  <command.Icon aria-hidden className="size-3.5 shrink-0 text-icon-faint" />
                  <span className="min-w-0 break-words">{command.label}</span>
                </InsetListItem>
              ))}
            </InsetList>
          </DialogContent>
        </Dialog>
      )}
    </>
  )
}
