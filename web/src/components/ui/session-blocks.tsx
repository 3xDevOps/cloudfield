import { useMemo, useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import { FileCode } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { codeWell } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { Highlighted } from '@/components/ui/markdown'
import { StatusMark } from '@/components/ui/status-dot'
import { cn, focusRingInset } from '@/lib/utils'
import { parsePatch, type PatchFile } from '@/routes/diff/parse'
import { PathText } from '@/routes/files/path-link'
import type { PlanEntry } from '@/store/session-steps'

const planFold = 20

export function PlanEntries({ entries, live, fold = true }: { entries: PlanEntry[]; live: boolean; fold?: boolean }) {
  const [open, setOpen] = useState(false)
  const shown = open || !fold ? entries : entries.slice(0, planFold)
  const done = entries.filter((entry) => entry.status === 'completed').length
  return (
    <div data-slot="plan-entries" className="flex flex-col pb-1 text-ui-sm">
      <ol aria-label="To-dos" className="flex flex-col">
        {shown.map((entry, index) => (
          <li key={index} aria-current={entry.status === 'in_progress' ? 'step' : undefined} className="flex min-h-7 items-start gap-2.5">
            <span className="flex h-7 w-3.5 shrink-0 items-center justify-center">
              {entry.status === 'completed' ? <StatusMark tone="done" label="Done" />
                : entry.status === 'in_progress' ? <StatusMark tone="working" still={!live} label="In progress" />
                : <span role="img" aria-label="To do" className="size-3.5" />}
            </span>
            <span className={cn('min-w-0 py-1.5 break-words', entry.status === 'in_progress' ? 'text-text' : 'text-muted')}>
              {entry.content}
            </span>
          </li>
        ))}
      </ol>
      {fold && entries.length > planFold && (
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen(!open)}
          className={cn(focusRingInset, 'self-start rounded-control pl-6 text-accent hover:underline coarse:min-h-11')}
        >
          {open ? 'Show less' : `Show ${entries.length - planFold} more`}
        </button>
      )}
      {entries.length > 0 && done === entries.length && (
        <p className="flex min-h-7 items-center gap-2.5 text-state-done">
          <span className="flex w-3.5 shrink-0 justify-center"><StatusMark tone="done" /></span>
          All {entries.length} {entries.length === 1 ? 'step' : 'steps'} done
        </p>
      )}
    </div>
  )
}

const clipLines = 10

const well = cn(codeWell, 'overflow-hidden')
const wellHead = 'flex h-7.5 min-w-0 items-center gap-2 pr-1 pl-3 text-ui-sm'
const wellBody = 'overflow-auto px-3 pb-2 font-code text-ui-sm leading-5 whitespace-pre text-text'

export function ToolValue({ label, value, failed = false }: { label: string; value: unknown; failed?: boolean }) {
  const [all, setAll] = useState(false)
  const code = useRef<HTMLElement>(null)
  const json = typeof value !== 'string'
  const text = useMemo(() => (json ? JSON.stringify(value, null, 2) : value), [json, value])
  const lines = text.split('\n')
  const clipped = !all && lines.length > clipLines
  const shown = clipped ? lines.slice(0, clipLines).join('\n') : text
  return (
    <figure data-slot="tool-value" className={cn(well, failed && 'bg-state-failed-soft')}>
      <figcaption className={cn(wellHead, 'justify-between text-muted')}>
        {label}
        <CopyButton text={text} label={`Copy the ${label.toLowerCase()}`} source={code} reveal={() => flushSync(() => setAll(true))} />
      </figcaption>
      <pre className={cn(wellBody, 'max-h-80')}>
        <code ref={code}>{json ? <Highlighted code={shown} lang="json" /> : shown}</code>
      </pre>
      {clipped && (
        <Button variant="quiet" className="mb-2 ml-3 text-ui-sm" onClick={() => setAll(true)}>
          Show all {lines.length} lines
        </Button>
      )}
    </figure>
  )
}

