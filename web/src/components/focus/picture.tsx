import { useEffect, useState } from 'react'
import { FileImage } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import type { QuestionPicture } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'

// One read per capture for every place that shows it; a new member reads afresh.
const reads = new Map<string, Promise<string>>()

useStore.subscribe((state, previous) => {
  if (state.identityKey === previous.identityKey) return
  for (const read of reads.values()) void read.then(URL.revokeObjectURL, () => undefined)
  reads.clear()
})

function read(runID: string, picture: QuestionPicture): Promise<string> {
  const key = `${runID}/${picture.packet_id}/${picture.artifact_id}`
  let pending = reads.get(key)
  if (!pending) {
    pending = api
      .devArtifactDownload({ run_id: runID, artifact_id: picture.artifact_id, evidence_packet_id: picture.packet_id })
      .then((blob) => URL.createObjectURL(blob))
    pending.catch(() => reads.delete(key))
    reads.set(key, pending)
  }
  return pending
}

type Loaded = { url: string } | { error: string } | null

export function usePicture(runID: string, picture: QuestionPicture | undefined): { loaded: Loaded; retry: () => void } {
  const [attempt, setAttempt] = useState(0)
  const [loaded, setLoaded] = useState<{ key: string; value: Loaded }>({ key: '', value: null })
  const key = picture ? `${runID}/${picture.packet_id}/${picture.artifact_id}/${attempt}` : ''
  useEffect(() => {
    if (!picture) return
    let live = true
    read(runID, picture).then(
      (url) => live && setLoaded({ key, value: { url } }),
      (err: unknown) => live && setLoaded({ key, value: { error: message(err) } }),
    )
    return () => {
      live = false
    }
  }, [runID, picture, key])
  return { loaded: loaded.key === key ? loaded.value : null, retry: () => setAttempt((n) => n + 1) }
}

/** A capture an option shows, fit inside its box; `alt` is the asker's description, read with its caption. */
export function Picture({ runID, picture, className, thumbnail = false }: { runID: string; picture: QuestionPicture; className?: string; thumbnail?: boolean }) {
  const { loaded, retry } = usePicture(runID, picture)
  if (loaded && 'url' in loaded) {
    return <img src={loaded.url} alt={thumbnail ? '' : picture.alt} className={cn('size-full object-contain', className)} />
  }
  if (thumbnail) return <span aria-hidden className={cn('block size-full bg-chrome', className)} />
  return (
    <div className={cn('flex size-full flex-col items-center justify-center gap-2 p-4 text-center text-ui-sm text-muted', className)}>
      {loaded === null ? (
        <p role="status">Loading picture…</p>
      ) : (
        <>
          <FileImage aria-hidden className="size-4" />
          <p className="text-text">Could not load this picture</p>
          <p className="break-words">{loaded.error}</p>
          <Button size="sm" variant="secondary" onClick={retry}>Retry</Button>
        </>
      )}
    </div>
  )
}
