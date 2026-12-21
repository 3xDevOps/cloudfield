import type * as React from 'react'
import { useCallback, useEffect, useRef, useState } from 'react'
import type { Terminal } from '@xterm/xterm'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { CircleX, ImageUp } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { api, MAX_TERMINAL_IMAGE_BYTES, TERMINAL_IMAGE_TYPES } from '@/lib/api'
import { message } from '@/lib/format'
import { pasteClipboard as pasteClipboardTextOrImage, registerClipboardImages } from '@/lib/term-clipboard'
import { useCapability } from '@/store/hooks'

const imageAccept = TERMINAL_IMAGE_TYPES.join(',')

type TerminalImageIdentity = {
  terminal: Terminal | null
  target: string | undefined
  key: string | undefined
  enabled: boolean
}

type TerminalImageProps = {
  terminal: Terminal | null
  imageTarget?: string
  imageTargetKey?: string
  imageUploadEnabled?: boolean
  focusTerminal: () => void
}
export type TerminalImageController = {
  canUpload: boolean
  openPicker: () => void
  pasteImages: (files: File[]) => Promise<void>
  pasteClipboard: () => Promise<void>
  dialog: React.ReactNode
}

function shellQuote(path: string): string {
  return `'${path.replaceAll("'", "'\\''")}'`
}


function sameIdentity(a: TerminalImageIdentity, b: TerminalImageIdentity): boolean {
  return a.terminal === b.terminal && a.target === b.target && a.key === b.key && a.enabled === b.enabled
}

