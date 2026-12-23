import { useEffect } from 'react'
import { toast } from 'sonner'
import { takeLaunchImages } from '@/components/launch/launch-images'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { holdRestart } from '@/lib/unsent'
import { randomID } from '@/lib/utils'
import { useStore } from '@/store'
import { uploadDraftFiles } from '@/routes/run/composer-images'
import { isTerminal, type RunRecord } from '@/store/runs'
import { sessionLease } from '@/store/session-stream'

/**
 * Sends an Enhanced session the images picked for it on New session, which its agent takes once it has the task: a
 * message sent while the agent starts is delivered ahead of the task. A refused send leaves them in the composer.
 */
export async function sendLaunchImages(runID: string) {
  const files = takeLaunchImages(runID)
  if (!files.length) return
  const release = holdRestart()
  const steer = useStore.getState().acpSessions[runID]?.state?.turn_in_flight ?? false
  try {
    const attachments: string[] = []
    for (const file of files) attachments.push((await api.uploadTerminalImage(file, runID)).path)
    const result = await api.runInject(runID, '', randomID('launch-images'), { steer, lease: sessionLease(useStore, runID), attachments })
    useStore.getState().upsertRoomMessage(result.message)
    const delivery = result.receipt === 'not_sent' || result.receipt === 'uncertain' ? result.receipt : result.message.state
    if (delivery === 'sent' || delivery === 'queued') return
    if (delivery === 'uncertain') {
      toast.error(`Delivery of your ${files.length === 1 ? 'image' : 'images'} is uncertain`, { description: result.message.failure?.message ?? 'Check the conversation before sending them again.' })
      return
    }
    throw new Error(result.message.failure?.message ?? 'The message was not sent.')
  } catch (err) {
    toast.error(`${files.length === 1 ? 'Image' : 'Images'} not sent: ${message(err)}`, { description: 'They are in the message box to send again.' })
    void uploadDraftFiles(runID, files)
  } finally {
    release()
  }
}

/** Sends the session on screen its launch images once its agent has the task; turn 0 holds only what the agent reports as it starts. */
export function useSendLaunchImages(run: RunRecord) {
  const running = run.status !== 'queued' && run.status !== 'provisioning' && !isTerminal(run.status)
  const ready = useStore((s) => {
    const session = run.acp ? s.acpSessions[run.id] : undefined
    return running && session?.stream === 'live' && !session.starting && (!run.task || session.turns.some((turn) => turn.turn > 0))
  })
  useEffect(() => {
    if (ready) void sendLaunchImages(run.id)
  }, [run.id, ready])
}
