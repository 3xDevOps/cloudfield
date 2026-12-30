import { record } from '@/lib/assistant-tools/row'
import type { AssistantConfirmation } from '@/lib/assistant-types'

export const environmentInstallMethod = 'environment.install.v1'

const argument = /^[a-zA-Z0-9][a-zA-Z0-9.+_-]{0,127}$/
const digest = /^[0-9a-f]{64}$/
// Date.parse drops sub-millisecond fractions. The operation expires on a whole second.
const wholeSecond = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.0{1,9})?(?:Z|[+-]\d{2}:\d{2})$/

/** A decision or a generic success alone says nothing about publication. */
function installState({ state, environment_result: result, decided_at }: AssistantConfirmation) {
  if (result !== undefined) {
    if (state === 'succeeded' && result?.status === 'published' && result.failure === undefined) return result.status
    if (state === 'failed' && result?.status === 'failed' && typeof result.failure === 'string' && result.failure) return state
    return
  }
  if (state === 'pending' && decided_at === undefined) return state
  if (state === 'running' || state === 'declined' || state === 'expired' || state === 'withdrawn') return state
}

/** Read the server's environmentOperation. Only its ID goes back with the decision. */
export function environmentInstall(card: AssistantConfirmation) {
  const op = record(card.params)
  const { Draft: draftName, Generation: revision, Package: packageName, Version: version } = op
  if (card.method !== environmentInstallMethod || card.other_member || op.Action !== 'install' || op.ID !== card.id) return
  if (typeof op.Member !== 'string' || !op.Member ||
      ![op.ID, op.Cluster, op.Team, op.Session].every((s) => typeof s === 'string' && s.trim()) ||
      ![op.ControllerRevision, op.MembershipRevision, op.PermissionRevision].every((n) => typeof n === 'number' && Number.isInteger(n) && n > 0) ||
      ![op.Digest, op.ArgumentDigest].every((s) => typeof s === 'string' && digest.test(s))) return
  if (typeof draftName !== 'string' || !draftName || draftName.trim() !== draftName || /[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/u.test(draftName) ||
      typeof revision !== 'number' || !Number.isSafeInteger(revision) || revision < 0 ||
      typeof packageName !== 'string' || !argument.test(packageName) || typeof version !== 'string' || !argument.test(version)) return
  if (typeof op.Expires !== 'number' || !Number.isSafeInteger(op.Expires) ||
      typeof card.expires_at !== 'string' || !wholeSecond.test(card.expires_at) || Date.parse(card.expires_at) !== op.Expires * 1000 ||
      typeof card.created_at !== 'string' || !(Date.parse(card.created_at) < op.Expires * 1000)) return
  const label = `Install ${packageName} version ${version} in your Environment draft ${draftName}, revision ${revision}`
  return { label, draftName, revision, packageName, version, member: op.Member, state: installState(card) }
}
