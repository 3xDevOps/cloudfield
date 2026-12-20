import { useRef } from 'react'
import { ExternalLink } from '@/components/icons'
import { CopyButton } from '@/components/ui/copy-button'
import type { LocalForward } from '@/lib/api'
import { forwardURL } from '@/lib/ports'

export function ForwardLink({ forward }: { forward: LocalForward }) {
  const link = useRef<HTMLAnchorElement>(null)
  const url = forwardURL(forward)
  return (
    <span className="inline-flex min-w-0 items-center gap-1">
      <a ref={link} href={url} target="_blank" rel="noreferrer" className="inline-flex min-w-0 items-center gap-1 font-code text-accent underline-offset-2 hover:underline coarse:min-h-11">
        <span className="truncate">{url}</span>
        <ExternalLink aria-hidden className="size-3.5 shrink-0 coarse:size-4" />
      </a>
      <CopyButton text={url} label={`Copy ${url}`} hint="Copy address" source={link} />
    </span>
  )
}
