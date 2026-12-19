import { CopyableCommand } from '@/components/copyable-command'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'

/**
 * This client is newer than its server. Unlike the update gate nothing is
 * refused, so it floats over the mounted shell: the check can answer while
 * a form is half filled, and the member may carry on. An admin updates the
 * server.
 */
export function ServerTooOldBanner({
  client,
  server,
  onContinue,
}: {
  client: string
  server: string
  onContinue: () => void
}) {
  return (
    <Callout
      tone="needs-you"
      role="status"
      aria-label="This server is older than this app"
      title="This server is older than this app"
      // It floats, so the wash lies over the raised fill and the notice casts the floating drop.
      className="fixed inset-x-3 bottom-[calc(12px+env(safe-area-inset-bottom))] z-40 mx-auto max-w-[720px] bg-[color-mix(in_srgb,var(--state-needs-you)_var(--tone-wash),var(--raised))] shadow-[var(--lit-shadow),var(--overlay-drop)]"
      actions={(
        <Button size="sm" variant="secondary" onClick={onContinue}>
          Continue anyway
        </Button>
      )}
    >
      {client} app / {server} server. Newer screens may fail against it. A server admin updates it with:
      <div className="mt-2">
        <CopyableCommand command="cloudfield server update" wrap />
      </div>
    </Callout>
  )
}
