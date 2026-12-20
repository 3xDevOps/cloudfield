import type { ReactNode } from 'react'
import { Badge } from '@/components/ui/badge'
import { cn } from '@/lib/utils'
import { agentMailVia, assistantVia } from '@/store/collaboration'

const connectorOf = (via?: string) => (via && via !== agentMailVia && via !== assistantVia ? via : undefined)

/**
 * What a room message came through, shown beside its sender: the Assistant badge for exactly the server's assistantVia, else the connector's name and the word connector.
 * After a teammate's name assistive tech hears "'s Assistant" in place of the badge; after "Your" (own) the badge itself reads on.
 */
export function ViaMark({ via, own = false }: { via?: string; own?: boolean }) {
  if (!via || via === agentMailVia) return null
  if (via === assistantVia) {
    if (own) return <Badge>Assistant</Badge>
    return <><span className="sr-only">&apos;s Assistant</span> <Badge aria-hidden className="select-none">Assistant</Badge></>
  }
  return <span className="min-w-0 truncate font-normal text-muted">({via} connector)</span>
}

/** A sender's name and ViaMark on one line: a connector label gives way before the name does; the name gives way before the Assistant badge. */
export function SenderLine({ name, via, own = false, className }: { name: ReactNode; via?: string; own?: boolean; className?: string }) {
  return (
    <span className="flex min-w-0 items-center gap-1.5">
      <span className={cn('truncate', connectorOf(via) ? 'max-w-full shrink-0' : 'min-w-0', className)}>{name}</span>
      <ViaMark via={via} own={own} />
    </span>
  )
}

/** A sender's name followed by its mark, in running text: the name and the Assistant badge never break apart; a connector label wraps. */
export function SenderName({ children, via, own = false }: { children: ReactNode; via?: string; own?: boolean }) {
  const connector = connectorOf(via)
  if (connector) return <>{children} <span className="font-normal text-muted">({connector} connector)</span></>
  const mark = ViaMark({ via, own })
  if (!mark) return children
  return <span className="whitespace-nowrap">{children}{own ? ' ' : null}{mark}</span>
}
