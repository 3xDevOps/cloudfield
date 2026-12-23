import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import { ArrowUp } from '@/components/icons'
import { MentionTint } from '@/components/mentions/mention-tint'
import { PeopleList } from '@/components/mentions/people-list'
import { useMentionMenu } from '@/components/mentions/use-mention-menu'
import { useMentionable } from '@/components/mentions/use-mentionable'
import { Button } from '@/components/ui/button'
import { Popover, PopoverAnchor, PopoverContent } from '@/components/ui/popover'
import { Textarea } from '@/components/ui/textarea'
import { addMention, completeAtEnd, completeTyped, moveMentions, peopleAt, sentMessage, type DraftMention } from '@/lib/mentions'
import type { Member } from '@/lib/types'
import type { RunRoom } from '@/routes/run/room'
import { useStore } from '@/store'
import type { NoteDraft } from '@/store/collaboration'
import type { RunRecord } from '@/store/runs'

const empty: NoteDraft = { body: '', mentions: [] }

export function NoteComposer({ run, room, focus, onFocused }: { run: RunRecord; room: RunRoom; focus: boolean; onFocused: () => void }) {
  const { body, mentions } = useStore((s) => s.noteDrafts[run.id] ?? empty)
  const { people } = useMentionable(run)
  const form = useRef<HTMLFormElement>(null)
  const input = useRef<HTMLTextAreaElement>(null)
  const listID = useId()
  /** Where the caret is while the box has focus. */
  const [caret, setCaret] = useState<number>()
  /** The "@" whose list Escape closed. */
  const [closed, setClosed] = useState<number>()
  /** The box as the input method's composition under way found it: its text is one edit, made when it ends. */
  const composed = useRef<NoteDraft & { dismissed: boolean }>(undefined)
  const typed = caret === undefined ? null : peopleAt(body, caret, people, mentions)
  if (closed !== undefined && body[closed] !== '@') setClosed(undefined)
  const dismissed = typed !== null && typed.start === closed
  const listed = typed && !dismissed ? typed.people : []
  const open = listed.length > 0

  const write = (next: { body: string; mentions: DraftMention[]; caret: number }) => {
    // A key can arrive before the next frame: the caret goes to its place as soon as React writes the text.
    flushSync(() => {
      useStore.getState().setNoteDraft(run.id, next.body, next.mentions)
      setCaret(next.caret)
    })
    input.current?.setSelectionRange(next.caret, next.caret)
  }
  const pick = (person: Member) => write(addMention(body, typed!.start, caret!, person.id, person.display_name, mentions))
  /** Whether the words also begin the name of a teammate who cannot open this session, and so may be meant. */
  const taken = (words: string) => {
    const { members, info } = useStore.getState()
    return Object.values(members).some((member) => member.id !== info?.member.id && !people.includes(member) && `${member.display_name} `.toLowerCase().startsWith(`${words} `.toLowerCase()))
  }
  const change = ({ value, selectionStart: at }: HTMLTextAreaElement, composing: boolean) => {
    if (!composing) {
      const from = composed.current ?? { body, mentions, dismissed }
      composed.current = undefined
      const complete = !from.dismissed && completeTyped(from.body, value, at, people, from.mentions, taken)
      if (complete) return write(complete)
    }
    const shift = value.length - body.length
    if (closed !== undefined && at - shift <= closed) setClosed(closed + shift)
    useStore.getState().setNoteDraft(run.id, value, moveMentions(body, value, mentions, at))
    setCaret(at)
  }
  const close = () => setClosed(typed?.start)
  const menu = useMentionMenu({ id: listID, query: typed?.query, rows: listed.map((person) => person.id), onPick: (index) => pick(listed[index]!), onClose: close })

  // Text that wraps grows the box, and a note just added pushes it down: it stays in sight while it is typed in.
  useLayoutEffect(() => {
    if (caret !== undefined) form.current!.scrollIntoView({ block: 'nearest' })
  }, [body])
  useEffect(() => {
    if (!focus) return
    // A frame later: the Details dialog focuses itself as it opens, after this effect.
    const frame = requestAnimationFrame(() => {
      // A textarea that mounts with a draft starts its caret before the text.
      const end = input.current?.value.length ?? 0
      input.current?.focus()
      input.current?.setSelectionRange(end, end)
      onFocused()
    })
    return () => cancelAnimationFrame(frame)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [focus])
  return (
    <form
      ref={form}
      className="flex scroll-my-3 items-end gap-2"
      onSubmit={(event) => {
        event.preventDefault()
        const last = peopleAt(body, body.length, people, mentions)
        const ended = last?.start !== closed && completeAtEnd(body, people, mentions, taken)
        // The box is emptied of the note that is sent, so it holds that one first.
        if (ended) useStore.getState().setNoteDraft(run.id, ended.body, ended.mentions)
        const sent = ended ? sentMessage(ended.body, ended.mentions) : sentMessage(body, mentions)
        if (sent.body) void room.note(sent.body, sent.mentions)
      }}
    >
      <Popover open={open} onOpenChange={(next) => !next && close()}>
        <PopoverAnchor className="relative flex min-w-0 flex-1">
          <Textarea
            ref={input}
            rows={1}
            aria-label="Add a note"
            placeholder={people.length > 0 ? 'Add a note, @ to mention someone' : 'Add a note'}
            enterKeyHint="send"
            role={people.length > 0 ? 'combobox' : undefined}
            aria-autocomplete={people.length > 0 ? 'list' : undefined}
            aria-expanded={people.length > 0 ? open : undefined}
            aria-controls={open ? listID : undefined}
            aria-activedescendant={menu.combobox.active}
            className="min-h-8 py-1.25 coarse:py-2.5 placeholder:overflow-hidden placeholder:text-ellipsis placeholder:whitespace-nowrap"
            value={body}
            onFocus={(event) => setCaret(event.target.selectionStart)}
            onBlur={() => setCaret(undefined)}
            onSelect={(event) => setCaret(event.currentTarget.selectionStart)}
            onChange={(event) => change(event.target, (event.nativeEvent as InputEvent).isComposing)}
            onCompositionStart={() => {
              composed.current = { body, mentions, dismissed }
            }}
            onCompositionEnd={(event) => change(event.currentTarget, false)}
            onKeyDown={(event) => {
              // Safari ends a composition before the Enter that accepted it arrives, marked only by the code 229.
              if (menu.onKeyDown(event) || event.key !== 'Enter' || event.shiftKey || event.nativeEvent.isComposing || event.keyCode === 229) return
              event.preventDefault()
              if (!open) event.currentTarget.form!.requestSubmit()
            }}
          />
          <MentionTint textarea={input} body={body} mentions={mentions} />
        </PopoverAnchor>
        <PopoverContent
          side="top"
          role="presentation"
          className="flex max-h-[min(16rem,var(--radix-popover-content-available-height))] w-[min(max(var(--radix-popover-trigger-width),16rem),calc(100vw-16px))] flex-col overflow-hidden p-1"
          onOpenAutoFocus={(event) => event.preventDefault()}
          // The box keeps focus, and losing it closes the list.
          onInteractOutside={(event) => event.preventDefault()}
        >
          <PeopleList id={listID} people={listed} active={menu.active} onPick={pick} />
        </PopoverContent>
      </Popover>
      <Button type="submit" size="icon" variant="primary" label="Add note" className="mb-0.5 coarse:mb-0" disabled={!body.trim()}>
        <ArrowUp />
      </Button>
    </form>
  )
}
