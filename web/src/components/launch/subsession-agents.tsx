import { Tooltip } from '@/components/ui/tooltip'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Switch } from '@/components/ui/switch'
import { toast } from 'sonner'
import { TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { type Api, api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { ChildChoice, ChildChoiceSetting, ChildSettings } from '@/lib/types'
import { cn, pill } from '@/lib/utils'
import { sameIdentity, useStore } from '@/store'
import { saveChildSettings } from '@/store/children'
import { stationFold } from '@/components/launch/station-fold'

function stateWords(choice: ChildChoice): string {
  switch (choice.status) {
    case 'not-signed-in':
      return 'Not signed in'
    case 'ready':
      return choice.detail ? 'Signed out' : ''
  }
  return ''
}

/** Whether the server lists agents for subsessions, or why it could not. */
export function offersAgents(settings: ChildSettings): boolean {
  return Boolean(settings.choices_error) || (settings.choices?.some((c) => c.status !== 'not-installed') ?? false)
}

/** Which accounts' agents the server could not list, shown below the row so it wraps. */
export function AgentsError({ settings }: { settings: ChildSettings }) {
  return settings.choices_error ? <p role="alert" className="text-ui-sm break-words text-state-failed">{settings.choices_error}</p> : null
}

// Saves run one after another, so the last response is the last change.
let saving: Promise<unknown> = Promise.resolve()

export function SubsessionAgents({ settings, id, inline, disabled, onSignIn, client = api }: { settings: ChildSettings; id?: string; inline?: boolean; disabled?: boolean; onSignIn?: (harness: string) => void; client?: Api }) {
  const self = useStore((s) => s.info?.member.id)
  const members = useStore((s) => s.members)
  const me = useStore((s) => s.info?.member)
  const off = settings.off ?? []
  const agentOff = (harness: string) => off.some((c) => c.harness === harness && !c.account_member_id)
  const accountOff = (harness: string, account: string) => off.some((c) => c.harness === harness && c.account_member_id === account)
  const groups = new Map<string, ChildChoice[]>()
  for (const choice of settings.choices ?? []) {
    if (choice.status !== 'not-installed') groups.set(choice.harness, [...(groups.get(choice.harness) ?? []), choice])
  }
  if (groups.size === 0) return null
  const offRows = [...groups].reduce((n, [harness, list]) => n + (agentOff(harness) ? 1 : list.filter((c) => accountOff(harness, c.account_member_id)).length), 0)
  const warnings = [...groups].flatMap(([harness, list]) => agentOff(harness) ? [] : list.filter((c) => !accountOff(harness, c.account_member_id) && stateWords(c)))

  // A refused change may still have been stored, so the list then shows what the server holds.
  // A save queued before another server was linked never reaches the new one.
  const turn = (choices: ChildChoiceSetting[]) => {
    const same = sameIdentity()
    saving = saving.then(() => choices.reduce<Promise<unknown>>((done, choice) => done.then(() => same() ? saveChildSettings({ choice }, client) : undefined), Promise.resolve())).catch((err: unknown) => {
      if (!same()) return
      toast.error(`Could not save subsession agents: ${errorSentence(err)}`)
      return saveChildSettings({}, client).catch(() => {})
    })
  }
  const accountLabel = (choice: ChildChoice) => choice.account_member_id === self ? 'Your account' : `${choice.account_name}'s account`
  const rowLabel = (choice: ChildChoice) => `${choice.display_name || choice.harness} / ${accountLabel(choice)}`
  const summary = offRows === 0 ? 'All on' : `${offRows} off`
  const attention = warnings.length === 0 ? '' : `, ${warnings.length} ${warnings.length === 1 ? 'needs' : 'need'} attention`

  const enabled = [...groups].filter(([agent, choices]) => !agentOff(agent) && choices.some((c) => !accountOff(agent, c.account_member_id)))
  const rows = (
    <div role="group" aria-label="Subsession agents" className="divide-y divide-seam">
      {[...groups].map(([harness, list]) => {
        const name = list[0].display_name || harness
        const multiple = list.length > 1
        const active = !agentOff(harness)
        const agent = <><AgentGlyph agent={harness} colored className="size-4 shrink-0" /><span className="truncate">{name}</span></>
        return (
          <div key={harness} className="py-1">
            {multiple && (
              <div className="flex min-h-9 items-center gap-2">
                {agent}
                <Switch className="ml-auto" size="compact" aria-label={name} disabled={disabled} checked={active} onCheckedChange={(on) => turn([{ harness, on }])} />
              </div>
            )}
            {list.map((choice) => {
              const account = choice.account_member_id
              const own = account === self
              const on = !accountOff(harness, account) && (multiple || active)
              const state = stateWords(choice)
              const change = (next: boolean) => {
                const entry = { harness, account_member_id: account }
                if (multiple) turn([{ ...entry, on: next }])
                else if (next) turn([{ harness, on: true }, { ...entry, on: true }])
                else turn([own ? { harness } : entry])
              }
              return (
                <div key={account} className={cn('flex min-h-9 items-center gap-2', multiple && 'pl-6', (!active || !on) && 'text-muted')}>
                  {!multiple && agent}
                  <Avatar name={choice.account_name} member={members[account] ?? (own ? me : undefined)} className="size-5 shrink-0" />
                  <span className="min-w-0 truncate text-ui-sm">{own ? 'You' : choice.account_name}</span>
                  <div className="ml-auto flex shrink-0 items-center gap-2">
                    {state && (
                      <Tooltip content={choice.detail}>
                        <span tabIndex={0} aria-description={choice.detail} className="flex items-center gap-1 whitespace-nowrap text-ui-sm text-state-warning">
                          <TriangleAlert aria-hidden className="size-3.5" />{state}
                        </span>
                      </Tooltip>
                    )}
                    {state && own && onSignIn && <Button type="button" variant="link" size="sm" onClick={() => onSignIn(harness)}>Sign in</Button>}
                    <Switch size="compact" aria-label={!multiple && own ? name : rowLabel(choice)} disabled={disabled || (multiple && !active)} checked={on} onCheckedChange={change} />
                  </div>
                </div>
              )
            })}
          </div>
        )
      })}
    </div>
  )
  if (inline) return rows
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button id={id} type="button" variant="ghost" disabled={disabled} className={cn(pill, 'gap-1 font-normal coarse:min-w-11 coarse:justify-center', stationFold.agents)}
          aria-label={`Subsession agents: ${summary}${attention}`}
          hint={[`Subsession agents: ${summary}`, ...warnings.map((c) => `${rowLabel(c)}: ${stateWords(c)}`)].join('\n')}>
          <span className={cn('flex items-center gap-1', stationFold.agentLogos)}>
            {enabled.slice(0, 2).map(([agent], index) => <AgentGlyph key={agent} agent={agent} colored className={cn(index > 0 && '-ml-1.5')} />)}
            {enabled.length > 2 && `+${enabled.length - 2}`}
            {!enabled.length && 'All off'}
          </span>
          <span className={stationFold.agentCount}>{enabled.length}</span>
          {warnings.length > 0 && <TriangleAlert aria-hidden className="text-state-warning" />}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" aria-label="Subsession agents">
        <p className="font-medium">Subsessions may use</p>
        <p className="text-ui-sm text-muted">Applies to all your sessions</p>
        {rows}
      </PopoverContent>
    </Popover>
  )
}
