import { useId, useRef } from 'react'
import type * as React from 'react'
import { DictationButton } from '@/components/dictation/dictation-button'
import { setDictationState, useDictationState } from '@/components/dictation/state'
import { LaunchImageButton, LaunchImageThumbs, type LaunchImages } from '@/components/launch/launch-images'
import { Callout } from '@/components/ui/callout'
import { noteTextOnlyPaste } from '@/lib/clipboard'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { isPress, shortcutLabel } from '@/lib/keybindings'
import { useFileDrop } from '@/lib/file-drag'
import { clipboardFiles } from '@/lib/term-clipboard'
import type { LaunchMode } from '@/lib/types'
import { cn } from '@/lib/utils'
import { ComposerBox, ErrorLine } from '@/routes/run/composer-box'
import { toolSquare } from '@/routes/run/composer-fold'
import { DropOverlay } from '@/routes/run/composer-dropzone'
import { maxAttachments } from '@/routes/run/composer-images'

/**
 * New session's message box: the session chat's box, holding the task, the linked issue and images over it, and
 * Attach, Dictate and `launch` under it. `shared` titles a notice over text handed over from elsewhere, which shows
 * whole until edited. Enter calls `onEnter`, a held one only once; Esc with nothing typed calls `onEscape`.
 */
export function LaunchBox({ mode, task, onTask, shared, images: offered, chips, status, launch, disabled, onEnter, onEscape }: {
  mode: LaunchMode
  task: string
  onTask: (task: string) => void
  shared?: string
  images?: LaunchImages
  chips?: React.ReactNode
  /** Why Launch is off, or how the launch is going, beside it. */
  status: React.ReactNode
  launch: React.ReactNode
  disabled: boolean
  onEnter: () => void
  onEscape: () => void
}) {
  const textarea = useRef<HTMLTextAreaElement>(null)
  const { preview } = useDictationState(textarea)
  const hintID = useId()
  const coarse = useMediaQuery(coarsePointer)
  const characters = [...task].length
  const lines = task.split('\n').length
  const imagesOff = mode !== 'acp'
  const imageNote = mode === 'headless'
    ? `A Background session cannot take images: its task is text only and it takes no input after it starts.${offered ? ' Enhanced attaches images to the task.' : ''}`
    : offered
      ? "Enhanced attaches images to the task. In Standard, paste them into the session's message box once it starts."
      : "The task takes text only. Paste images into the session's message box once it starts."
  const images = imagesOff ? undefined : offered
  const room = images && !disabled ? maxAttachments - images.images.length : 0
  const drop = useFileDrop({ limit: room, onFiles: (files) => images?.add(files) })
  const blocked = !offered ? undefined : imagesOff ? imageNote : disabled ? 'Images cannot be attached while launching' : room > 0 ? undefined : `At most ${maxAttachments} images`
  const thumbs = images && images.images.length > 0
  return (
    <>
      {shared && (
        <Callout tone="neutral" role="status" title={shared}>
          {characters} {characters === 1 ? 'character' : 'characters'}, {lines} {lines === 1 ? 'line' : 'lines'}. Nothing runs until you choose Launch.
        </Callout>
      )}
      {offered?.error && <ErrorLine onDismiss={offered.clearError}>{offered.error}</ErrorLine>}
      {/* Shared text shows whole until edited, past the phone's own cap on the text box. */}
      <div className={cn('relative', shared ? '[&_textarea]:[--composer-lines:none]' : '[--composer-lines:20rem]')} {...(offered && drop.handlers)}>
        <ComposerBox
          textarea={textarea}
          label="Task"
          autoFocus
          value={preview?.base === task ? preview.text : task}
          readOnly={disabled}
          required={mode === 'headless'}
          placeholder="Describe the task"
          describedBy={hintID}
          onChange={(value) => onTask(value)}
          onFocusChange={() => {}}
          onSend={onEnter}
          onEscape={onEscape}
          onKeyDown={(event) => { if (event.repeat && isPress(event.nativeEvent, 'composer-send')) event.preventDefault() }}
          onPaste={images ? (event) => {
            const files = clipboardFiles(event.clipboardData)
            if (disabled || !files.length) return
            if (!event.clipboardData.getData('text/plain').trim()) event.preventDefault()
            images.add(files)
          } : (event) => noteTextOnlyPaste(event, imageNote)}
          images={(chips || thumbs) && (
            <div className="flex min-w-0 flex-wrap gap-1.5 pb-2">
              {chips}
              {images && <LaunchImageThumbs images={images} disabled={disabled} />}
            </div>
          )}
          tools={(
            <>
              {offered && <LaunchImageButton images={offered} refusal={imagesOff ? imageNote : undefined} disabled={disabled} />}
              <p role="status" className="ml-auto min-w-0 px-1 text-right text-ui-sm text-muted empty:hidden">{status}</p>
            </>
          )}
          send={(
            <>
              <DictationButton
                textarea={textarea}
                onInsert={onTask}
                onPreview={(text) => setDictationState(textarea, { preview: { base: task, text } })}
                className={cn(toolSquare, 'rounded-control')}
              />
              {launch}
            </>
          )}
        />
        {offered && drop.count !== null && <DropOverlay count={drop.count} refused={drop.refused} blocked={blocked} limit={room} compact />}
      </div>
      <p id={hintID} className="sr-only">{coarse ? '' : `${shortcutLabel('composer-send')} launches, Shift+${shortcutLabel('composer-send')} adds a line.`}</p>
    </>
  )
}
