import type { RefObject } from 'react'
import { setDictationState, useDictationState } from '@/components/dictation/state'
import { X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'

const literal = /((?:sudo )?(?:cloudfield|cloudfield|cfd)-server dictation install|\/[\w.@-]+(?:\/[\w.@-]+)+)/

/** The last dictation failure or empty result for `textarea`, verbatim, above the box it belongs to. */
export function DictationNotice({ textarea, className }: { textarea: RefObject<HTMLTextAreaElement | null>; className?: string }) {
  const { notice } = useDictationState(textarea)
  if (!notice) return null
  const parts = notice.text.split(literal)
  return (
    <Callout
      role={notice.error ? 'alert' : 'status'}
      data-slot="dictation-notice"
      tone={notice.error ? 'failed' : 'neutral'}
      className={className}
      actions={(
        <Button
          type="button"
          size="icon-sm"
          variant="ghost"
          label="Dismiss"
          onClick={() => {
            setDictationState(textarea, { notice: null })
            textarea.current?.focus()
          }}
        >
          <X />
        </Button>
      )}
    >
      <div className="select-text">
        <p>{parts.map((part, i) => (i % 2 ? <Code key={i}>{part}</Code> : part))}</p>
        {notice.hint && <p className="text-ui-sm text-muted">{notice.hint}</p>}
      </div>
    </Callout>
  )
}
