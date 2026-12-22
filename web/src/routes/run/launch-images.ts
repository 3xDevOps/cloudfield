import { useEffect } from 'react'
import { toast } from 'sonner'
import { hasLaunchImages, takeLaunchImages } from '@/components/launch/launch-images'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { holdWhile } from '@/lib/unsent'
import { randomID } from '@/lib/utils'
import { useStore } from '@/store'
import { uploadDraftFiles } from '@/routes/run/composer-images'
import { isTerminal, type RunRecord } from '@/store/runs'
import { sessionLease } from '@/store/session-stream'

/**
 * Sends an Enhanced session the images picked in the New session dialog
 * once the agent has taken the task: a message sent while the agent starts
 * is delivered ahead of the task, and turn 0 holds only what the agent
 * reports as it starts. A refused send leaves them in the composer.
 */
export function useSendLaunchImages(run: RunRecord) {
  const running = run.status !== 'queued' && run.status !== 'provisioning' && !isTerminal(run.status)
  const ready = useStore((s) => {
    const session = run.acp ? s.acpSessions[run.id] : undefined
    return running && session?.stream === 'live' && !session.starting && (!run.task || session.turns.some((turn) => turn.turn > 0))
  })
  useEffect(() => {
    if (!ready || !hasLaunchImages(run.id)) return
    const files = takeLaunchImages(run.id)
    const steer = useStore.getState().acpSessions[run.id]?.state?.turn_in_flight ?? false
    void holdWhile((async () => {
      try {
        const attachments: string[] = []
        for (const file of files) attachments.push((await api.uploadTerminalImage(file, run.id)).path)
        const result = await api.runInject(run.id, '', randomID('launch-images'), { steer, lease: sessionLease(useStore, run.id), attachments })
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
        void uploadDraftFiles(run.id, files)
      }
    })())
  }, [run.id, ready])
}
