import { Webhook } from '@/components/icons'
import type { TriggerProvider } from '@/lib/types'
import { cn } from '@/lib/utils'

/**
 * The tools a web request can come from, in the order the page offers them. Only a tool whose brand rules allow it has
 * its logo here; the others show their name. See status-identity.md, "Tool logos", before adding one.
 */
export const tools: { provider: TriggerProvider; name: string; logo?: { width: number; height: number } }[] = [
  // PagerDuty takes no logo narrower than 80px; Sentry's file has its clear space inside.
  { provider: 'sentry', name: 'Sentry', logo: { width: 90, height: 27 } },
  { provider: 'pagerduty', name: 'PagerDuty', logo: { width: 83, height: 17 } },
  { provider: 'datadog', name: 'Datadog' },
  { provider: 'grafana', name: 'Grafana' },
  { provider: 'other', name: 'Another tool' },
]

export const toolName = (provider: TriggerProvider) => tools.find((t) => t.provider === provider)?.name ?? provider

/** A tool's name inside a sentence. */
export const toolInWords = (provider: TriggerProvider) => (provider === 'other' ? 'the tool' : toolName(provider))

/** A tool by its logo, unchanged and in its maker's version for the theme, or by its name. */
export function ToolName({ provider, className }: { provider: TriggerProvider; className?: string }) {
  const tool = tools.find((t) => t.provider === provider)
  if (!tool?.logo) {
    return (
      <span className={cn('inline-flex min-w-0 items-center gap-1.5 text-ui font-medium text-text', className)}>
        <Webhook aria-hidden className="size-3.5 shrink-0 text-muted" />
        <span className="truncate">{toolName(provider)}</span>
      </span>
    )
  }
  const file = (theme: 'light' | 'dark') => ({ src: `/tools/${provider}-${theme}.svg`, alt: '', ...tool.logo })
  return (
    // Sentry's clear space is inside its file, so its drawing starts level with a name beside it.
    <span role="img" aria-label={tool.name} className={cn('inline-flex shrink-0 items-center', provider === 'sentry' && 'first:-ml-1.5', className)}>
      <img {...file('light')} className="hidden max-w-none dark:block" />
      <img {...file('dark')} className="max-w-none dark:hidden" />
    </span>
  )
}
