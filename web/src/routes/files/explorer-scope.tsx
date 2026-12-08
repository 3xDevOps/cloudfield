import { useState } from 'react'
import { Check, FolderGit2, GitBranch, User } from '@/components/icons'
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import { Popover, PopoverContent, PopoverFieldTrigger } from '@/components/ui/popover'
import type { FileSource } from '@/routes/files/sources'

/** One place the Files page can browse: the member's home, a base branch or a live session. */
export interface Scope {
  id: string
  source: FileSource
  label: string
  detail: string
  /** The workspace it belongs to; empty for My files. */
  group: string
}

export const scopeID = (source: FileSource) => (source.kind === 'home' ? 'home' : source.runID ? `run:${source.runID}` : `base:${source.workspaceID}`)

function ScopeIcon({ scope }: { scope: Scope }) {
  return scope.source.kind === 'home' ? <User aria-hidden /> : scope.id.startsWith('run:') ? <FolderGit2 aria-hidden /> : <GitBranch aria-hidden />
}

/** A searchable list of every scope, grouped by workspace, My files first. */
export function ScopePicker({ scopes, value, onChange }: { scopes: Scope[]; value: Scope; onChange: (id: string) => void }) {
  const [open, setOpen] = useState(false)
  const groups = [...new Set(scopes.map((scope) => scope.group))]
  return (
    <div className="shrink-0 border-b border-seam p-2">
      <Popover modal open={open} onOpenChange={setOpen}>
        <PopoverFieldTrigger aria-label="Location" className="w-full [&_svg]:size-3.5 [&_svg]:shrink-0 [&_svg]:text-muted">
          <span className="flex min-w-0 flex-1 items-center gap-2">
            <ScopeIcon scope={value} />
            <span className="min-w-0 truncate">{value.label}</span>
            {value.source.kind === 'home' && <span className="text-muted">~</span>}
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
                <CommandGroup key={group} value={`group:${group}`} heading={group || undefined}>
                  {scopes
                    .filter((scope) => scope.group === group)
                    .map((scope) => (
                      <CommandItem
                        key={scope.id}
                        value={scope.id}
                        keywords={[scope.label, scope.detail, scope.group]}
                        onSelect={() => {
                          onChange(scope.id)
                          setOpen(false)
                        }}
                      >
                        <ScopeIcon scope={scope} />
                        <span className="flex min-w-0 flex-1 flex-col py-1">
                          <span className="truncate">
                            {scope.label}
                            {scope.source.kind === 'home' && <span className="text-muted"> ~</span>}
                          </span>
                          <span className="truncate text-ui-sm text-muted">{scope.detail}</span>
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
