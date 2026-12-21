import type * as React from 'react'
import { TriangleAlert } from '@/components/icons'
import { Checkbox } from '@/components/ui/checkbox'
import { CodeBlock, well } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import type { RunGitExpected, RunRepoCommandOutput } from '@/lib/types'
import { cn } from '@/lib/utils'

export function InlineError({ children }: { children?: string }) {
  if (!children) return null
  return (
    <p role="alert" className="text-ui-sm break-words whitespace-pre-wrap text-state-failed">
      {children}
    </p>
  )
}

/** Something risky or incomplete to know before the next action: the warning's icon, the sentence in `--text`. */
export function Warning({ role, children }: { role?: 'alert' | 'status'; children: React.ReactNode }) {
  return (
    <p role={role} className="flex min-w-0 gap-1.5 text-ui-sm text-text [overflow-wrap:anywhere]">
      <span className="flex h-lh shrink-0 items-center"><TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" /></span>
      <span className="min-w-0">{children}</span>
    </p>
  )
}

export function Actual({ actual }: { actual?: RunGitExpected }) {
  if (!actual) return null
  return (
    <p role="alert" className="text-ui-sm break-all text-state-failed">
      Actual branch / HEAD: <code className="font-code">{actual.branch} / {actual.head}</code>. Refresh and review before another action.
    </p>
  )
}

export function Diagnostics({ output, error }: { output: RunRepoCommandOutput; error?: string }) {
  const shown = output.stdout || output.stderr || output.exit_code !== 0 || output.truncated
  return (
    <>
      <InlineError>{error}</InlineError>
      {shown && (
        <Collapsible defaultOpen={!!error || output.exit_code !== 0} className="min-w-0">
          <CollapsibleTrigger>
            <span className="text-ui-sm text-muted">
              Native diagnostics, exit {output.exit_code}
              {output.truncated ? ', truncated' : ''}
            </span>
          </CollapsibleTrigger>
          <CollapsibleContent>
            <div className="mt-1 max-h-64 overflow-y-auto">
              <CodeBlock className="whitespace-pre-wrap break-all">
                {output.stdout}
                {output.stderr}
              </CodeBlock>
            </div>
          </CollapsibleContent>
        </Collapsible>
      )}
    </>
  )
}

export function Outcome({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <section aria-label={label} className={cn(well, 'grid gap-1 px-3 py-2.5 text-ui-sm')}>
      {children}
    </section>
  )
}

export function Attest({
  checked,
  disabled,
  onChange,
  children,
}: {
  checked: boolean
  disabled?: boolean
  onChange: (checked: boolean) => void
  children: React.ReactNode
}) {
  return (
    <label className="flex items-start gap-2 text-ui text-text has-[:disabled]:text-muted">
      <Checkbox className="mt-0.5" checked={checked} disabled={disabled} onCheckedChange={(next) => onChange(next === true)} />
      <span>{children}</span>
    </label>
  )
}

export function Heading({ id, children }: { id?: string; children: React.ReactNode }) {
  return (
    <h3 id={id} className="text-ui font-semibold text-text">
      {children}
    </h3>
  )
}
