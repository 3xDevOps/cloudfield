import { type ComponentType, isValidElement, type ReactNode, useId } from 'react'
import { AppWindow, Monitor, Shield, Smartphone } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { well } from '@/components/ui/code'
import { Switch } from '@/components/ui/switch'
import { cn } from '@/lib/utils'

/** A settings card: rows on the panel's fill, read by the card's ring and lit edge, divided by hairlines. It is a container, so its rows stack together by its width. */
export const settingsCard = '@container/settings-card flex min-w-0 flex-col divide-y divide-seam overflow-hidden rounded-card border border-transparent bg-canvas shadow-card'

/** A quiet block of facts or a note inside a row. */
export const settingsWell = cn(well, 'px-3 py-2.5 text-ui-sm')

const scopeIcons: Record<string, ComponentType<{ className?: string }>> = {
  'This browser': AppWindow,
  'This device': Smartphone,
  'This computer': Monitor,
  'Admins only': Shield,
  'Super admins only': Shield,
}

/** A card of settings rows under a heading; `scope` says where its settings apply when that is not the person. */
export function SettingsSection({ title, id: sectionID, heading = 'h3', scope, description, tone, children }: {
  title: string
  id?: string
  heading?: 'h2' | 'h3'
  scope?: string
  description?: ReactNode
  tone?: 'danger'
  children: ReactNode
}) {
  const id = useId()
  const Heading = heading
  const ScopeIcon = scope ? scopeIcons[scope] : undefined
  return (
    <section id={sectionID} aria-labelledby={id} className="group/section flex min-w-0 scroll-mt-4 flex-col gap-2.5">
      <div className="flex min-w-0 flex-col gap-0.5">
        <div className="flex min-w-0 flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
          <Heading id={id} tabIndex={-1} className="text-title text-text outline-none">{title}</Heading>
          {scope && (
            <span className="inline-flex items-center gap-1.25 self-center text-ui-sm text-muted">
              {ScopeIcon && <ScopeIcon aria-hidden className="size-3 shrink-0" />}
              {scope}
            </span>
          )}
        </div>
        {description && <div className="max-w-145 text-ui text-muted">{description}</div>}
      </div>
      <div
        className={cn(
          settingsCard,
          'transition-colors group-data-highlight/section:bg-hover motion-reduce:transition-none',
          tone === 'danger' && 'ring-1 ring-state-failed/(--tone-strong)',
        )}
      >
        {children}
      </div>
    </section>
  )
}

export function SettingRow({
  id,
  label,
  help,
  control,
  children,
  labelFor,
}: {
  id?: string
  label: ReactNode
  help?: ReactNode
  control?: ReactNode
  children?: ReactNode
  labelFor?: string
}) {
  const Caption = labelFor ? 'label' : 'p'
  // Under 30rem of card every row puts its control under its label, together; a lone switch always fits beside it.
  const stacks = !(isValidElement(control) && control.type === Switch)
  return (
    <div id={id} className="flex min-w-0 scroll-mt-4 flex-col gap-2.5 py-3 pr-3 pl-3.5 transition-colors data-highlight:bg-selection motion-reduce:transition-none">
      <div className={cn('flex min-w-0 items-center justify-between gap-x-6 gap-y-2', stacks && '@max-[30rem]/settings-card:flex-col @max-[30rem]/settings-card:items-start')}>
        <div className="flex min-w-0 flex-1 flex-col gap-0.5 self-stretch">
          <Caption htmlFor={labelFor} className="text-ui font-medium text-text">{label}</Caption>
          {help && <div className="text-ui-sm text-muted">{help}</div>}
        </div>
        {control && <div className="flex max-w-full shrink-0 items-center gap-2">{control}</div>}
      </div>
      {children}
    </div>
  )
}

export function TryAgain({ onClick }: { onClick: () => void }) {
  return <Button size="sm" variant="secondary" className="self-start" onClick={onClick}>Try again</Button>
}
