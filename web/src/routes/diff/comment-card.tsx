import { useEffect, useRef } from 'react'
import { Pencil, Trash2 } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { DiffBlock } from '@/components/ui/session-blocks'
import { Textarea } from '@/components/ui/textarea'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { formatKeys } from '@/lib/keybindings'
import { cn } from '@/lib/utils'
import type { PatchLine } from '@/routes/diff/parse'
import { claimFocus, closeEditor, editComment, lineLabel, quotePatch, removeComment, updateComment, type ReviewComment } from '@/routes/diff/review'

export function CommentCard({
  runID,
  comment,
  lines,
  outdated = false,
  onRemoved,
}: {
  runID: string
  comment: ReviewComment
  /** The commented lines as the diff shows them now. */
  lines: PatchLine[]
  outdated?: boolean
  onRemoved?: () => void
}) {
  const coarse = useMediaQuery(coarsePointer)
  const card = useRef<HTMLElement>(null)
  const field = useRef<HTMLTextAreaElement>(null)
  const edit = useRef<HTMLButtonElement>(null)
  const editing = comment.draft !== undefined
  const draft = comment.draft ?? ''
  const label = lineLabel(lines)
  const where = `${comment.path}:${label}`

  useEffect(() => {
    if (!editing || !claimFocus(comment.id)) return
    field.current?.focus()
    card.current?.scrollIntoView({ block: 'nearest' })
  }, [editing, comment.id, comment.lines])

  const close = (keep: boolean) => {
    const stays = Boolean((keep && draft.trim()) || comment.body)
    closeEditor(runID, comment.id, keep)
    if (stays) requestAnimationFrame(() => edit.current?.focus())
    else onRemoved?.()
  }

  const extend = !comment.body && !draft && !outdated
  // Edit and Delete show while the card is hovered or holds focus; a touch screen has no hover, so there they stay.
  const quiet = 'pointer-fine:opacity-0 pointer-fine:group-hover/comment:opacity-100 pointer-fine:group-focus-within/comment:opacity-100'
  return (
    <article
      ref={card}
      aria-label={`Comment on ${where}`}
      className="group/comment flex max-w-160 scroll-mb-14 flex-col gap-2 rounded-card bg-raised bg-linear-to-b from-accent/(--tone-wash) to-accent/(--tone-wash) px-3 py-2.5 text-ui text-text shadow-lit ring-1 ring-accent/(--tone-ring) ring-inset forced-colors:outline-1 forced-colors:outline-solid coarse:scroll-mb-16"
    >
      <header className="flex min-h-6 min-w-0 items-center gap-2">
        <p className={cn('min-w-0 flex-1', !outdated && 'truncate')}>
          {outdated ? (
            <span className="text-ui-sm text-muted">Outdated: the diff no longer shows these lines. It is sent with this quote.</span>
          ) : (
            <>
              <span className="font-medium tabular-nums">{label.includes('-') ? 'Lines' : 'Line'} {label}</span>
              {extend && <span className="ml-2 text-ui-sm text-muted">{coarse ? 'Tap' : 'Shift-click'} a line to extend</span>}
            </>
          )}
        </p>
        {!editing && (
          <>
            <Button ref={edit} variant="ghost" size="icon-sm" label="Edit comment" className={quiet} onClick={() => editComment(runID, comment)}>
              <Pencil />
            </Button>
            <Button
              variant="ghost"
              size="icon-sm"
              label="Delete comment"
              className={quiet}
              onClick={() => {
                removeComment(runID, comment.id)
                onRemoved?.()
              }}
            >
              <Trash2 />
            </Button>
          </>
        )}
      </header>
      {outdated && <DiffBlock path={comment.path} patch={quotePatch(lines)} />}
      {editing ? (
        <>
          <Textarea
            ref={field}
            aria-label={`Comment on ${where}`}
            rows={3}
            value={draft}
            placeholder="Tell the agent what to change"
            onChange={(event) => updateComment(runID, comment.id, { draft: event.target.value })}
            onKeyDown={(event) => {
              if (event.nativeEvent.isComposing) return
              if (event.key === 'Enter' && (event.metaKey || event.ctrlKey) && draft.trim()) {
                event.preventDefault()
                close(true)
              } else if (event.key === 'Escape' && draft.trim() === comment.body) {
                event.preventDefault()
                close(false)
              }
            }}
          />
          <div className="flex min-w-0 items-center justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={() => close(false)}>
              Cancel
            </Button>
            <Button
              variant="secondary"
              size="sm"
              hint={coarse ? undefined : `Comment / ${formatKeys('$mod+Enter')}`}
              disabled={!draft.trim()}
              onClick={() => close(true)}
            >
              Comment
            </Button>
          </div>
        </>
      ) : (
        <p className="break-words whitespace-pre-wrap">{comment.body}</p>
      )}
    </article>
  )
}
