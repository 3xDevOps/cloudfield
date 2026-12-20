import { useState } from 'react'
import { Check, GitBranch } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { switchToPull } from '@/lib/commands'
import { Notice } from '@/routes/diff/notices'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

/** Shows where a successful pull left the run branch on this machine. */
export function Land({ run }: { run: RunRecord }) {
  const pull = useStore((s) => s.pulls[run.id])
  const cap = useCapability()
  const [switching, setSwitching] = useState(false)

  if (!pull) return null

  const switchBranch = async () => {
    setSwitching(true)
    await switchToPull(run.id, pull)
    setSwitching(false)
  }

  return (
    <Notice
      tone="neutral"
      role="region"
      aria-label="Pulled branch"
      icon={<GitBranch />}
      actions={pull.current ? (
        <span className="inline-flex items-center gap-1 text-ui-sm text-muted">
          <Check className="size-3.5 text-state-done" aria-hidden />
          You're on it
        </span>
      ) : (
        cap.hasLocal('pull.switch') && (
          <Button size="sm" variant="secondary" busy={switching} onClick={() => void switchBranch()}>
            Switch to it
          </Button>
        )
      )}
    >
      Branch <code className="font-code break-all">{pull.branch}</code> is on your machine
    </Notice>
  )
}
