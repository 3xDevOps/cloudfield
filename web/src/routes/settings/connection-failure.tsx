import type { ConnectionError } from '@/lib/connection'

export function ConnectionFailure({ error }: { error: ConnectionError }) {
  return <>
    <span>{error.message}</span>
    {(error.code !== undefined || error.diagnostic) && <details className="mt-1 [overflow-wrap:anywhere]">
      <summary className="cursor-pointer">View details</summary>
      {error.code !== undefined && <code>{error.code}</code>}
      {error.diagnostic && <p>{error.diagnostic}</p>}
    </details>}
  </>
}