export function useTerminalImage({
  terminal,
  imageTarget,
  imageTargetKey,
  imageUploadEnabled = true,
  focusTerminal,
}: TerminalImageProps): TerminalImageController {
  const capability = useCapability()
  const uploadEnabled = imageUploadEnabled
  const canUpload =
    terminal !== null && uploadEnabled && capability.hasMethod('terminal.image')
  const picker = useRef<HTMLInputElement>(null)
  const canUploadRef = useRef(canUpload)
  canUploadRef.current = canUpload
  const [open, setOpen] = useState(false)
  const [selected, setSelected] = useState<File | null>(null)
  const [preview, setPreview] = useState<string | null>(null)
  const [uploading, setUploading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const inserted = useRef(false)
  const identityRef = useRef<TerminalImageIdentity>({
    terminal: null,
    target: undefined,
    key: undefined,
    enabled: true,
  })
  const pickerRequest = useRef<{ identity: TerminalImageIdentity; token: number } | null>(null)
  const generation = useRef(0)
  const identity = {
    terminal,
    target: imageTarget,
    key: imageTargetKey,
    enabled: uploadEnabled,
  }
  const identityChanged = !sameIdentity(identityRef.current, identity)
  identityRef.current = identity

  useEffect(() => {
    if (!identityChanged) return
    generation.current += 1
    pickerRequest.current = null
    setOpen(false)
    setSelected(null)
    setError(null)
    setUploading(false)
  }, [identityChanged, terminal, imageTarget, imageTargetKey, uploadEnabled])

  useEffect(() => {
    return () => {
      generation.current += 1
    }
  }, [])

  useEffect(() => {
    if (!selected) {
      setPreview(null)
      return
    }
    if (typeof URL.createObjectURL !== 'function') {
      setPreview(null)
      return
    }
    const url = URL.createObjectURL(selected)
    setPreview(url)
    return () => URL.revokeObjectURL(url)
  }, [selected])

  const openFiles = useCallback(
    (files: File[]) => {
      if (!canUpload || uploading) return
      if (files.length > 1) {
        setSelected(null)
        setError('Choose one image at a time.')
        setOpen(true)
        return
      }
      const file = files.find((candidate) => candidate.type.startsWith('image/')) ?? files[0] ?? null
      if (!file) return
      setSelected(file)
      setError(validateTerminalImage(file))
      setOpen(true)
    },
    [canUpload, uploading],
  )

  const openPicker = useCallback(() => {
    if (!canUpload) return
    pickerRequest.current = {
      identity: identityRef.current,
      token: generation.current,
    }
    picker.current?.click()
  }, [canUpload])

  const pasteImages = useCallback(
    (files: File[]) => {
      openFiles(files)
      return Promise.resolve()
    },
    [openFiles],
  )
  useEffect(() => {
    if (!terminal || !canUpload) return
    const started = identityRef.current
    const token = generation.current
    return registerClipboardImages(terminal, (files) => {
      if (
        !canUploadRef.current ||
        token !== generation.current ||
        !sameIdentity(identityRef.current, started)
      ) {
        return Promise.resolve()
      }
      return pasteImages(files)
    })
  }, [
    canUpload,
    imageTarget,
    imageTargetKey,
    pasteImages,
    terminal,
    uploadEnabled,
  ])

  const pasteClipboardImages = useCallback(() => {
    if (!terminal) return Promise.resolve()
    if (!canUpload) {
      return pasteClipboardTextOrImage(terminal, () => Promise.reject(new Error('take control of this terminal and wait for it to connect, then paste again')), { preferText: true })
    }
    const started = identityRef.current
    const token = generation.current
    return pasteClipboardTextOrImage(terminal, (files) => {
      if (
        !canUploadRef.current ||
        token !== generation.current ||
        !sameIdentity(identityRef.current, started)
      ) {
        return Promise.resolve()
      }
      return pasteImages(files)
    })
  }, [canUpload, pasteImages, terminal])

  const close = useCallback(() => {
    generation.current += 1
    setOpen(false)
    setSelected(null)
    setError(null)
    setUploading(false)
  }, [])

  const upload = useCallback(async () => {
    if (!selected || !terminal || !canUpload || uploading) return
    const started: TerminalImageIdentity = {
      terminal,
      target: imageTarget,
      key: imageTargetKey,
      enabled: uploadEnabled,
    }
    const token = ++generation.current
    setUploading(true)
    setError(null)
    try {
      const result = await api.uploadTerminalImage(selected, imageTarget)
      if (
        token !== generation.current ||
        !canUploadRef.current ||
        !sameIdentity(identityRef.current, started)
      ) {
        return
      }
      terminal.paste(shellQuote(result.path))
      inserted.current = true
      close()
    } catch (err) {
      if (token === generation.current) setError(`Upload failed: ${message(err)}`)
    } finally {
      if (token === generation.current) setUploading(false)
    }
  }, [
    canUpload,
    close,
    imageTarget,
    imageTargetKey,
    selected,
    terminal,
    uploadEnabled,
    uploading,
  ])

  const onFileChange = (event: React.ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(event.currentTarget.files ?? [])
    const request = pickerRequest.current
    pickerRequest.current = null
    event.currentTarget.value = ''
    if (
      request &&
      request.token === generation.current &&
      sameIdentity(identityRef.current, request.identity)
    ) {
      openFiles(files)
    }
  }

  const selectedError = selected ? validateTerminalImage(selected) : null
  const dialog = (
    <>
      <input
        ref={picker}
        type="file"
        accept={imageAccept}
        className="sr-only"
        tabIndex={-1}
        onChange={onFileChange}
      />
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!next) close()
        }}
      >
        <DialogContent
          onCloseAutoFocus={(event) => {
            if (!inserted.current) return
            inserted.current = false
            // Not at upload: the open dialog's focus trap would pull focus back to Upload and insert, which then unmounts.
            event.preventDefault()
            focusTerminal()
          }}
        >
          <DialogHeader>
            <DialogTitle>Upload image to terminal</DialogTitle>
            <DialogDescription>
              Copies the image to the terminal’s home and pastes its path, without running it. PNG, JPEG, GIF or WebP, up to 8 MiB.
            </DialogDescription>
          </DialogHeader>
          <div className="flex min-w-0 flex-col gap-3">
            <Collapsible>
              <CollapsibleTrigger className="text-ui-sm text-muted">How it works</CollapsibleTrigger>
              <CollapsibleContent className="pt-1 pl-5 text-ui-sm text-muted">
                Some clipboard managers provide only a client-local path. The remote terminal cannot read that path; choose the actual image file here.
              </CollapsibleContent>
            </Collapsible>
            {selected && (
              <div className="flex min-w-0 flex-wrap items-center gap-3 rounded-card bg-soft p-2 shadow-sunk">
                {preview ? (
                  <img className="h-30 max-w-full shrink-0 animate-fade-in rounded-control object-contain motion-reduce:animate-none" src={preview} alt="Selected image preview" />
                ) : (
                  <span className="grid h-30 w-30 shrink-0 place-items-center rounded-control bg-canvas text-ui-sm text-muted">Image</span>
                )}
                <div className="flex min-w-0 flex-1 flex-col items-start gap-2">
                  <span className="min-w-0 max-w-full break-words text-ui font-medium">{selected.name || 'Clipboard image'}</span>
                  <Button type="button" variant="secondary" size="sm" onClick={openPicker} disabled={uploading}>
                    Choose another image
                  </Button>
                </div>
              </div>
            )}
            {!selected && (
              <Button type="button" variant="secondary" className="self-start" onClick={openPicker} disabled={uploading}>
                Choose another image
              </Button>
            )}
            {error && (
              <p role="alert" className="flex items-start gap-2 break-words text-ui-sm text-state-failed">
                <span className="flex h-lh shrink-0 items-center"><CircleX aria-hidden className="size-3.5 shrink-0" /></span>
                <span className="min-w-0">{error}</span>
              </p>
            )}
          </div>
          <DialogFooter>
            <Button type="button" variant="secondary" onClick={close}>
              Cancel
            </Button>
            <Button
              type="button"
              busy={uploading}
              onClick={() => void upload()}
              disabled={!selected || !!selectedError}
            >
              <ImageUp aria-hidden />
              Upload and insert
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )

  return { canUpload, openPicker, pasteImages, pasteClipboard: pasteClipboardImages, dialog }
}

export function validateTerminalImage(file: File): string | null {
  if (!(TERMINAL_IMAGE_TYPES as readonly string[]).includes(file.type)) {
    return 'Choose a PNG, JPEG, GIF, or WebP image.'
  }
  if (file.size > MAX_TERMINAL_IMAGE_BYTES) return 'Image must be 8 MiB or smaller.'
  return null
}
