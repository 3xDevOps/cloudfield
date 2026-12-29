import { useRef } from 'react'
import { CodeBlock } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { cn, focusRing } from '@/lib/utils'

export function AgentPrompt({
  title,
  description,
  prompt,
  copyLabel,
}: {
  title: string
  description?: string
  prompt: string
  copyLabel: string
}) {
  const source = useRef<HTMLPreElement>(null)
  return (
    <section aria-label={title} className="flex min-w-0 flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-ui font-medium text-text">{title}</p>
        <CopyButton text={prompt} source={source} size="sm">{copyLabel}</CopyButton>
      </div>
      {description && <p className="text-ui-sm text-muted">{description}</p>}
      <CodeBlock ref={source} aria-label="Prompt" tabIndex={0} className={cn(focusRing, 'whitespace-pre-wrap wrap-anywhere select-text')}>
        {prompt}
      </CodeBlock>
    </section>
  )
}
