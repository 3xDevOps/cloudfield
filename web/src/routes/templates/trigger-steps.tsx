import type { ReactNode } from 'react'
import { ExternalLink } from '@/components/icons'
import { CopyButton } from '@/components/ui/copy-button'
import type { Trigger, TriggerProvider } from '@/lib/types'

const guides: Record<TriggerProvider, string> = { sentry: 'sentry', datadog: 'datadog', pagerduty: 'pagerduty', grafana: 'grafana', other: 'any-other-tool' }

function Away({ href, children }: { href: string; children: ReactNode }) {
  return (
    <a href={href} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-accent underline-offset-2 hover:underline [&_svg]:size-3">
      {children}<ExternalLink aria-hidden />
    </a>
  )
}

export const SetupGuide = ({ provider }: { provider: TriggerProvider }) => (
  <Away href={`https://github.com/cloudfield-ai/cloudfield/blob/main/docs/web-requests.md#${guides[provider]}`}>Setup guide</Away>
)

/** A value to paste into the tool, whole in the clipboard however little of it shows. */
export function Paste({ label, value, shown = value }: { label: string; value: string; shown?: string }) {
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
      <span className="w-28 shrink-0 text-ui-sm text-muted max-sm:w-full">{label}</span>
      <code className="min-w-0 flex-1 truncate rounded-control bg-chrome px-2.5 py-1.5 font-code text-ui-sm text-text" title={shown}>{shown}</code>
      <CopyButton size="sm" text={value}>Copy</CopyButton>
    </div>
  )
}

export function Step({ n, title, children }: { n: number; title: ReactNode; children?: ReactNode }) {
  return (
    <li className="flex min-w-0 gap-3">
      <span aria-hidden className="grid size-5.5 shrink-0 place-items-center rounded-full bg-soft text-ui-sm font-medium text-text tabular-nums shadow-lit">{n}</span>
      <div className="flex min-w-0 flex-1 flex-col gap-2 pt-px">
        <p className="text-ui text-text">{title}</p>
        {children}
      </div>
    </li>
  )
}

const code = (text: string) => <code className="rounded-chip bg-chrome px-1 py-0.5 font-code text-ui-sm">{text}</code>
const payload = '{"title":"$EVENT_TITLE","group":"$AGGREG_KEY","status":"$ALERT_TRANSITION","link":"$LINK","text":"$TEXT_ONLY_MSG"}'
const hidden = '••••••••••••'

/** What a tool that signs calls its secret. */
export const secretName = (provider: TriggerProvider) => (provider === 'sentry' ? 'Client secret' : 'Signing secret')

/**
 * What to do in the tool, as docs/web-requests.md says it. `made` is the key while it can still be copied; `proof` is
 * the field for a secret the tool makes, or the way to replace a key Cloudfield made.
 */
export function toolSteps({ url = '', provider, template }: Trigger, workspace: string, made: string | undefined, proof: ReactNode): { title: ReactNode; body?: ReactNode }[] {
  // A Datadog monitor picks a webhook by its name, and one account may serve several workspaces.
  const webhook = `cloudfield-${workspace}-${template}`.replace(/[^\w-]+/g, '-')
  const address = <Paste label="Address" value={url} />
  const keyed = (label: string, whole: (key: string) => string) => made
    ? (
      <>
        <Paste label={label} value={whole(made)} shown={whole(hidden)} />
        <p className="text-ui-sm text-text">Copy the key now. It is not shown again.</p>
      </>
    )
    : (
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <p className="text-ui-sm text-muted">The key was shown once, when it was made.</p>
        {proof}
      </div>
    )
  switch (provider) {
    case 'sentry':
      return [
        { title: <>In Sentry, open Organization Settings, Integrations, Custom Integrations. Create an internal integration with this address as its webhook URL, and turn on its alert rule action.</>, body: address },
        { title: 'Copy the integration’s client secret and save it here.', body: proof },
        { title: 'In each alert rule that should start an agent, send a notification to the integration.' },
      ]
    case 'pagerduty':
      return [
        { title: <>In PagerDuty, open Settings, Generic Webhooks (v3). Add a webhook with this address for the events {code('incident.triggered')}, {code('incident.reopened')} and {code('incident.resolved')}.</>, body: address },
        { title: 'Copy the signing secret PagerDuty shows and save it here.', body: proof },
      ]
    case 'datadog':
      return [
        { title: <>In Datadog, add a webhook named {code(webhook)}. <Away href="https://app.datadoghq.com/integrations/webhooks">Open Datadog</Away></> },
        {
          title: 'Paste these into it.',
          body: <>{address}<Paste label="Payload" value={payload} />{keyed('Custom headers', (key) => `{"Authorization":"Bearer ${key}"}`)}</>,
        },
        { title: <>Add {code(`@webhook-${webhook}`)} to the message of each monitor that should start an agent.</> },
      ]
    case 'grafana':
      return [
        {
          title: 'In Grafana, add a contact point with the Webhook integration. Set its authentication header scheme to Bearer.',
          body: <>{address}{keyed('Credentials', (key) => key)}</>,
        },
        { title: 'Route the alerts that should start an agent to it, grouped by the labels that tell problems apart.' },
      ]
    default:
      return [
        {
          title: <>Have the tool send a {code('POST')} with any JSON to this address, and the key as a header.</>,
          body: <>{address}{keyed('Header', (key) => `Authorization: Bearer ${key}`)}</>,
        },
        { title: <>Optional fields: {code('title')}, {code('link')}, {code('group')} to keep repeats together, and {code('status')}, where {code('resolved')} says the problem is gone.</> },
      ]
  }
}

export const testHint: Record<TriggerProvider, string> = {
  sentry: 'Trigger an alert in Sentry to check it.',
  pagerduty: 'Choose Send Test Event in PagerDuty to check it.',
  datadog: 'Choose Test Notifications on a monitor to check it.',
  grafana: 'Choose Test on the contact point to check it.',
  other: 'Send a request to check it.',
}
