import { useRef, useState } from 'react'
import { toast } from 'sonner'
import { Check, ChevronDown, FileDiff, GitBranch, GitCommitHorizontal, History, MessageSquare } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { useGitLog } from '@/components/workflow/git-data'
import { api } from '@/lib/api'
import { clockTime, message } from '@/lib/format'
import { coarsePointer } from '@/lib/hooks'
import { memberName } from '@/lib/member-name'
import { useStore } from '@/store'
import { assistantVia, sentVia } from '@/store/collaboration'
import { anchorName, anchorTree, initialDiff, readAnchors, type Anchor, type Comparison } from '@/store/diff'
import type { RunRecord } from '@/store/runs'

function Sha({ of }: { of: string }) {
  return <span className="font-code">{of.slice(0, 7)}</span>
}

// engineering/design-system/foundations.md#contrast: inside a selected row, secondary text uses text-text.
const row = 'data-[selected=true]:[&_.text-muted]:text-text'
const twoLines = 'flex min-w-0 flex-1 flex-col py-1'
const detail = 'text-ui-sm text-muted tabular-nums'
const note = `px-2 py-1 ${detail}`

/** Chooses what the Changes view diffs against: everything, the session's start, or a message or commit. */
export function CompareMenu({ run, comparison, onSelect }: { run: RunRecord; comparison: Comparison; onSelect: (comparison: Comparison) => void }) {
  const diff = useStore((s) => s.diffs[run.id] ?? initialDiff)
  const { anchors, history, historyError } = diff
  const self = useStore((s) => s.info?.member.id)
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const list = useRef<HTMLDivElement>(null)
  const [height, setHeight] = useState<number>()
  const log = useGitLog(run.id, open).log
  const asked = useRef(0)
  // A recorded patch names its base by tree, a live one by commit.
  const advanced = diff.base && diff.base !== run.base_commit && diff.base !== diff.forkTree
  const startable = Boolean(advanced && diff.forkTree && run.base_commit)
  const selected = comparison.kind === 'since' ? `anchor:${comparison.anchor.seq}` : comparison.kind

  const show = (next: boolean) => {
    setOpen(next)
    setQuery('')
    setHeight(undefined)
  }
  const choose = (next: Comparison | Anchor) => {
    show(false)
    const ask = ++asked.current
    if (!('seq' in next)) return onSelect(next)
    anchorTree(api, run, next).then(
      (tree) => ask === asked.current && onSelect({ kind: 'since', anchor: next, tree }),
      (err: unknown) => toast.error(`Changes since ${anchorName(next)} could not be loaded: ${message(err)}`),
    )
  }

  // Newest first whatever is typed: a match is a row that holds the words, not a ranking.
  const needle = query.trim().toLowerCase()
  const has = (...texts: string[]) => !needle || texts.some((text) => text.toLowerCase().includes(needle))
  const sender = (anchor: Extract<Anchor, { kind: 'message' }>) => {
    if (anchor.actorID !== self) return sentVia(anchor.actorID ? memberName({ members, mergedInto }, anchor.actorID) : 'Someone', anchor.via)
    return anchor.via === assistantVia ? 'Your Assistant' : sentVia('You', anchor.via)
  }
  const rows = anchors
    .map((anchor) => {
      if (anchor.kind === 'message') return { anchor, label: anchor.text, by: sender(anchor) }
      return { anchor, label: log?.commits.find((commit) => commit.sha === anchor.commit)?.subject ?? 'Commit', by: anchor.commit }
    })
    .filter(({ label, by }) => has(label, by))
  const all = has('All changes')
  const start = startable && has('Since the session started')

  return (
    <Popover open={open} onOpenChange={show}>
      <PopoverTrigger asChild>
        <Button
          variant={comparison.kind === 'all' ? 'ghost' : 'secondary'}
          size="header"
          className="min-w-0 shrink font-normal"
          hint={comparison.kind === 'since' && comparison.anchor.kind === 'message' ? comparison.anchor.text.slice(0, 300) : 'Compare against'}
        >
          <History />
          {/* Only the full set folds to the icon: a narrower one must say so. */}
          {comparison.kind === 'all' && <span className="truncate @max-[640px]:sr-only">All changes</span>}
          {comparison.kind === 'start' && <span className="truncate">Since the session started</span>}
          {comparison.kind === 'since' && (
            <span className="truncate tabular-nums">
              <span className="@max-[640px]:sr-only">Since</span>{' '}
              {comparison.anchor.kind === 'commit' ? <Sha of={comparison.anchor.commit} /> : clockTime(comparison.anchor.time)}
            </span>
          )}
          <ChevronDown className="@max-[26rem]:hidden" />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        aria-label="Compare against"
        className="flex w-[min(380px,calc(100vw-16px))] flex-col overflow-hidden p-0"
        onOpenAutoFocus={(event) => {
          event.preventDefault()
          // A focused field on a touch screen raises the keyboard over the list.
          if (window.matchMedia(coarsePointer).matches) return
          ;(event.target as HTMLElement).querySelector<HTMLInputElement>('[cmdk-input]')?.focus({ preventScroll: true })
        }}
      >
        <Command label="Compare against" defaultValue={selected} shouldFilter={false}>
          <CommandInput
            value={query}
            onValueChange={(next) => {
              // The list keeps the height it opened with, so the field does not move under the pointer as rows leave.
              if (!query) setHeight(list.current?.offsetHeight)
              setQuery(next)
            }}
            placeholder="Search messages and commits…"
            aria-label="Search messages and commits"
          />
          <CommandList ref={list} style={{ minHeight: height }}>
            <CommandEmpty>Nothing matches.</CommandEmpty>
            {(all || start) && (
              <CommandGroup value="against">
                {all && (
                  <CommandItem value="all" className={row} onSelect={() => choose({ kind: 'all' })}>
                    <FileDiff aria-hidden />
                    <span className={twoLines}>
                      <span>All changes</span>
                      <span className={detail}>
                        Against {advanced ? 'the merge base' : 'the session start'}
                        {diff.base && <> @ <Sha of={diff.base} /></>}
                      </span>
                    </span>
                    {selected === 'all' && <Check aria-label="Showing" />}
                  </CommandItem>
                )}
                {start && (
                  <CommandItem value="start" className={row} title="Includes upstream work merged since." onSelect={() => choose({ kind: 'start' })}>
                    <GitBranch aria-hidden />
                    <span className={twoLines}>
                      <span>Since the session started</span>
                      <span className={detail}>
                        Against starting commit <Sha of={run.base_commit!} />
                      </span>
                    </span>
                    {selected === 'start' && <Check aria-label="Showing" />}
                  </CommandItem>
                )}
              </CommandGroup>
            )}
            {(rows.length > 0 || !needle || history?.more) && (
              <CommandGroup value="since" heading="Changes since">
                {rows.map(({ anchor, label, by }) => (
                  <CommandItem
                    key={anchor.seq}
                    value={`anchor:${anchor.seq}`}
                    className={row}
                    title={anchor.kind === 'message' ? anchor.text.slice(0, 500) : undefined}
                    onSelect={() => choose(anchor)}
                  >
                    {anchor.kind === 'commit' ? <GitCommitHorizontal aria-label="Commit" /> : <MessageSquare aria-label="Message" />}
                    <span className={twoLines}>
                      <span className="truncate">{label}</span>
                      <span className={`truncate ${detail}`}>
                        {anchor.kind === 'commit' ? <><Sha of={by} /> at</> : <>{by} <span className="text-icon-faint">/</span></>} {clockTime(anchor.time)}
                      </span>
                    </span>
                    {selected === `anchor:${anchor.seq}` && <Check aria-label="Showing" />}
                  </CommandItem>
                ))}
                {historyError && <p className={`${note} text-state-failed`}>Messages and commits could not be loaded: {historyError}</p>}
                {historyError && (
                  <CommandItem value="retry" onSelect={() => void readAnchors(useStore, api, run, history !== undefined)}>
                    Retry
                  </CommandItem>
                )}
                {!historyError && history === undefined && <p className={note}>Loading messages and commits…</p>}
                {!historyError && history && !history.more && anchors.length === 0 && (
                  <p className={note}>Messages sent to this session and commits it makes are listed here.</p>
                )}
                {!historyError && history?.more && (
                  <CommandItem value="older" onSelect={() => void readAnchors(useStore, api, run, true)}>
                    Load older messages and commits
                  </CommandItem>
                )}
              </CommandGroup>
            )}
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  )
}
