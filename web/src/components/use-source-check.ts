import { useCallback, useEffect, useState } from 'react'
import { type Api, ApiError, codeUnavailable } from '@/lib/api'
import type { Capability } from '@/lib/capability'
import { message } from '@/lib/format'
import { useCapability, useIsWorkspaceAdmin } from '@/store/hooks'

// Transport failures share the same code as a missing base.
const noBase = 'files.tree: workspace has no repository yet'

type BaseCheck = {
  workspace: string
  branch?: string
  error: string | null
  missing?: boolean
  treeError?: string
  pending?: boolean
}

export function useSourceCheck(client: Api, workspaceID: string | undefined, given?: Capability) {
  const gateway = useCapability()
  const caps = given ?? gateway
  const isAdmin = useIsWorkspaceAdmin(workspaceID)
  const [check, setCheck] = useState<BaseCheck | null>(null)
  const [attempt, setAttempt] = useState(0)
  const retry = useCallback(() => setAttempt((n) => n + 1), [])
  useEffect(() => {
    let live = true
    // Keep the missing-base controls mounted while rechecking.
    setCheck((last) => (last && last.workspace === workspaceID ? { ...last, pending: true } : null))
    if (!workspaceID) return
    void (async () => {
      let tree = false
      try {
        if (caps.hasMethod('workspace.mirror.status')) {
          const source = await client.workspaceMirrorStatus(workspaceID)
          if (!live) return
          if (source.enabled) {
            // files.tree reads the original local base, not the mirror's branch.
            const ready = source.status === 'ready' && source.accepted_commit
            const error = ready ? null : source.last_error || `Source is ${source.status ?? 'pending'}. ${isAdmin ? 'Finish setup' : 'Ask a workspace admin to finish setup'} in Workspace settings → Repository before launching.`
            setCheck({ workspace: workspaceID, branch: source.branch, error })
            return
          }
        }
        if (caps.hasMethod('files.tree')) {
          tree = true
          await client.filesTree({ workspace_id: workspaceID, path: '' })
        }
        if (live) setCheck({ workspace: workspaceID, error: null })
      } catch (cause) {
        if (!live) return
        const error = message(cause)
        const missing = tree && cause instanceof ApiError && cause.code === codeUnavailable && cause.message === noBase
        setCheck({ workspace: workspaceID, error, missing, treeError: tree && !missing ? error : undefined })
      }
    })()
    return () => { live = false }
  }, [client, caps, isAdmin, workspaceID, attempt])
  const current = check?.workspace === workspaceID ? check : null
  const settled = current?.pending ? null : current
  return {
    checked: settled !== null, checking: !!current?.pending, retry, last: current,
    branch: current?.branch, missing: current?.missing ?? false,
    error: settled?.error ?? null, treeError: settled?.treeError,
  }
}
