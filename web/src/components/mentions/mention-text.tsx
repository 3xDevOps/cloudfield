import { Fragment, type ReactNode } from 'react'
import { memberInk, resolveMember } from '@/lib/member-name'
import type { RoomMention } from '@/lib/types'
import { useStore } from '@/store'

function Mention({ memberID, name }: { memberID: string; name: string }) {
  const member = useStore((s) => resolveMember(s, memberID).member)
  const you = useStore((s) => member !== undefined && s.info?.member.id === member.id)
  return (
    <span
      data-slot="mention"
      data-you={you || undefined}
      title={member && member.display_name !== name ? member.display_name : undefined}
      style={{ color: memberInk(member) }}
      className="rounded-chip bg-[color-mix(in_srgb,currentColor_var(--tone-soft),var(--mention-ground,transparent))] box-decoration-clone px-0.5 font-medium"
    >
      @{name}
    </span>
  )
}

/** A message's text with each mention drawn as `@name`, inline, so what clamps or truncates it keeps working. A range that does not fit the text stays plain text. */
export function MentionText({ body, mentions }: { body: string; mentions: RoomMention[] | undefined }) {
  const parts: ReactNode[] = []
  let at = 0
  for (const { member_id, start, length } of mentions ?? []) {
    if (!(start >= at && length > 0 && start + length <= body.length)) continue
    parts.push(
      <Fragment key={start}>
        {body.slice(at, start)}
        <Mention memberID={member_id} name={body.slice(start, start + length)} />
      </Fragment>,
    )
    at = start + length
  }
  return <>{parts}{body.slice(at)}</>
}
