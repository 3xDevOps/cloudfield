import type * as React from 'react'
import { Check, Copy } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { IconSwap, TextSwap } from '@/components/ui/text-swap'
import { copyText } from '@/lib/clipboard'
import { useTimedFlag } from '@/lib/hooks'

const copiedHold = 1400

type Words = { children: string; label?: undefined; variant?: 'primary' | 'secondary' | 'ghost'; size?: 'lg' | 'md' | 'sm' | 'card'; className?: string; ref?: React.Ref<HTMLButtonElement> }
type IconOnly = { children?: undefined; label: string; hint?: string; className?: string }

/**
 * Copies `text` and confirms in place for a moment: the icon turns to a
 * check, and the name, or the words of a button with `children`, to Copied,
 * keeping the button's width. Without clipboard access it calls `reveal`,
 * for a `source` that clips the text, then selects `source` for a manual copy.
 */
export function CopyButton({ text, source, reveal, ...props }: { text: string; source?: React.RefObject<HTMLElement | null>; reveal?: () => void } & (Words | IconOnly)) {
  const [copied, confirm] = useTimedFlag(copiedHold)
  const onClick = () => void copyText(text, () => {
    reveal?.()
    return source?.current ?? null
  }, { quiet: true }).then((done) => done && confirm())
  if (props.children === undefined) {
    const icon = <IconSwap swapped={copied} from={<Copy />} to={<Check className="text-state-done" />} />
    return <Button type="button" variant="ghost" size="icon-sm" label={copied ? 'Copied' : props.label} hint={copied ? undefined : props.hint} className={props.className} onClick={onClick}>{icon}</Button>
  }
  return (
    <Button ref={props.ref} type="button" variant={props.variant ?? 'secondary'} size={props.size} className={props.className} onClick={onClick}>
      <IconSwap swapped={copied} from={<Copy />} to={<Check className={props.variant === 'primary' ? undefined : 'text-state-done'} />} />
      <span className="inline-grid">
        {[props.children, 'Copied'].map((words) => <span key={words} aria-hidden className="invisible col-start-1 row-start-1">{words}</span>)}
        <TextSwap mode="crossfade" className="col-start-1 row-start-1">{copied ? 'Copied' : props.children}</TextSwap>
      </span>
    </Button>
  )
}
