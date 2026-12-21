import { OptionValue } from './option-value'
import { Layers2 } from '@/components/icons'
import { useCallback, useEffect, useState } from 'react'
import { defaultFilter } from 'cmdk'
import type * as React from 'react'
import { Check, RefreshCw } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Command, CommandGroup, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import { Popover, PopoverContent, PopoverFieldTrigger } from '@/components/ui/popover'
import { RelativeTime } from '@/components/ui/relative-time'
import { Spinner } from '@/components/ui/spinner'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { cn } from '@/lib/utils'
import { sameIdentity, useStore } from '@/store'
import { useCapability } from '@/store/hooks'

/** Opening New session on phone or desktop can list models and start the member's environment. */
export function useModelSelection(harness: string, value: string, accountMemberID?: string) {
  const key = `${accountMemberID ?? ''}/${harness}`
  const supported = useCapability().hasMethod('agent.models')
  const entry = useStore((s) => s.agentModels[key])
  const identity = useStore((s) => s.identityKey)
  const load = useCallback((refresh: boolean) => {
    const same = sameIdentity()
    const { agentModels, setAgentModels } = useStore.getState()
    setAgentModels(key, { result: agentModels[key]?.result, loading: true })
    api.agentModels(harness, accountMemberID, refresh).then(
      (result) => { if (same()) useStore.getState().setAgentModels(key, { result }) },
      (err: unknown) => { if (same()) useStore.getState().setAgentModels(key, { result: useStore.getState().agentModels[key]?.result, error: message(err) }) },
    )
  }, [key, harness, accountMemberID])
  useEffect(() => {
    const current = useStore.getState().agentModels[key]
    if (supported && harness && (!current || (current.error && !current.loading))) load(false)
  }, [key, harness, supported, load, identity])
  const models = entry?.result?.models ?? []
  const selected = models.find((model) => model.id === value)
  const defaultLabel = entry?.result?.default_label
  const label = value ? (selected?.name || value) : defaultLabel ? `Agent default / ${defaultLabel}` : 'Agent default'
  return { ...entry, models, selected, label, supported, refresh: () => load(true) }
}

const sourceNotes: Record<string, string> = { cache: "From the agent's cache" }

/** A model for `harness`: "" is the agent's own default, and any typed id is accepted. */
export function ModelPicker({ harness, accountMemberID, value, onChange, disabled = false, align, plainDefault = false, look, className, ...trigger }: {
  harness: string
  accountMemberID?: string
  value: string
  onChange: (model: string) => void
  disabled?: boolean
  look?: 'field' | 'pill'
  /** Which edge of the trigger the list lines up with. */
  align?: 'start' | 'end'
  /** The closed field reads a plain "Agent default", without the model the agent names as its default now. */
  plainDefault?: boolean
} & Omit<React.ComponentProps<'button'>, 'value' | 'onChange'>) {
  const [open, setOpen] = useState(false)
  const [search, setSearch] = useState('')
  const { result, models, selected, label, loading, error, supported, refresh } = useModelSelection(harness, value, accountMemberID)
  const typed = search.trim()
  const failure = error ?? result?.error
  const listedAt = result?.source === 'agent' && result.error && models.length > 0 ? result.fetched_at : undefined
  const note = listedAt ? <>List from <RelativeTime at={listedAt} /></> : result && sourceNotes[result.source]
  const showUse = Boolean(typed) && typed !== value && !models.some((model) => model.id === typed)
  useEffect(() => {
    if (disabled) setOpen(false)
  }, [disabled])
  const pick = (model: string) => {
    onChange(model)
    setOpen(false)
    setSearch('')
  }
  const item = (id: string, name: string, details: (string | undefined)[], keywords: string[]) => (
    <CommandItem key={`model:${id}`} value={JSON.stringify(id)} keywords={keywords} onSelect={() => pick(id)}>
      <span className="flex size-4 shrink-0 items-center">{id === value && <Check aria-hidden />}</span>
      <span className="flex min-w-0 flex-1 flex-col whitespace-normal py-1 [overflow-wrap:anywhere]">
        <span>{name}</span>
        {details.filter(Boolean).map((detail, index) => <span key={index} className="text-ui-sm text-muted">{detail}</span>)}
        {id === value && <span className="sr-only">Current model</span>}
      </span>
    </CommandItem>
  )

  return (
    <Popover modal open={open && !disabled} onOpenChange={(next) => { setOpen(next); if (!next) setSearch('') }}>
      <PopoverFieldTrigger look={look} disabled={disabled} className={className} {...trigger}>
        {look === 'pill' ? <OptionValue icon={<Layers2 className="size-4" />} caption="Model">{!value && plainDefault ? 'Agent default' : label}</OptionValue> : <span className={cn('min-w-0 flex-1 truncate', !value && !plainDefault && !result?.default_label && 'text-muted')}>
          {!value && plainDefault ? 'Agent default' : label}
        </span>}
      </PopoverFieldTrigger>
      <PopoverContent data-launch-option={look === 'pill' ? '' : undefined}
        align={align}
        aria-label="Models"
        className="flex w-[min(max(var(--radix-popover-trigger-width),320px),calc(100vw-16px))] flex-col overflow-hidden"
        onOpenAutoFocus={(event) => {
          const content = event.target as HTMLElement
          const input = content.querySelector<HTMLInputElement>('[cmdk-input]')
          if (input) {
            input.focus({ preventScroll: true })
            event.preventDefault()
          }
          content.querySelector('[cmdk-item][data-selected=true]')?.scrollIntoView({ block: 'nearest' })
        }}
      >
        <Command label="Models" defaultValue={JSON.stringify(value)} filter={(item, query, keywords) => (item.startsWith('use:') ? 1 : defaultFilter(item, query, keywords))} className="[&_[cmdk-input-wrapper]]:shrink-0">
          <CommandInput value={search} onValueChange={setSearch} placeholder="Search or enter a model id…" aria-label="Search models" />
          {supported && <div className="flex min-h-7 shrink-0 items-center gap-2 px-2 text-ui-sm text-muted coarse:min-h-11">
            {loading ? (
              <>
                <Spinner />
                <span>Loading models…</span>
              </>
            ) : (
              <span className="min-w-0 py-1 break-words">
                {note && <span>{note}</span>}
                {note && failure && ': '}
                {failure && <span className="text-state-failed">{failure}</span>}
              </span>
            )}
            <Button type="button" variant="ghost" size="icon-sm" className="ml-auto" label="Refresh models" disabled={loading} onClick={refresh} onKeyDown={(event) => { if (event.key === 'Enter' || event.key === ' ') event.stopPropagation() }}>
              <RefreshCw aria-hidden />
            </Button>
          </div>}
          <CommandList className="min-h-0">
            {showUse && (
              <CommandGroup forceMount value="custom">
                <CommandItem forceMount value={`use:${typed}`} onSelect={() => pick(typed)}>
                  <span className="size-4 shrink-0" />
                  <span className="min-w-0 flex-1 py-1 [overflow-wrap:anywhere]">Use “{typed}”</span>
                </CommandItem>
              </CommandGroup>
            )}
            <CommandGroup value="models">
              {item('', 'Agent default', [result?.default_label], ['Agent default', result?.default_label ?? ''])}
              {value && !selected && item(value, value, [], [value])}
              {models.map((model) => item(model.id, model.name, [model.id === model.name ? undefined : model.id, model.description], [model.id, model.name, model.description ?? '']))}
            </CommandGroup>
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  )
}
