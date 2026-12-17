import { connectSessionStream } from '@/lib/acp-stream'
import { ApiError, type Api } from '@/lib/api'
import { conversationUnreadable, type AssistantFrame } from '@/lib/assistant-types'
import { message } from '@/lib/format'
import { drawKinds } from '@/lib/kinds'
import type { RootStore } from '@/store'
import { assistantSessionID } from '@/store/assistant'
import { batchNotifications } from '@/store/batch'

const historyPage = 1000

const statusReads = new WeakMap<RootStore, number>()

/**
 * The one status read, made before a stream connects; the stream's status frames keep it current. Only the latest read
 * of a store applies, so an older reply arriving last does not overwrite a newer one.
 */
export async function refreshAssistant(store: RootStore, client: Api): Promise<void> {
  const identity = store.getState().identityKey
  const read = (statusReads.get(store) ?? 0) + 1
  statusReads.set(store, read)
  const latest = () => statusReads.get(store) === read && store.getState().identityKey === identity
  try {
    const status = await client.assistantStatus()
    if (latest()) store.getState().setAssistantStatus(status)
  } catch (err) {
    if (latest()) store.getState().setAssistantStatusError(message(err))
  }
}

export function connectAssistant(store: RootStore, client: Api): () => void {
  const id = assistantSessionID
  const stream = connectSessionStream(id, {
    afterSeq: () => store.getState().acpSessions[id]?.seq ?? 0,
    lease: () => ({}),
    onAck: (ack) => {
      store.getState().clearAssistantUnreadable()
      void batchNotifications(store, async () => store.getState().acpAck(id, ack))
    },
    onFrames: (frames) => {
      const wire = frames as AssistantFrame[]
      void batchNotifications(store, async () => {
        for (const frame of wire) {
          if (frame.status) store.getState().setAssistantStatus(frame.status)
        }
        const items = wire.filter((frame) => frame.item || frame.reset)
        if (items.length > 0) store.getState().acpFrames(id, items)
        // A recommendation shows beside its question in Needs you, which reads it from the server.
        if (wire.some((frame) => frame.item?.screen?.kind === 'recommend')) store.getState().noteCardEvent()
      })
    },
    onControl: () => {},
    onTakeover: () => {},
    onState: (state, error, reason) => {
      if (reason === conversationUnreadable && error) store.getState().setAssistantUnreadable(error)
      store.getState().acpStream(id, state, error)
    },
  }, {
    url: () => client.assistantSocket(),
    header: (afterSeq) => ({ after_seq: afterSeq, epoch: store.getState().acpSessions[id]?.epoch ?? 0, kinds: drawKinds }),
  })
  return () => {
    stream.close()
    void batchNotifications(store, async () => store.getState().acpStream(id, 'connecting'))
  }
}

export async function loadOlderAssistant(store: RootStore, client: Api): Promise<void> {
  const id = assistantSessionID
  const session = store.getState().acpSessions[id]
  if (!session?.more || session.olderLoading) return
  const generation = store.getState().assistantGeneration
  // historyGeneration restarts at zero when a new conversation recreates the entry, so it cannot tell conversations apart.
  const current = () => store.getState().assistantGeneration === generation &&
    store.getState().acpSessions[id]?.historyGeneration === session.historyGeneration
  store.getState().acpOlderState(id, true)
  try {
    const page = await client.assistantHistory(session.oldestSeq, historyPage)
    if (!current()) return
    const oldest = page.frames.find((frame) => frame.item)?.item?.seq ?? 0
    store.getState().acpOlder(id, page.frames, oldest > (page.oldest_seq ?? 1), page.truncated_before)
  } catch (err) {
    if (current()) {
      noteUnreadable(store, err)
      store.getState().acpOlderState(id, false, message(err))
    }
  }
}

/** A read refused because the conversation cannot be read puts the server's sentence in the panel. */
export function noteUnreadable(store: RootStore, err: unknown) {
  if (err instanceof ApiError && err.data?.reason === conversationUnreadable) store.getState().setAssistantUnreadable(err.message)
}
