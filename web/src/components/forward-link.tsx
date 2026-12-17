import { useRef } from 'react'
import { Copy, ExternalLink } from '@/components/icons'
import { Button } from '@/components/ui/button'
import type { LocalForward } from '@/lib/api'
import { copyText } from '@/lib/clipboard'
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
      <Button type="button" variant="ghost" size="icon-sm" label={`Copy ${url}`} hint="Copy address" onClick={() => void copyText(url, link.current)}><Copy /></Button>
    </span>
  )
}
