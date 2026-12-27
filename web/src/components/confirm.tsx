import { type ReactNode, useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Callout } from '@/components/ui/callout'
import { message } from '@/lib/format'
import { useReturnFocus } from '@/lib/hooks'
import { focusRingShown } from '@/lib/utils'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'

/**
 * Holds open until the server answers, and keeps its refusal on screen. Past
 * the deadline it can be closed; the request still finishes, `onDone` learns
 * whether the dialog is still open, and a failure then shows as a toast.
 * After a confirmed action the opener may be gone, so `focusAfter`, when
 * given, picks where focus goes. Without `action`, as after a refusal that
 * retrying cannot change, only Close is left, beside `secondary` when given.
 * `alternative` is a second action, one that loses something, which waits and
 * is refused as the first.
 * `tone="danger"` marks an action that loses something.
 */
export function Confirm({
  title,
  description,
  action,
  pending,
  onConfirm,
  onDone,
  focusAfter,
  onClose,
  secondary,
  alternative,
  tone,
  children,
}: {
  title: string
  description: ReactNode
  action?: string
  pending?: string
  onConfirm: () => Promise<unknown>
  onDone?: (open: boolean) => void
  focusAfter?: () => void
  onClose: () => void
  secondary?: ReactNode
  alternative?: { action: string; disabled?: boolean; onConfirm: () => Promise<unknown> }
  tone?: 'danger'
  children?: ReactNode
}) {
  const [busy, setBusy] = useState<string | false>(false)
  const late = usePastDeadline(!!busy)
  const [error, setError] = useState<string | null>(null)
  const closed = useRef(false)
  const confirmed = useRef(false)
  const returnFocus = useReturnFocus()
  const cancel = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (!action) cancel.current?.focus()
  }, [action])
  const close = () => {
    closed.current = true
    onClose()
  }
  const confirm = async (action: string, onConfirm: () => Promise<unknown>) => {
    setBusy(action)
    setError(null)
    try {
      await onConfirm()
      confirmed.current = true
      onDone?.(!closed.current)
      if (!closed.current) onClose()
    } catch (err) {
      if (closed.current) toast.error(`${action} failed: ${message(err)}`)
      setBusy(false)
      setError(message(err))
    }
  }
  const label = (action: string) => (busy !== action ? action : late ? stillWaiting : pending ?? action)
  return (
    <AlertDialog open onOpenChange={() => (!busy || late) && close()}>
      <AlertDialogContent
        {...returnFocus}
        size={secondary || alternative ? 'md' : undefined}
        onCloseAutoFocus={(event) => {
          if (!confirmed.current || !focusAfter) return returnFocus.onCloseAutoFocus(event)
          event.preventDefault()
          focusAfter()
        }}
      >
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription>{description}</AlertDialogDescription>
        </AlertDialogHeader>
        {children}
        {error && <Callout tone="failed" role="alert">{error}</Callout>}
        <AlertDialogFooter escapeHint={!busy && !alternative}>
          {secondary}
          <AlertDialogCancel ref={cancel} className={focusRingShown} disabled={!!busy && !late}>{late || !action ? 'Close' : 'Cancel'}</AlertDialogCancel>
          {alternative && (
            <AlertDialogAction
              variant="danger"
              disabled={!!busy || alternative.disabled}
              onClick={(event) => {
                event.preventDefault()
                void confirm(alternative.action, alternative.onConfirm)
              }}
            >
              {label(alternative.action)}
            </AlertDialogAction>
          )}
          {action && (
            <AlertDialogAction
              variant={tone}
              disabled={!!busy}
              onClick={(event) => {
                event.preventDefault()
                void confirm(action, onConfirm)
              }}
            >
              {label(action)}
            </AlertDialogAction>
          )}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
