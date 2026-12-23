import { useEffect, useMemo } from 'react'
import { api } from '@/lib/api'
import type { Member } from '@/lib/types'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import { useKeptAnswers } from '@/store/kept'
import type { RunRecord } from '@/store/runs'

interface Kept {
  /** The member list held when this was read; absent once a read failed, so the next box asks again. */
  members?: Record<string, Member>
  ids: string[]
}

const none: string[] = []
const keyOf = (runID: string) => `mentionable:${runID}`

function read(workspaceID: string, runID: string, members: Record<string, Member>) {
  const key = keyOf(runID)
  const kept = useKeptAnswers.getState()[key] as Kept | undefined
  if (kept?.members === members) return
  const asked: Kept = { members, ids: kept?.ids ?? none }
  useKeptAnswers.setState({ [key]: asked })
  // A newer read, or another signed-in member, has replaced the entry this answer is for.
  const land = (next: Kept) => {
    if (useKeptAnswers.getState()[key] === asked) useKeptAnswers.setState({ [key]: next })
  }
  api.runRoomMentionable({ workspace_id: workspaceID, run_id: runID }).then(
    ({ member_ids }) => land({ members, ids: member_ids }),
    () => land({ ids: asked.ids }),
  )
}

/**
 * The people a message in this session may mention; none while they load, and on a server without mentions. Read once
 * per session however many boxes ask, as soon as one mounts with `wanted`.
 */
export function useMentionable({ id, workspace_id }: Pick<RunRecord, 'id' | 'workspace_id'>, wanted = true): { people: Member[] } {
  const supported = useCapability().hasMethod('run.room.mentionable')
  // Every member and access event, and every reconnect, replaces this object with a fresh read of the member list.
  const members = useStore((s) => s.members)
  useEffect(() => {
    if (wanted && supported) read(workspace_id, id, members)
  }, [wanted, supported, workspace_id, id, members])
  const ids = useKeptAnswers((all) => (all[keyOf(id)] as Kept | undefined)?.ids ?? none)
  return useMemo(() => ({ people: ids.flatMap((member) => members[member] ?? []) }), [ids, members])
}
