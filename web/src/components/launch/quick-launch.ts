import { toast } from 'sonner'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import type { LaunchDefaultsResult, LaunchMode } from '@/lib/types'
import { useStore } from '@/store'
import { capability } from '@/lib/capability'
import { type LaunchDefaultsRead, rememberedChoice, useLaunchDefaultsRead } from '@/store/launch-defaults'

export interface LastLaunch {
  harness: string
  mode: LaunchMode
  model?: string
}

/** The agent, mode and model the next launch preselects: the saved choices, else this browser's newest. */
export function useLastLaunch(): { last: LastLaunch | null; saved: LaunchDefaultsRead } {
  const saved = useLaunchDefaultsRead()
  const local = useStore((s) => s.launchDefaults)
  const harness = saved.result
    ? saved.result.defaults.agent
    : Object.entries(local).sort(([, a], [, b]) => b.at - a.at)[0]?.[0]
  if (!harness) return { last: null, saved }
  const { mode, model } = rememberedChoice(harness, saved.result)
  // Only the panel knows which mode an agent supports, so a launch that saved none is not offered one-click.
  return { last: mode ? { harness, mode, ...(model ? { model } : {}) } : null, saved }
}

/** Whether the saved choices name `last` in a way a launch would refuse; the panel shows why. */
export function savedRefused(last: LastLaunch, saved: LaunchDefaultsResult | null): boolean {
  return (saved?.invalid ?? []).some((issue) => issue.field === 'agent' || issue.field === `agents.${last.harness}` || issue.field.startsWith(`agents.${last.harness}.`))
}

/** Starts a run on `last` with no task, with subsessions allowed whatever the member setting says. */
export async function quickLaunch(last: LastLaunch, saved: LaunchDefaultsResult | null): Promise<void> {
  const { activeWorkspace, capabilities, upsertRun, navigate } = useStore.getState()
  try {
    const run = await api.runLaunch({
      workspace_id: activeWorkspace,
      harness: last.harness,
      mode: last.mode,
      ...(last.model ? { model: last.model } : {}),
      ...(saved?.defaults.permission ? { permission: saved.defaults.permission } : {}),
      ...(capability(capabilities).hasMethod('run.children.allow') ? { children: 'on' as const } : {}),
    })
    upsertRun(run)
    navigate('run', { runId: run.id })
    toast.success('Session launched')
  } catch (err) {
    toast.error(`Launch failed: ${message(err)}`)
  }
}
