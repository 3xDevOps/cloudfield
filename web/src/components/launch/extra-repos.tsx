import { Plus, X } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { stationFold } from '@/components/launch/station-fold'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { CountBadge } from '@/components/ui/count-badge'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import type { Workspace } from '@/lib/types'
import { cn, pill } from '@/lib/utils'

export function ExtraRepos({
  options,
  value,
  onChange,
  disabled,
}: {
  options: Workspace[]
  value: string[]
  onChange: (ids: string[]) => void
  disabled?: boolean
}) {
  const chosen = options.filter((workspace) => value.includes(workspace.id))
  const toggle = (id: string, on: boolean) => onChange(on ? [...value, id] : value.filter((item) => item !== id))
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button type="button" variant="ghost" aria-label="Add repos" className={cn(pill, 'font-normal')} hint={chosen.map((item) => item.name).join(' / ') || undefined} fold={stationFold.repos} disabled={disabled}>
          <Plus aria-hidden />
          Add repos
          {chosen.length > 0 && <CountBadge>{chosen.length}</CountBadge>}
        </Button>
      </PopoverTrigger>
      <PopoverContent className="flex max-h-72 flex-col gap-0.5 p-1" aria-label="Add repos">
        {options.map((workspace) => (
          <label key={workspace.id} className="flex cursor-pointer items-center gap-2 rounded-control px-2 py-1.5 hover:bg-chrome coarse:min-h-11">
            <Checkbox checked={value.includes(workspace.id)} onCheckedChange={(on) => toggle(workspace.id, on === true)} />
            <span className="min-w-0 flex-1 truncate">{workspace.name}</span>
            <span className="font-code text-ui-sm text-muted">{workspace.base_branch}</span>
          </label>
        ))}

        {chosen.map((workspace) => (
          <Badge key={workspace.id}>
            {workspace.name}
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              label={`Remove ${workspace.name}`}
              disabled={disabled}
              className="-mr-1 size-4"
              onClick={() => toggle(workspace.id, false)}
            >
              <X />
            </Button>
          </Badge>
        ))}

        {chosen.length > 0 && (
          <p className="text-ui-sm text-muted">
            {'Each is checked out at /repos/<name>, on its own session branch.'}
          </p>
        )}
      </PopoverContent>
    </Popover>
  )
}
