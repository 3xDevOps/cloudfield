import { LaunchNote } from '@/components/launch/launch-note'
import type { LaunchDefaultIssue } from '@/lib/types'

function issueField(field: string): string {
  if (field === 'agent') return 'Agent'
  const [, name, part] = field.split('.')
  return part ? `${name} ${part}` : name
}

export function SavedIssues({ issues, title }: { issues: LaunchDefaultIssue[]; title: string }) {
  if (!issues.length) return null
  return (
    <LaunchNote tone="warning" title={title}>
      <ul className="flex flex-col gap-0.5">
        {issues.map((issue) => (
          <li key={`${issue.field}:${issue.value}`}>
            {issueField(issue.field)} <code className="font-code">{issue.value}</code>: {issue.reason}
          </li>
        ))}
      </ul>
    </LaunchNote>
  )
}
