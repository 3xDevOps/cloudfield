import { type ReactNode, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { useAssistantAllowed } from '@/components/assistant/button'
import { ChevronLeft } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { PageBody } from '@/components/ui/page-body'
import { ViewHeader } from '@/components/view-header'
import { api, type Api, connectionRequest } from '@/lib/api'
import type { AssistantSettings } from '@/lib/assistant-types'
import { carryAnswersFeature } from '@/lib/assistant-setup'
import { useIsMobile } from '@/lib/breakpoints'
import { prefersReducedMotion } from '@/lib/hooks'
import { useKeybindings } from '@/lib/keybindings'
import { surfaces } from '@/lib/surfaces'
import { cn } from '@/lib/utils'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { AgentsSection } from '@/routes/settings/agents'
import { AssistantSection } from '@/routes/settings/assistant'
import { AssistantConnections } from '@/routes/settings/assistant-connections'
import { ChildRunsSection } from '@/routes/settings/children'
import { ConnectorsSection } from '@/routes/settings/connectors'
import { GeneralSections } from '@/routes/settings/general'
import { GitHubSection } from '@/routes/settings/github'
import { HowIWorkSection } from '@/routes/settings/how-i-work'
import { LaunchDefaultsSection } from '@/routes/settings/launch'
import { LinearSection } from '@/routes/settings/linear'
import { SettingsNav } from '@/routes/settings/nav'
import { MachinesSection } from '@/routes/settings/machines'
import { MemorySection } from '@/routes/settings/memory'
import { NotificationSections } from '@/routes/settings/notifications'
import { categories, type CategoryID, categoryOf, entries, type Gates, search as searchSettings, visibleCategories, visibleEntries } from '@/routes/settings/registry'
import { RemoteAccessSection } from '@/routes/settings/remote-access'
import { RulesSection } from '@/routes/settings/rules'
import { ServerSection } from '@/routes/settings/server'
import { ThisComputerSections } from '@/routes/settings/this-computer'
import { UsageSection } from '@/routes/settings/usage'
import { WatchesSection } from '@/routes/settings/watches'
import { useStore } from '@/store'
import { useAllowForNowPolicy } from '@/store/allow-for-now'
import { useAssistantMemory, useAssistantRules, useAwakeSettings, useCapability, useIsAdmin, useIsSuperAdmin, useMachineManagement } from '@/store/hooks'

const connectionEntries = entries.filter((e) => e.id === 'assistant-connections' || e.id === 'saved-connection-signins')

function useConnectionSettings(client: Api, allowed: boolean, target?: string) {
  const identity = useStore((s) => allowed ? s.identityKey : null)
  const advertised = useStore((s) => s.info?.features?.includes('assistant-connections') === true)
  const viewer = advertised ? identity : null
  const [read, setRead] = useState<{ viewer: string; mode: Gates['connections'] }>()
  const [searched, setSearched] = useState(false)
  const navigate = useStore((s) => s.navigate)
  const removed = useCallback(() => {
    if (!viewer) return
    setRead({ viewer, mode: undefined })
    if (target === 'saved-connection-signins') navigate('settings', { section: 'assistant' })
  }, [viewer, target, navigate])
  const category = target && categoryOf(target, entries)?.id
  const mode = viewer && viewer === read?.viewer ? read.mode : undefined
  const update = useCallback((settings: AssistantSettings) => {
    if (!viewer) return
    const mode = settings.connections_enabled === true ? 'tools' : settings.connections_removable === true ? 'removal' : undefined
    setRead({ viewer, mode })
  }, [viewer])

  // Assistant settings reports its own reads and switch changes. Elsewhere, read only for these entries.
  const inspect = category === 'assistant'
    ? target === 'saved-connection-signins' && viewer !== read?.viewer
    : category === 'connections' || searched
  useEffect(() => {
    if (!viewer) {
      setRead(undefined)
      return
    }
    if (!inspect) return
    let latest = 0
    const refresh = () => {
      const request = ++latest
      client.assistantSettings().then(
        (settings) => request === latest && update(settings),
        () => request === latest && setRead({ viewer, mode: undefined }),
      )
    }
    refresh()
    window.addEventListener('focus', refresh)
    return () => {
      latest++
      window.removeEventListener('focus', refresh)
    }
  }, [client, viewer, inspect, update])

  const onSearch = (query: string) => {
    setSearched(!!query.trim() && searchSettings(query, connectionEntries).length > 0)
  }
  const pending = viewer && viewer !== read?.viewer && connectionEntries.some((e) => e.id === target)
  return { mode, identity, update, removed, pending, onSearch }
}

const bodies: Record<CategoryID, (client: Api, access: ReturnType<typeof useConnectionSettings>, entry?: string) => ReactNode> = {
  general: () => <GeneralSections />,
  launch: (client) => <LaunchDefaultsSection client={client} />,
  agents: (client) => <AgentsSection client={client} />,
  connections: (client, access, entry) => <>
    <ConnectorsSection client={client} />
    {access.mode === 'tools' && <AssistantConnections client={client} request={connectionRequest} entry={entry} enabled participating />}
    <LinearSection client={client} />
    <GitHubSection client={client} />
  </>,
  notifications: (client) => <NotificationSections client={client} />,
  watches: (client) => <WatchesSection client={client} />,
  memory: (client) => <MemorySection client={client} />,
  rules: (client) => <RulesSection client={client} />,
  assistant: (client, access) => <>
    <AssistantSection key={access.identity} client={client} onSettings={access.update} />
    <HowIWorkSection />
    {access.mode === 'removal' && <AssistantConnections client={client} request={connectionRequest} enabled={false} participating={false} removalOnly onEmpty={access.removed} />}
  </>,
  children: (client) => <ChildRunsSection client={client} />,
  usage: (client) => <UsageSection client={client} />,
  'this-computer': (client) => <ThisComputerSections client={client} />,
  server: (client) => <ServerSection client={client} />,
  machines: (client) => <MachinesSection client={client} />,
  'remote-access': (client) => <RemoteAccessSection client={client} />,
}

const highlightMs = 1500

function reveal(target: HTMLElement) {
  target.scrollIntoView?.({ block: 'start', behavior: prefersReducedMotion() ? 'auto' : 'smooth' })
  const control = target.querySelector<HTMLElement>('button:not(:disabled), input:not(:disabled), a[href], textarea:not(:disabled)')
  ;(control ?? target.closest('section')?.querySelector<HTMLElement>('h3'))?.focus({ preventScroll: true })
  target.setAttribute('data-highlight', '')
  setTimeout(() => target.removeAttribute('data-highlight'), highlightMs)
}

export function SettingsRoute({ params, client = api }: RouteProps & { client?: Api }) {
  const phone = useIsMobile()
  const cap = useCapability()
  const admin = useIsAdmin()
  const superAdmin = useIsSuperAdmin()
  const assistant = useAssistantAllowed()
  const member = useStore((s) => s.info?.member !== undefined)
  const workspace = useStore((s) => s.activeWorkspace !== '')
  const autoUpdate = useStore((s) => s.serverUpdate?.auto_update !== undefined)
  const branchPrefix = useStore((s) => s.workspaces[s.activeWorkspace]?.branch_prefix !== undefined)
  const carryAnswers = useStore((s) => !!s.info?.features?.includes(carryAnswersFeature))
  const memory = useAssistantMemory()
  const navigate = useStore((s) => s.navigate)
  const hydrated = useStore((s) => s.hydrated)
  const rules = useAssistantRules()
  const onboarding = surfaces(cap).some((surface) => surface.name === 'onboarding')
  const target = params.section
  const access = useConnectionSettings(client, hydrated && assistant && member && cap.hasMethod('assistant.settings') && cap.hasMethod('connection.catalog'), target)
  const connections = access.mode
  const awakeSettings = useAwakeSettings()
  const machineManagement = useMachineManagement()
  const timerPolicy = useAllowForNowPolicy()
  const shown = useMemo(() => visibleEntries({ cap, admin, superAdmin, assistant, onboarding, member, workspace, autoUpdate, branchPrefix, connections, memory, rules, carryAnswers, awakeSettings, machineManagement, timerPolicy }), [cap, admin, superAdmin, assistant, onboarding, member, workspace, autoUpdate, branchPrefix, connections, memory, rules, carryAnswers, awakeSettings, machineManagement, timerPolicy])
  const visible = visibleCategories(shown)
  const linked = target ? categoryOf(target, shown) : undefined
  const current = linked ?? (phone ? undefined : visible[0])
  const ruleOpen = current?.id === 'rules' && params.entry?.startsWith('rul-') === true
  const heading = useRef<HTMLHeadingElement>(null)
  const left = useRef<string | null>(null)
  const search = useRef<HTMLInputElement>(null)
  const searchOnReturn = useRef(false)
  const headingID = useId()

  useKeybindings('global', {
    'settings-search': () => {
      if (search.current) return search.current.focus()
      searchOnReturn.current = true
      navigate('settings')
    },
  })

  const shownParams = useRef(params)
  useEffect(() => {
    const before = shownParams.current
    shownParams.current = params
    // Opening or closing a watch's detail stays in the category, and the dialog owns focus.
    if (before !== params && before.section === params.section && (before.watch || params.watch || before.entry || params.entry)) return
    if (!target || !linked) return
    if (target === linked.id) {
      heading.current?.focus()
      return
    }
    const element = document.getElementById(target)
    if (element) {
      reveal(element)
      return
    }
    // A row whose data is still loading mounts later.
    const observer = new MutationObserver(() => {
      const mounted = document.getElementById(target)
      if (!mounted) return
      observer.disconnect()
      reveal(mounted)
    })
    observer.observe(document.body, { childList: true, subtree: true })
    return () => observer.disconnect()
  }, [params, linked?.id])

  useEffect(() => {
    if (current) {
      left.current = current.id
      return
    }
    if (searchOnReturn.current) search.current?.focus()
    else if (left.current) document.querySelector<HTMLElement>(`[data-settings-category="${left.current}"]`)?.focus()
    searchOnReturn.current = false
    left.current = null
  }, [current])

  const asked = target && (entries.find((entry) => entry.id === target)?.label ?? categories.find((category) => category.id === target)?.title)
  const notice = hydrated && target && !linked && !access.pending && <Callout tone="neutral" className="self-stretch">{asked ? `${asked} is not available here.` : 'That setting is not available here.'}</Callout>
  return (
    <div className="flex h-full min-w-0 flex-col">
      <ViewHeader title={current?.title ?? 'Settings'} parents={current && [{ label: 'Settings', onClick: () => navigate('settings') }]} />
      <div className="flex min-h-0 flex-1">
        {!(phone && current) && (
          <div className={phone ? 'min-w-0 flex-1 overflow-y-auto' : 'w-59 shrink-0 overflow-y-auto border-r border-seam'}>
            {phone && notice && <div className="px-3 pt-3">{notice}</div>}
            <SettingsNav onSearch={access.onSearch} input={search} shown={shown} visible={visible} current={current?.id} phone={phone} />
          </div>
        )}
        {current && (
          <section aria-labelledby={headingID} className={cn('min-w-0 flex-1 overflow-y-auto', phone && current.id === 'rules' && 'scroll-pb-20')}>
            <PageBody key={current.id} width={current.id === 'memory' && memory ? 'xl' : 'settings'} className="pb-16 sm:pt-12">
              {!(phone && ((memory && current.id === 'memory' && params.entry) || ruleOpen)) && <div className="flex min-w-0 flex-col items-start gap-1.5">
                {phone && (
                  <Button
                    variant="ghost"
                    size="sm"
                    className="-ml-2 mb-2"
                    onClick={() => navigate('settings')}
                  >
                    <ChevronLeft />Settings
                  </Button>
                )}
                {notice}
                <h2 ref={heading} id={headingID} tabIndex={-1} className="text-page-title text-text outline-none">{current.title}</h2>
                <p className="max-w-145 text-ui text-muted">{current.purpose}</p>
              </div>}
              {bodies[current.id](client, access, target === 'assistant-connections' ? params.entry : undefined)}
            </PageBody>
          </section>
        )}
      </div>
    </div>
  )
}

registerRoute('settings', SettingsRoute)
