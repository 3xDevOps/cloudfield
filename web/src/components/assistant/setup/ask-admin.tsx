import { useRef } from 'react'
import { Button } from '@/components/ui/button'
import { CopyButton } from '@/components/ui/copy-button'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import type { SetupCap } from '@/lib/assistant-setup'

/** Names who can change a workspace cap, and where, with the request to copy for them. */
export function AskAdmin({ cap }: { cap: SetupCap }) {
  const request = useRef<HTMLParagraphElement>(null)
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button variant="link" size="sm">Ask an admin</Button>
      </PopoverTrigger>
      <PopoverContent aria-label="Ask an admin" className="flex flex-col gap-2 text-ui-sm">
        <p>Who can change this: {cap.admins.join(', ')}. Workspace admins set it on the workspace’s settings page, under Assistants.</p>
        {cap.request && (
          <div className="flex items-center gap-2">
            <p ref={request} className="min-w-0 flex-1 text-muted">{cap.request}</p>
            <CopyButton text={cap.request} label="Copy request" source={request} />
          </div>
        )}
      </PopoverContent>
    </Popover>
  )
}
