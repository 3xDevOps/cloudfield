import { Pin, ScrollText } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { FailureCallout } from '@/components/ui/failure-callout'
import { ListRow } from '@/components/ui/list-row'
import { ProgressBar } from '@/components/ui/progress-bar'
import { SectionLabel } from '@/components/ui/section-label'
import { briefMaxBytes, byteLength } from '@/routes/memory/model'
import type { Brief } from '@/routes/memory/use-notes'

const groups = [
  { scope: 'workspace', label: 'Workspace pins' },
  { scope: 'member', label: 'Your pins' },
] as const

export function ContextPanel({ brief, knowledge, hidden, open, onOpen, onPreview, onRetry }: {
  brief: Brief
  knowledge: boolean
  hidden: ReadonlySet<string>
  open: boolean
  onOpen: (id: string) => void
  onPreview: () => void
  onRetry: () => void
}) {
  const ready = brief.kind === 'ready' ? brief : null
  const size = ready ? byteLength(ready.text) : 0
  const usage = `${size.toLocaleString()} / ${briefMaxBytes.toLocaleString()} bytes`
  const context = ready?.context
  const recent = context?.recent ?? []

  return (
    <section className="flex w-full min-w-0 flex-col gap-4 rounded-panel border border-seam bg-chrome p-4 text-ui wrap-anywhere">
      <header className="space-y-1">
        <h2 className="text-title">{knowledge ? 'Team brief' : 'Next session'}</h2>
        <p className="text-ui-sm text-muted">
          {knowledge ? 'Sessions receive knowledge context instead of this team brief.' : 'What your session receives at launch.'}
        </p>
      </header>
      {brief.kind === 'loading' && <p role="status" className="text-muted">Reading the brief…</p>}
      {brief.kind === 'failed' && <FailureCallout error={brief.message} onRetry={onRetry} />}
      {ready && (
        <>
          <div className="space-y-2">
            <div className="flex flex-wrap items-baseline justify-between gap-x-2 text-ui-sm">
              <span className="font-medium">Brief size</span>
              <span className="text-muted tabular-nums">{usage}</span>
            </div>
            <ProgressBar role="meter" aria-label="Team brief size" aria-valuetext={usage} value={size} max={briefMaxBytes} className="h-1.5 bg-hover-chrome" />
          </div>
          {!ready.text ? (
            <p className="text-muted">The brief is empty. Pin a note to include its title.</p>
          ) : !context ? (
            <p className="text-muted">This server only provides the full brief. Preview it to see what’s included.</p>
          ) : (
            <>
              {groups.map(({ scope, label }) => {
                const pins = context.pins?.filter((pin) => pin.scope === scope && !hidden.has(pin.id)) ?? []
                return (
                  <section key={scope} className="space-y-1 border-t border-seam pt-3">
                    <SectionLabel as="h3" className="flex justify-between">
                      {label}<span className="tabular-nums">{pins.length}</span>
                    </SectionLabel>
                    {pins.length === 0 && <p className="text-ui-sm text-muted">No pins in this brief.</p>}
                    {pins.map(({ id, title }) => (
                      <ListRow key={id} className="-mx-2" leading={<Pin aria-hidden />} title={title}
                        aria-label={`Open pin from team brief (${label}): ${title}`} onClick={() => onOpen(id)}>
                        {title}
                      </ListRow>
                    ))}
                  </section>
                )
              })}
              <section className="space-y-2 border-t border-seam pt-3">
                <SectionLabel as="h3">Recent sessions</SectionLabel>
                {recent.length === 0 ? <p className="text-ui-sm text-muted">No sessions in this brief.</p> : (
                  <ul className="space-y-2 text-ui-sm">
                    {recent.map((line, i) => <li key={i} className="border-l-2 border-seam pl-2 whitespace-pre-wrap">{line}</li>)}
                  </ul>
                )}
              </section>
            </>
          )}
          <Button type="button" variant="secondary" aria-expanded={open} onClick={onPreview}>
            <ScrollText aria-hidden /> {open ? 'Close preview' : 'Preview exact brief'}
          </Button>
        </>
      )}
    </section>
  )
}
