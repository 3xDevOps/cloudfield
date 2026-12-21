import { useLayoutEffect, useRef } from 'react'
import type * as React from 'react'
import { assistantLabel, assistantTriggerID, useAssistantAvailable } from '@/components/assistant/button'
import { Bell, Ellipsis, List, Plus, Sparkles } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CountBadge } from '@/components/ui/count-badge'
import { SlidingIndicator } from '@/components/ui/sliding-indicator'
import { useUpdateNotice } from '@/components/update-banner'
import { canLaunch, launchBlocked } from '@/lib/commands'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { useKeyboardUp } from '@/lib/keyboard-inset'
import { cn, focusRingInset } from '@/lib/utils'
import { useAskingCount, useAttentionSupported } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { assistantWaiting } from '@/store/assistant'
import { useCapability, useSelfRole } from '@/store/hooks'
import { UnreadMark } from '@/components/ui/status-dot'

const sessionRoutes = new Set(['sessions', 'board', 'run', 'overview'])

function Tab({ label, icon, active, badge, unread, ink, className, ...props }: Omit<React.ComponentProps<'button'>, 'children'> & {
  label: string
  icon: React.ReactNode
  hint?: React.ReactNode
  active?: boolean
  badge?: number
  /** Something new waits behind the tab: the unread stroke in this colour class. */
  unread?: string
  ink?: boolean
}) {
  return (
    <li className="flex min-w-0 flex-1">
      <Button
        variant="ghost"
        // A tab that opens a sheet says so with aria-expanded; only a page tab is the current page.
        aria-current={active && props['aria-expanded'] === undefined ? 'page' : undefined}
        className={cn(
          focusRingInset,
          'relative h-auto min-h-14 min-w-0 flex-1 flex-col gap-0.5 px-0 pt-1.5 pb-1 text-ui-xs font-normal hover:not-aria-disabled:bg-transparent coarse:h-auto coarse:px-0 [&_svg:not([class*=size-])]:size-5',
          active ? 'text-text hover:not-aria-disabled:text-text' : 'text-muted',
          className,
        )}
        {...props}
      >
        <span
          data-indicator-key={label}
          className={cn('relative flex h-7.5 w-14 items-center justify-center rounded-full', ink && 'bg-action text-on-accent')}
        >
          {icon}
          {badge !== undefined && badge > 0 && (
            <span aria-hidden className="absolute -top-1 left-7.5 rounded-full bg-chrome">
              <CountBadge tone="needs-you">{badge}</CountBadge>
            </span>
          )}
          {unread && <UnreadMark className={cn('absolute top-1 right-3', unread)} />}
        </span>
        <span className="max-w-full truncate">{label}</span>
      </Button>
    </li>
  )
}

// A terminal's own input is left out: hiding the bar would resize the PTY on every focus change.
const typingTarget = 'input:is(:not([type]), [type=text], [type=search], [type=email], [type=url], [type=tel], [type=password], [type=number]), textarea:not(.xterm-helper-textarea), [contenteditable=true]'

