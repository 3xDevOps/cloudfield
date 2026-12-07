import { useEffect } from 'react'
import { toast } from 'sonner'
import { hasLaunchImages, takeLaunchImages } from '@/components/launch/launch-images'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { randomID } from '@/lib/utils'
import { useStore } from '@/store'
import { uploadDraftFiles } from '@/routes/run/composer-images'
import { isTerminal, type RunRecord } from '@/store/runs'
import { sessionLease } from '@/store/session-stream'

/**
 * Sends the images picked in the New session dialog once the agent has
 * taken the task: a message sent while an Enhanced agent starts is
 * delivered ahead of the task, and turn 0 holds only what the agent reports
 * as it starts. A refused send leaves them in the composer.
 */
export function useLaunchImages(run: RunRecord) {
  const session = useStore((s) => (run.acp ? s.acpSessions[run.id] : undefined))
  const running = run.status !== 'queued' && run.status !== 'provisioning' && !isTerminal(run.status)
  const ready = run.acp
    ? running && session?.stream === 'live' && !session.starting && (!run.task || session.turns.some((turn) => turn.turn > 0))
    : running
  const steer = session?.state?.turn_in_flight ?? false
  useEffect(() => {
    if (!ready || !hasLaunchImages(run.id)) return
    const files = takeLaunchImages(run.id)
    void (async () => {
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
    })()
  }, [run.id, ready])
}
