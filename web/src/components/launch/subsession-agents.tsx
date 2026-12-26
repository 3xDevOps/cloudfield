import { Tooltip } from '@/components/ui/tooltip'
import { AgentGlyph } from '@/components/ui/agent-glyph'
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

export function AgentsError({ settings }: { settings: ChildSettings }) {
  return settings.choices_error ? <p role="alert" className="text-ui-sm break-words text-state-failed">{settings.choices_error}</p> : null
}

// Saves run one after another, so the last response is the last change.
let saving: Promise<unknown> = Promise.resolve()

export function SubsessionAgents({ settings, id, inline, disabled, onSignIn, client = api }: { settings: ChildSettings; id?: string; inline?: boolean; disabled?: boolean; onSignIn?: (harness: string) => void; client?: Api }) {
  const self = useStore((s) => s.info?.member.id)
  const choices = settings.choices?.filter((choice) => choice.account_member_id === self && choice.status !== 'not-installed')
  if (!choices?.length) return null
  const enabled = choices.filter(({ harness }) => !settings.off?.some((entry) => entry.harness === harness && (!entry.account_member_id || entry.account_member_id === self)))
  const offRows = choices.length - enabled.length
  const warnings = enabled.filter(stateWords)

  // A refused change may still have been stored, so the list then shows what the server holds.
  // A save queued before another server was linked never reaches the new one.
  const turn = (choice: ChildChoiceSetting) => {
    const same = sameIdentity()
    saving = saving.then(() => same() ? saveChildSettings({ choice }, client) : undefined).catch((err: unknown) => {
      if (!same()) return
      toast.error(`Could not save subsession agents: ${errorSentence(err)}`)
      return saveChildSettings({}, client).catch(() => {})
    })
  }
  const rowLabel = (choice: ChildChoice) => choice.display_name || choice.harness
  const summary = offRows === 0 ? 'All on' : `${offRows} off`
  const attention = warnings.length === 0 ? '' : `, ${warnings.length} ${warnings.length === 1 ? 'needs' : 'need'} attention`

  const rows = (
    <div role="group" aria-label="Subsession agents" className="divide-y divide-seam">
      {choices.map((choice) => {
        const { harness } = choice
        const name = rowLabel(choice)
        const state = stateWords(choice)
        const on = enabled.includes(choice)
        return (
          <div key={harness} className={cn('flex min-h-9 items-center gap-2 py-1', !on && 'text-muted')}>
            <AgentGlyph agent={harness} colored className="size-4 shrink-0" />
            <span className="truncate">{name}</span>
            <div className="ml-auto flex shrink-0 items-center gap-2">
              {state && (
                <Tooltip content={choice.detail}>
                  <span tabIndex={0} aria-description={choice.detail} className="flex items-center gap-1 whitespace-nowrap text-ui-sm text-state-warning">
                    <TriangleAlert aria-hidden className="size-3.5" />{state}
                  </span>
                </Tooltip>
              )}
              {state && onSignIn && <Button type="button" variant="link" size="sm" onClick={() => onSignIn(harness)}>Sign in</Button>}
              <Switch size="compact" aria-label={name} disabled={disabled} checked={on} onCheckedChange={(next) => turn({ harness, on: next })} />
            </div>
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
            {enabled.slice(0, 2).map(({ harness: agent }, index) => <AgentGlyph key={agent} agent={agent} colored className={cn(index > 0 && '-ml-1.5')} />)}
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