/** The phone's navigation, below 768px. Needs you is home; More holds what the desktop sidebar and header carry. */
export function PhoneTabBar() {
  const cap = useCapability()
  const role = useSelfRole()
  const route = useStore((s) => s.route.name)
  const navigate = useStore((s) => s.navigate)
  const openLaunch = useStore((s) => s.openLaunch)
  const blocked = useStore((s) => launchBlocked(s.linkStatus))
  const assistantOpen = useStore((s) => s.assistantOpen)
  const setAssistantOpen = useStore((s) => s.setAssistantOpen)
  const assistantWaitingCount = useStore(assistantWaiting)
  const assistantUpdates = useStore((s) => s.assistantNotices)
  const moreOpen = useStore((s) => s.sidebarDrawerOpen)
  const setMoreOpen = useStore((s) => s.setSidebarDrawerOpen)
  const asking = useAskingCount()
  // The sidebar's update line is inside More on a phone.
  const update = useUpdateNotice()
  const assistant = useAssistantAvailable()
  const coarse = useMediaQuery(coarsePointer)
  const attention = useAttentionSupported()
  const go = (name: string) => {
    setAssistantOpen(false)
    navigate(name)
  }
  const page = !assistantOpen && !moreOpen
  const tabs = {
    needsYou: page && route === 'needs-you',
    sessions: page && sessionRoutes.has(route),
    launch: page && route === 'launch',
    more: moreOpen || (!assistantOpen && !sessionRoutes.has(route) && route !== 'needs-you' && route !== 'launch'),
  }
  const current = tabs.needsYou ? 'Needs you' : tabs.sessions ? 'Sessions' : tabs.launch ? 'New session' : assistantOpen ? 'Assistant' : tabs.more ? 'More' : undefined
  // A mouse and a hardware keyboard leave the screen alone, so only touch hides the bar.
  const hidden = useKeyboardUp(typingTarget) && coarse
  const bar = useRef<HTMLElement>(null)
  const pressed = useRef<HTMLButtonElement | null>(null)
  useLayoutEffect(() => {
    const element = bar.current
    if (!element) return
    const root = document.documentElement
    const observer = new ResizeObserver(() => {
      // A hidden bar leaves the toasts to the bottom safe area.
      if (element.offsetHeight > 0) root.style.setProperty('--phone-tabs-height', `${element.offsetHeight}px`)
      else root.style.removeProperty('--phone-tabs-height')
    })
    observer.observe(element)
    return () => {
      observer.disconnect()
      root.style.removeProperty('--phone-tabs-height')
    }
  }, [])

  return (
    <nav ref={bar} aria-label="Main navigation" hidden={hidden || route === 'run'} className="relative shrink-0 border-t border-seam bg-chrome pr-[env(safe-area-inset-right)] pb-[env(safe-area-inset-bottom)] pl-[env(safe-area-inset-left)]">
      <SlidingIndicator activeKey={current} className="rounded-full bg-chosen shadow-chosen" />
      <ul
        className="relative flex items-stretch px-1"
        // Tabs come and go as the member loads, and a touch's click goes to the tab under the finger when it lifts, not the one it pressed.
        onPointerDownCapture={(event) => {
          pressed.current = event.pointerType === 'touch' ? (event.target as Element).closest('button') : null
        }}
        onPointerCancelCapture={() => {
          pressed.current = null
        }}
        onClickCapture={(event) => {
          const from = pressed.current
          pressed.current = null
          const to = (event.target as Element).closest('button')
          if (from === null || to === null || to === from || event.detail === 0) return
          event.stopPropagation()
          from.click()
        }}
      >
        {attention && (
          <Tab
            label="Needs you"
            aria-label={asking > 0 ? `Needs you, ${asking}` : 'Needs you'}
            icon={<Bell />}
            badge={asking}
            active={tabs.needsYou}
            onClick={() => go('needs-you')}
          />
        )}
        <Tab label="Sessions" icon={<List />} active={tabs.sessions} onClick={() => go('sessions')} />
        {canLaunch({ cap, role }) && (
          <Tab
            label="New session"
            hint={blocked}
            aria-disabled={blocked ? true : undefined}
            icon={<Plus />}
            ink
            active={tabs.launch}
            onClick={() => !blocked && openLaunch()}
          />
        )}
        {assistant && (
          <Tab
            id={assistantTriggerID}
            label="Assistant"
            icon={<Sparkles />}
            aria-label={assistantLabel(assistantWaitingCount, assistantUpdates)}
            unread={assistantWaitingCount > 0 ? 'bg-state-needs-you' : assistantUpdates > 0 ? 'bg-accent' : undefined}
            active={assistantOpen}
            aria-expanded={assistantOpen}
            aria-controls="assistant"
            onClick={() => setAssistantOpen(!assistantOpen)}
          />
        )}
        {/* Where the Assistant tab was, so New stays on the centre line with two tabs either side. */}
        {attention && canLaunch({ cap, role }) && !assistant && <li aria-hidden className="flex-1" />}
        <Tab
          id="sidebar-drawer-trigger"
          label="More"
          aria-label={update ? `More pages, ${update.title ?? update.text}` : 'More pages'}
          unread={update !== null ? 'bg-accent' : undefined}
          icon={<Ellipsis />}
          active={tabs.more}
          aria-expanded={moreOpen}
          aria-controls="sidebar-drawer"
          onClick={() => setMoreOpen(true)}
        />
      </ul>
    </nav>
  )
}
