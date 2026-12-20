/** The error a session's VM reported for its failed snapshot: the session's own words, as plain text. */
export function SessionReported({ text }: { text?: string }) {
  if (!text) return null
  return (
    <p data-slot="session-reported" className="min-w-0 break-words text-muted">
      Reported by the session: <span className="font-mono">{text}</span>
    </p>
  )
}
