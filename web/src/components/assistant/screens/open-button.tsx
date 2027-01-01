import { useContext } from 'react'
import { ScreenCard } from '@/components/assistant/screens/screen-card'
import { AssistantSheet } from '@/components/assistant/suggestion'
import { Button } from '@/components/ui/button'
import type { SessionScreen, SessionScreenTarget } from '@/lib/session-types'
import { useStore } from '@/store'

const pageLabel: Record<string, string> = {
  'needs-you': 'Open Needs you',
  memory: 'Open Memory',
  settings: 'Open Settings',
  insights: 'Open Insights',
  templates: 'Open Automations',
  workspace: 'Open workspace',
}

/** The button's own label when the Assistant gave none. */
export function defaultLabel(target: SessionScreenTarget): string {
  switch (target.kind) {
    case 'session': return 'Open session'
    case 'pr': return 'Open pull request'
    case 'question': return 'Open question'
    case 'page': return pageLabel[target.page ?? ''] ?? 'Open'
  }
}

/** One button the Assistant offered that opens a place in the app; on a phone it closes the Assistant sheet first. */
export function OpenTarget({ screen }: { screen: SessionScreen }) {
  const sheet = useContext(AssistantSheet)
  const target = screen.target
  if (!target) return null
  const open = () => {
    if (sheet) useStore.getState().setAssistantOpen(false)
    if (target.kind === 'pr') {
      if (screen.url) window.open(screen.url, '_blank', 'noopener,noreferrer')
      return
    }
    const { navigate } = useStore.getState()
    switch (target.kind) {
      case 'session':
        navigate('run', { runId: target.run ?? '', ...(target.view && { view: target.view }) })
        break
      case 'question':
        navigate('needs-you', { question: target.question ?? '' })
        break
      case 'page':
        navigate(target.page ?? 'board', target.workspace ? { workspaceId: target.workspace } : {})
        break
    }
  }
  return (
    <ScreenCard kind="open">
      {screen.reason && <p className="break-words text-muted">{screen.reason}</p>}
      <Button variant="secondary" className="h-11 self-start px-3" onClick={open}>{screen.label || defaultLabel(target)}</Button>
    </ScreenCard>
  )
}
