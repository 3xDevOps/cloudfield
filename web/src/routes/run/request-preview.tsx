import { useEffect, useMemo, useRef, useState } from 'react'
import type * as React from 'react'
import { ExternalLink, FileText, Globe } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CopyButton } from '@/components/ui/copy-button'
import { CodeBlock } from '@/components/ui/code'
import { Markdown } from '@/components/ui/markdown'
import { Clamped } from '@/components/ui/request-card'
import { RequestRow, RequestRows, RequestSection } from '@/components/ui/request-section'
import { DiffLines, patchFile } from '@/components/ui/session-blocks'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { Counts } from '@/routes/diff/patch-view'
import type { SessionItem, SessionRequest, SessionToolCall } from '@/lib/session-types'
import { callPaths } from '@/routes/run/request-options'
import { useStore } from '@/store'
import { loadWholeItem } from '@/store/session-stream'

const fileKinds = ['edit', 'delete', 'move', 'read']

function hasSection(call: SessionToolCall): boolean {
  return call.tool_kind === 'execute' || callPaths(call).length > 0
}

export function requestDescription(request: SessionRequest, call: SessionToolCall | undefined): React.ReactNode {
  if (request.kind !== 'permission' || !call) return request.title
  const text = call.content?.find((content) => content.type === 'text')?.text?.trim()
  if (text) {
    return call.tool_kind === 'switch_mode' ? <div className="whitespace-normal"><Clamped className="max-h-[12lh]"><Markdown text={text} /></Clamped></div> : text
  }
  return hasSection(call) ? undefined : call.title
}

/** The file name first, then its folder, so truncation drops the folder. */
function PathLabel({ path, suffix = '' }: { path: string; suffix?: string }) {
  const slash = path.lastIndexOf('/')
  return (
    <span className="font-code text-ui-sm">
      {path.slice(slash + 1)}{suffix}
      {slash > 0 && <span className="ml-1.5 text-muted">{path.slice(0, slash)}</span>}
    </span>
  )
}

function FileRows({ diffs }: { diffs: { path: string; patch: string }[] }) {
  const [open, setOpen] = useState<string>()
  const files = useMemo(() => diffs.map((diff) => patchFile(diff.path, diff.patch)), [diffs])
  return (
    <RequestRows
      rows={diffs.map((diff, index) => {
        const file = files[index]
        return (
          <RequestRow
            key={diff.path}
            open={open === diff.path}
            onOpenChange={(next) => setOpen(next ? diff.path : undefined)}
            meta={file && <Counts additions={file.additions} deletions={file.deletions} />}
            detail={file && <div className="max-h-64 overflow-auto rounded-control border border-seam"><DiffLines file={file} /></div>}
          >
            <PathLabel path={diff.path} />
          </RequestRow>
        )
      })}
    />
  )
}

/** The command to approve in a code well with Copy at its top end. It wraps, so its end is never out of view. */
export function CommandWell({ command }: { command: string }) {
  const block = useRef<HTMLPreElement>(null)
  return (
    <RequestSection name="Command">
      <div className="relative min-w-0">
        <CodeBlock ref={block} className="max-h-40 min-h-9.5 overflow-auto border-0 bg-soft py-2 pr-10 pl-3 leading-5 break-all whitespace-pre-wrap ring-1 ring-seam ring-inset">
          <span aria-hidden className="text-icon-faint select-none">$ </span>{command}
        </CodeBlock>
        <CopyButton text={command} label="Copy command" source={block} className="absolute top-1.75 right-1.75 coarse:-top-0.75 coarse:-right-0.75" />
      </div>
    </RequestSection>
  )
}

function CallSection({ call }: { call: SessionToolCall }) {
  if (call.tool_kind === 'execute') return <CommandWell command={call.title} />
  if (call.diffs?.length) {
    return (
      <RequestSection label="Files" count={call.diffs.length}>
        <FileRows diffs={call.diffs} />
      </RequestSection>
    )
  }
  const locations = call.locations ?? []
  if (locations.length === 0) return null
  return (
    <RequestSection label={fileKinds.includes(call.tool_kind ?? '') ? 'Files' : 'Locations'} count={locations.length}>
      <RequestRows
        rows={locations.map((location, index) => (
          <RequestRow key={index} icon={<FileText />}>
            <PathLabel path={location.path} suffix={location.line ? `:${location.line}` : ''} />
          </RequestRow>
        ))}
      />
    </RequestSection>
  )
}

interface WholeItem {
  loading: boolean
  cut: boolean
  error?: string
}

/** run.acp.item returns a wire-cut item whole, but one the log itself cut comes back still truncated. */
export function useWholeItem(sessionID: string, item: SessionItem | undefined): WholeItem {
  const [read, setRead] = useState<{ seq: number; error?: string }>()
  const truncated = Boolean(item?.truncated)
  const seq = item?.seq
  useEffect(() => {
    if (!truncated || seq === undefined) return
    loadWholeItem(useStore, api, sessionID, seq).then(() => setRead({ seq }), (err) => setRead({ seq, error: message(err) }))
  }, [truncated, sessionID, seq])
  const settled = truncated && read?.seq === seq
  return { loading: truncated && !settled, cut: settled && !read?.error, error: settled ? read?.error : undefined }
}

export function PermissionSections({ call, whole }: { call: SessionToolCall | undefined; whole: WholeItem }) {
  return (
    <>
      {whole.loading && <p className="px-3.5 pb-3.5 text-ui-sm text-muted">Loading the full change…</p>}
      {whole.error && <p role="alert" className="px-3.5 pb-3.5 text-ui-sm break-words text-state-failed">The full change could not be read: {whole.error}</p>}
      {whole.cut && <p className="px-3.5 pb-3.5 text-ui-sm text-muted">This call is longer than the conversation log keeps, so the preview may be incomplete.</p>}
      {call && !whole.loading && <CallSection call={call} />}
    </>
  )
}

export function LinkSection({ url }: { url: string }) {
  const link = useRef<HTMLAnchorElement>(null)
  return (
    <RequestSection>
      <div className="flex min-w-0 items-center gap-2">
        <Globe aria-hidden className="size-3.5 shrink-0 text-icon-faint" />
        <a ref={link} href={url} target="_blank" rel="noreferrer" className="min-w-0 flex-1 truncate font-code text-ui-sm text-accent hover:underline">
          {url}
        </a>
        <CopyButton text={url} label="Copy link" source={link} />
        <Button variant="secondary" size="sm" onClick={() => window.open(url, '_blank', 'noreferrer')}><ExternalLink />Open</Button>
      </div>
    </RequestSection>
  )
}
