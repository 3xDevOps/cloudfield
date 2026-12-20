import { useState } from 'react'
import { Check, FolderGit2, GitBranch, User } from '@/components/icons'
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import { Popover, PopoverContent, PopoverFieldTrigger } from '@/components/ui/popover'
import { RelativeTime } from '@/components/ui/relative-time'
import { StatusMark } from '@/components/ui/status-dot'
import { markOf, stateName, toneOf } from '@/lib/status'
import type { FileSource } from '@/routes/files/sources'
import { useRunPresentation, useRunSince } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

/** One place the Files page can browse: the member's home, a base branch or a live session. */
export interface Scope {
  id: string
  source: FileSource
  label: string
  detail: string
  /** A live session, whose state and age show in place of `detail`, its branch, which becomes the tooltip. */
  run?: RunRecord
  /** The heading it is listed under: Personal for My files, else its workspace. */
  group: string
}

export const scopeID = (source: FileSource) => (source.kind === 'home' ? 'home' : source.runID ? `run:${source.runID}` : `base:${source.workspaceID}`)

function RunState({ run }: { run: RunRecord }) {
  const shown = useRunPresentation(run)
  return (
    <span className="inline-flex min-w-0 items-center gap-1.5">
      <StatusMark tone={toneOf(shown)} mark={markOf(shown)} size={12} />
      {stateName(shown)} <span className="text-icon-faint">/</span> <RelativeTime at={useRunSince(run, shown.state)} compact title={undefined} />
    </span>
  )
}

function ScopeIcon({ scope }: { scope: Scope }) {
  return scope.source.kind === 'home' ? <User aria-hidden /> : scope.id.startsWith('run:') ? <FolderGit2 aria-hidden /> : <GitBranch aria-hidden />
}

/** A searchable list of every scope: My files under Personal, then each workspace's base branch and sessions. It
 * sits in the page's toolbar, after the title. */
export function ScopePicker({ scopes, value, onChange }: { scopes: Scope[]; value: Scope; onChange: (id: string) => void }) {
  const [open, setOpen] = useState(false)
  const groups = [...new Set(scopes.map((scope) => scope.group))]
  return (
    <div className="flex min-w-0 shrink max-md:basis-full">
      <Popover modal open={open} onOpenChange={setOpen}>
        <PopoverFieldTrigger aria-label="Location" className="relative h-7 w-auto max-w-80 min-w-0 coarse:h-9 coarse:after:absolute coarse:after:-inset-y-1 coarse:after:inset-x-0 max-md:w-full max-md:max-w-none [&_svg]:size-3.5 [&_svg]:shrink-0 [&_svg]:text-muted">
          <span className="flex min-w-0 flex-1 items-center gap-2">
            <ScopeIcon scope={value} />
            <span className="min-w-0 truncate">{value.label}</span>
          </span>
        </PopoverFieldTrigger>
        <PopoverContent
          aria-label="Locations"
          className="flex w-[min(max(var(--radix-popover-trigger-width),320px),calc(100vw-16px))] flex-col overflow-hidden p-0"
          onOpenAutoFocus={(event) => {
            const input = (event.target as HTMLElement).querySelector<HTMLInputElement>('[cmdk-input]')
            if (!input) return
            input.focus({ preventScroll: true })
            event.preventDefault()
          }}
        >
          <Command label="Locations" defaultValue={value.id}>
            <CommandInput placeholder="Search branches and sessions…" aria-label="Search locations" />
            <CommandList>
              <CommandEmpty>Nothing matches.</CommandEmpty>
              {groups.map((group) => (
                <CommandGroup key={group} value={`group:${group}`} heading={group}>
                  {scopes
                    .filter((scope) => scope.group === group)
                    .map((scope) => (
                      <CommandItem
                        key={scope.id}
                        value={scope.id}
                        keywords={[scope.label, scope.detail, scope.group]}
                        title={scope.run && scope.detail}
                        onSelect={() => {
                          onChange(scope.id)
                          setOpen(false)
                        }}
                      >
                        <ScopeIcon scope={scope} />
                        <span className="flex min-w-0 flex-1 flex-col py-1">
                          <span className="truncate">{scope.label}</span>
                          <span className="truncate text-ui-sm text-muted">{scope.run ? <RunState run={scope.run} /> : scope.detail}</span>
                        </span>
                        {scope.id === value.id && <Check aria-label="Showing" />}
                      </CommandItem>
                    ))}
                </CommandGroup>
              ))}
            </CommandList>
          </Command>
        </PopoverContent>
      </Popover>
    </div>
  )
}
