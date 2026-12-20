import { useEffect, useId, useRef, useState } from 'react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { Kbd } from '@/components/ui/kbd'
import { Label } from '@/components/ui/label'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import type { Api } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { message } from '@/lib/format'
import { formatKeys } from '@/lib/keybindings'
import type { MemoryAddParams, MemoryAddResult, MemoryItem } from '@/lib/types'
import { byteLength, kindLabel, noteMaxBytes, writableKinds } from '@/routes/memory/model'
import { kindIcons } from '@/routes/memory/row'
import { useSelf } from '@/store/hooks'

/** A note's text is its title line, then its details. */
function split(body = ''): [string, string] {
  const newline = body.indexOf('\n')
  return newline < 0 ? [body, ''] : [body.slice(0, newline), body.slice(newline + 1)]
}

/**
 * `memory.add` as a member, or with `replaces` the note that supersedes it,
 * in a dialog. A refusal is the server's text, unchanged, and keeps the
 * draft; a refused pin still stores the note, so every failure re-reads the
 * list, and so does an add that finishes after the dialog closed.
 */
export function Composer({ workspaceID, client, replaces, onAdded, onRefresh, onCancel }: {
  workspaceID: string
  client: Api
  replaces?: MemoryItem
  onAdded: (result: MemoryAddResult) => void
  onRefresh: () => void
  onCancel: () => void
}) {
  const [kind, setKind] = useState<MemoryAddParams['kind']>(replaces && replaces.kind !== 'outcome' ? replaces.kind : 'decision')
  const [title, setTitle] = useState(() => split(replaces?.body)[0])
  const [details, setDetails] = useState(() => split(replaces?.body)[1])
  const [files, setFiles] = useState(replaces?.files?.join('\n') ?? '')
  const [onlyMe, setOnlyMe] = useState(replaces?.scope === 'member')
  const [pin, setPin] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const open = useRef(true)
  const titleRef = useRef<HTMLInputElement>(null)
  const id = useId()
  const text = details.trim() ? `${title}\n${details}` : title
  // The server moves a replaced note's pin, in its own scope, to the replacement.
  const pinMoves = Boolean(replaces?.pinned_at)
  const self = useSelf()
  const mobile = useIsMobile()
  const scopeLabel = pinMoves && replaces?.scope === 'member' && replaces.pinned_by !== self.id
    ? `Only for ${replaces.pinned_by_name || 'its member'}'s sessions' briefs`
    : "Only for my sessions' briefs"

  useEffect(() => {
    open.current = true
    return () => {
      open.current = false
    }
  }, [])

  const add = async () => {
    if (busy || !title.trim()) return
    setBusy(true)
    setError('')
    const cited = files.split('\n').map((file) => file.trim()).filter(Boolean)
    try {
      const result = await client.memoryAdd({
        workspace_id: workspaceID,
        kind,
        text,
        ...(cited.length ? { files: cited } : {}),
        ...(replaces ? { supersedes: replaces.id } : {}),
        ...(onlyMe ? { scope: 'member' as const } : {}),
        ...(pin ? { pin } : {}),
      })
      const added = result.item.id
      for (const warning of result.warnings ?? []) {
        toast.warning(warning.includes(added) ? warning : `${added}: ${warning}`)
      }
      if (open.current) onAdded(result)
      else onRefresh()
    } catch (err) {
      if (open.current) setError(message(err))
      onRefresh()
    } finally {
      if (open.current) setBusy(false)
    }
  }

  const name = replaces ? 'Replace note' : 'New note'
  return (
    <Dialog open onOpenChange={(next) => !next && onCancel()}>
      <DialogContent
        size="lg"
        {...(replaces ? {} : { 'aria-describedby': undefined })}
        onInteractOutside={(event) => event.preventDefault()}
        onOpenAutoFocus={(event) => {
          event.preventDefault()
          titleRef.current?.focus()
        }}
        onKeyDown={(event) => {
          if (event.key !== 'Enter' || !(event.metaKey || event.ctrlKey)) return
          event.preventDefault()
          void add()
        }}
      >
        <DialogHeader>
          <DialogTitle>{name}</DialogTitle>
          {replaces && (
            <DialogDescription className="break-words">
              The old note stays in history as Superseded.
            </DialogDescription>
          )}
        </DialogHeader>
        <div className="flex min-w-0 flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <span id={`${id}-kind`} className="text-ui font-medium text-text">Kind</span>
            {/* Four kinds do not fit one segmented track at phone width. */}
            {mobile ? (
              <Select value={kind} onValueChange={(value) => setKind(value as MemoryAddParams['kind'])}>
                <SelectTrigger aria-labelledby={`${id}-kind`}><SelectValue /></SelectTrigger>
                <SelectContent>
                  {writableKinds.map((k) => <SelectItem key={k} value={k}>{kindLabel[k]}</SelectItem>)}
                </SelectContent>
              </Select>
            ) : (
              <RadioPills aria-labelledby={`${id}-kind`} value={kind} onValueChange={(value) => setKind(value as MemoryAddParams['kind'])}>
                {writableKinds.map((k) => {
                  const Icon = kindIcons[k]
                  return <RadioPillsItem key={k} value={k}><Icon aria-hidden />{kindLabel[k]}</RadioPillsItem>
                })}
              </RadioPills>
            )}
          </div>
          <FormField label="Title" help="Sessions see the title first; a pin puts it in every brief.">
            <Input ref={titleRef} value={title} placeholder="Money is integer cents everywhere" onChange={(e) => setTitle(e.target.value.replace(/\n/g, ' '))} />
          </FormField>
          <FormField label="Details">
            <Textarea rows={3} className="max-h-[40dvh] min-h-18" value={details} placeholder="Why, and what to do instead" onChange={(e) => setDetails(e.target.value)} />
          </FormField>
          <Collapsible defaultOpen={Boolean(replaces?.files?.length)}>
            <CollapsibleTrigger className="-ml-1 w-auto pr-1.5 text-ui-sm text-muted hover:text-text">Files</CollapsibleTrigger>
            <CollapsibleContent>
              <Textarea
                aria-label="Files"
                aria-describedby={`${id}-files`}
                rows={2}
                className="mt-1.5 font-code text-ui-sm"
                value={files}
                onChange={(e) => setFiles(e.target.value)}
              />
              <p id={`${id}-files`} className="mt-1.5 text-ui-sm text-muted">Repository paths the note cites, one per line: at most 20, each at most 512 bytes.</p>
            </CollapsibleContent>
          </Collapsible>
          <div className="flex flex-col gap-2">
            <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
              <div className="flex items-center gap-2">
                <Checkbox id={`${id}-only-me`} checked={onlyMe} disabled={pinMoves} onCheckedChange={(checked) => setOnlyMe(checked === true)} />
                <Label htmlFor={`${id}-only-me`} className="font-normal">{scopeLabel}</Label>
              </div>
              {!pinMoves && (
                <div className="flex items-center gap-2">
                  <Checkbox id={`${id}-pin`} checked={pin} onCheckedChange={(checked) => setPin(checked === true)} />
                  <Label htmlFor={`${id}-pin`} className="font-normal">Pin</Label>
                </div>
              )}
            </div>
            <p className="text-ui-sm text-muted">{pinMoves
              ? 'The pin moves to the replacement, at the note\'s scope.'
              : pin
                ? onlyMe
                  ? 'Your new sessions get its title in the brief. Everyone in the workspace can still read it.'
                  : 'Every new session in this workspace gets its title in the brief.'
                : onlyMe
                  ? 'A pin on it enters only your own sessions\' briefs. Everyone in the workspace can still read it.'
                  : 'Every session in this workspace can search it.'}</p>
          </div>
          {error && <Callout tone="failed" role="alert">{error}</Callout>}
        </div>
        <DialogFooter>
          <span className="mr-auto flex items-center gap-1 text-ui-xs text-muted tabular-nums max-md:order-last">
            <span className="mr-2">{`${byteLength(text).toLocaleString()} of ${noteMaxBytes.toLocaleString()} bytes`}</span>
            <span className="flex items-center gap-1 coarse:hidden"><Kbd>{formatKeys('$mod+Enter')}</Kbd>save</span>
          </span>
          <Button variant="secondary" onClick={onCancel}>Cancel</Button>
          <Button busy={busy} disabled={!title.trim()} onClick={() => void add()}>{replaces ? 'Replace note' : 'Add note'}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
