import type { ReactNode } from 'react'
import { Button } from '@/components/ui/button'
import { well } from '@/components/ui/code'
import { cn } from '@/lib/utils'
import type { OnboardingStep } from '@/store/ui'

/** Sticky because a step can be taller than the window, and Back must stay in reach. Back sits left of the step's
 * main action, which comes last; a quiet way out (Go to board, Use a different repository) takes `mr-auto` to sit at the start. */
export const actionRow =
  'sticky bottom-0 z-10 flex flex-wrap items-center justify-end gap-2 border-t border-seam bg-canvas py-3'

export const pane = cn(well, 'max-h-64 min-w-0 overflow-x-auto overflow-y-auto px-3 py-2 font-code text-ui-sm whitespace-pre-wrap break-words')

/** The crumb over an open sub-screen: the step, a way back to it, and the sub-screen's name. */
export function SubStepCrumb({ step, name, onBack }: { step: OnboardingStep; name?: string; onBack: () => void }) {
  return (
    <p className="flex min-w-0 items-center gap-x-1.5 text-ui-sm text-muted">
      <Button variant="link" size="sm" onClick={onBack}>{step}</Button>
      {name && <><span aria-hidden className="text-icon-faint">/</span><span className="min-w-0 truncate text-text">{name}</span></>}
    </p>
  )
}

export function Step({
  label,
  title,
  lead,
  actions,
  children,
}: {
  label: OnboardingStep
  title: string
  lead?: ReactNode
  actions?: ReactNode
  children?: ReactNode
}) {
  return (
    <section aria-label={label} className="flex min-w-0 flex-col gap-8">
      <div className="flex flex-col gap-1.5">
        <h2 className="text-page-title text-text">{title}</h2>
        {lead && <p className="max-w-145 text-ui text-muted">{lead}</p>}
      </div>
      {children}
      {actions && <div className={actionRow}>{actions}</div>}
    </section>
  )
}