const lineClass = {
  add: 'bg-diff-add-bg',
  del: 'bg-diff-del-bg',
  hunk: 'text-muted select-none',
  meta: 'text-muted select-none',
  context: '',
}

const signClass = { add: 'text-diff-add', del: 'text-diff-del', hunk: '', meta: '', context: '' }

const prefix = { add: '+', del: '-', hunk: '', meta: '', context: ' ' }

/** One file's tool-call patch, which arrives without its `diff --git` header. */
export function patchFile(path: string, patch: string) {
  return parsePatch(`diff --git a/${path} b/${path}\n${patch.replace(/\n+$/, '')}`)[0]
}

export function DiffLines({ file }: { file: PatchFile }) {
  return (
    <pre className="overflow-x-auto py-2 font-code text-ui-sm leading-5 text-text">
      {file.lines.map((line, index) => (
        <code key={index} className={cn('block min-w-max px-3 whitespace-pre', lineClass[line.kind])}>
          <span className={cn('inline-block w-4 select-none', signClass[line.kind])}>{prefix[line.kind]}</span>{line.text || <br />}
        </code>
      ))}
    </pre>
  )
}

// A tool call's patch is built from the snippet it replaced, so its line numbers would start at 1: the block shows none.
export function DiffBlock({ path, patch }: { path: string; patch: string }) {
  const file = useMemo(() => patchFile(path, patch), [path, patch])
  if (!file) return null
  return (
    <figure data-slot="diff-block" className={cn(well, 'rounded-panel')}>
      <figcaption className="flex h-9 min-w-0 items-center gap-2 border-b border-seam px-3 text-ui-sm">
        <FileCode aria-hidden className="size-3.5 shrink-0 text-muted" />
        <span className="min-w-0 flex-1 truncate font-code text-text"><PathText>{file.path}</PathText></span>
        <span className="shrink-0 font-code text-diff-add tabular-nums">+{file.additions}</span>
        <span className="shrink-0 font-code text-diff-del tabular-nums">−{file.deletions}</span>
      </figcaption>
      <DiffLines file={file} />
    </figure>
  )
}

const tailLines = 40

/** A command and the tail of its output; the last line, where a run ends, reads in full colour. */
export function OutputTail({ command, output, exitCode }: { command?: string; output?: string; exitCode?: number }) {
  const lines = (output ?? '').replace(/\n$/, '').split('\n')
  const [all, setAll] = useState(false)
  const cut = !all && lines.length > tailLines
  const shown = useRef<HTMLElement>(null)
  const kept = cut ? lines.slice(-tailLines) : lines
  return (
    <figure data-slot="output-tail" className={cn(well, 'rounded-panel')}>
      <figcaption className={cn(wellHead, 'h-auto min-h-7.5 items-start')}>
        <code className="min-w-0 flex-1 py-1.25 font-code leading-5 break-all whitespace-pre-wrap text-text">
          {command && <><span className="text-muted select-none">$ </span><PathText>{command}</PathText></>}
        </code>
        <span className="flex h-7.5 shrink-0 items-center gap-2">
          {exitCode !== undefined && <span className={cn('tabular-nums select-none', exitCode === 0 ? 'text-muted' : 'text-state-failed')}>Exit code {exitCode}</span>}
          {output && <CopyButton text={output} label="Copy the output" source={shown} reveal={() => flushSync(() => setAll(true))} />}
        </span>
      </figcaption>
      {output && (
        <pre className={cn(wellBody, 'max-h-64 text-muted')}>
          {cut && <span className="block select-none">… {lines.length - tailLines} earlier lines</span>}
          <code ref={shown}>
            {kept.length > 1 && <PathText>{`${kept.slice(0, -1).join('\n')}\n`}</PathText>}
            <span className="text-text"><PathText>{kept.at(-1)!}</PathText></span>
          </code>
        </pre>
      )}
    </figure>
  )
}
