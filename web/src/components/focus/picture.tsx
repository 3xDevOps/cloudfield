import { useEffect, useId, useState } from 'react'
import { create } from 'zustand'
import { FileImage } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { api, ApiError, codeDenied } from '@/lib/api'
import { message } from '@/lib/format'
import type { QuestionPicture } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'

// One read per capture for every place that shows it; a new member, or a change in what they reach, reads afresh.
const reads = new Map<string, Promise<string>>()

// Counts workspaces leaving the list however that is learnt, a reconnect's snapshot included, which notes no reach change.
const useDropped = create<{ count: number }>(() => ({ count: 0 }))

useStore.subscribe((state, previous) => {
  const dropped = state.workspaces !== previous.workspaces && Object.keys(previous.workspaces).some((id) => !state.workspaces[id])
  if (state.identityKey === previous.identityKey && state.reachChanges === previous.reachChanges && !dropped) return
  for (const read of reads.values()) void read.then(URL.revokeObjectURL, () => undefined)
  reads.clear()
  if (dropped) useDropped.setState((s) => ({ count: s.count + 1 }))
})

/** What the signed-in person reaches, as a key: it changes with the member, an access change or a workspace leaving the list. */
export function useReach(): string {
  const reach = useStore((s) => `${s.identityKey}\n${s.reachChanges}`)
  return `${reach}\n${useDropped((s) => s.count)}`
}

function read(runID: string, packet: string, artifact: string): Promise<string> {
  const key = `${runID}/${packet}/${artifact}`
  let pending = reads.get(key)
  if (!pending) {
    pending = api
      .devArtifactDownload({ run_id: runID, artifact_id: artifact, evidence_packet_id: packet })
      .then((blob) => URL.createObjectURL(blob))
    pending.catch(() => reads.delete(key))
    reads.set(key, pending)
  }
  return pending
}

type Loaded = { url: string } | { error: string; denied: boolean } | null

/** Reads a capture once it is needed; an expired one is never read. */
export function usePicture(runID: string, wanted: Pick<QuestionPicture, 'packet_id' | 'artifact_id' | 'expired'> | undefined): { loaded: Loaded; retry: () => void } {
  const picture = wanted?.expired ? undefined : wanted
  const reach = useReach()
  const [attempt, setAttempt] = useState(0)
  const [loaded, setLoaded] = useState<{ key: string; value: Loaded }>({ key: '', value: null })
  const packet = picture?.packet_id
  const artifact = picture?.artifact_id
  const key = picture ? `${runID}/${packet}/${artifact}/${attempt}/${reach}` : ''
  // Keyed on the capture, not the picture record: each list read brings new records for the same capture.
  useEffect(() => {
    if (packet === undefined || artifact === undefined) return
    let live = true
    read(runID, packet, artifact).then(
      (url) => live && setLoaded({ key, value: { url } }),
      (err: unknown) => live && setLoaded({ key, value: { error: message(err), denied: err instanceof ApiError && err.code === codeDenied } }),
    )
    return () => {
      live = false
    }
  }, [runID, packet, artifact, key])
  return { loaded: loaded.key === key ? loaded.value : null, retry: () => setAttempt((n) => n + 1) }
}

/**
 * A capture an option shows, fit inside its box, or with `crop` as wide as its box from the top, the box clipping what
 * falls below. `name` says which picture it is; the asker's description and caption are read with it.
 */
export function Picture({ runID, picture, name, className, thumbnail = false, crop = false }: { runID: string; picture: QuestionPicture; name?: string; className?: string; thumbnail?: boolean; crop?: boolean }) {
  const { loaded, retry } = usePicture(runID, picture)
  const described = useId()
  if (picture.expired) {
    if (thumbnail) {
      return (
        <span aria-hidden data-expired className={cn('flex size-full items-center justify-center gap-1 bg-chrome text-ui-sm text-muted', className)}>
          <FileImage className="size-3.5 shrink-0" />
          Expired
        </span>
      )
    }
    return (
      <div className={cn('flex size-full items-center justify-center gap-2 p-4 text-ui-sm text-muted', className)}>
        <FileImage aria-hidden className="size-4" />
        <p aria-hidden>Expired</p>
        <p className="sr-only">{name ? `${name}: This picture has expired.` : 'This picture has expired.'}</p>
      </div>
    )
  }
  if (loaded && 'url' in loaded) {
    if (thumbnail) return <img src={loaded.url} alt="" className={cn('size-full object-contain', className)} />
    return (
      <>
        <img src={loaded.url} alt={name ?? picture.alt} aria-describedby={name ? described : undefined} className={cn(crop ? 'absolute inset-x-0 top-0 h-auto w-full' : 'size-full object-contain', className)} />
        {name && <span id={described} hidden>{`${picture.alt}. ${picture.caption}`}</span>}
      </>
    )
  }
  if (thumbnail) return <span aria-hidden className={cn('block size-full bg-chrome', className)} />
  return (
    <div className={cn('flex size-full flex-col items-center justify-center gap-2 p-4 text-center text-ui-sm text-muted', className)}>
      {loaded === null ? (
        <p role="status">Loading picture…</p>
      ) : (
        <>
          <FileImage aria-hidden className="size-4" />
          <p className="text-text">{loaded.denied ? 'You can’t view this picture.' : 'Could not load this picture'}</p>
          <p className={crop ? 'wrap-anywhere' : 'break-words'}>{loaded.error}</p>
          {!loaded.denied && <Button size="sm" variant="secondary" className="h-11 px-3" onClick={retry}>Retry</Button>}
        </>
      )}
    </div>
  )
}
