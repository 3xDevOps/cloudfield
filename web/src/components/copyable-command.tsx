import { useRef } from 'react'
import { CopyButton } from '@/components/ui/copy-button'
import { cn, focusRing } from '@/lib/utils'

/** `wrap` breaks a long command over lines instead of scrolling it, so all of it can be read before it is run. */
export function CopyableCommand({ command, wrap = false }: { command: string; wrap?: boolean }) {
  const codeRef = useRef<HTMLElement>(null)

  return (
    <div className="flex min-w-0 items-center gap-1 border border-seam bg-canvas px-1.5 py-1 rounded-control">
      <code
        ref={codeRef}
        tabIndex={0}
        title={command}
        className={cn(
          focusRing,
          'min-w-0 flex-1 px-1 font-code text-ui-sm leading-5 text-text select-text',
          wrap ? 'whitespace-pre-wrap [overflow-wrap:anywhere]' : 'overflow-x-auto whitespace-pre',
        )}
      >
        {command}
      </code>
      <CopyButton text={command} label={`Copy ${command}`} hint="Copy command" source={codeRef} />
    </div>
  )
}
