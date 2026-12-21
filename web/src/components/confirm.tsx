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
  tone?: 'danger'
  children?: ReactNode
}) {
  const [busy, setBusy] = useState(false)
  const late = usePastDeadline(busy)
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
  const confirm = async () => {
    setBusy(true)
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
  return (
    <AlertDialog open onOpenChange={() => (!busy || late) && close()}>
      <AlertDialogContent
        {...returnFocus}
        size={secondary ? 'md' : undefined}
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
        <AlertDialogFooter escapeHint={!busy}>
          {secondary}
          <AlertDialogCancel ref={cancel} className={focusRingShown} disabled={busy && !late}>{late || !action ? 'Close' : 'Cancel'}</AlertDialogCancel>
          {action && (
            <AlertDialogAction
              variant={tone}
              disabled={busy}
              onClick={(event) => {
                event.preventDefault()
                void confirm()
              }}
            >
              {late ? stillWaiting : busy ? pending ?? action : action}
            </AlertDialogAction>
          )}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
