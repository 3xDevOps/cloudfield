import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { RefreshCw } from '@/components/icons'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FailureCallout } from '@/components/ui/failure-callout'
import { Input } from '@/components/ui/input'
import { ChoiceCard, RadioGroup } from '@/components/ui/radio'
import { api, type Api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { memberColor } from '@/lib/member-name'
import type { Member } from '@/lib/types'
import { cn, focusRing } from '@/lib/utils'
import { reopen, useFailure, useReopenHost } from '@/components/failure'
import { roleLabel } from '@/routes/members/roster'
import { SignInsSection } from '@/routes/members/sign-ins'
import { GitIdentityForm } from '@/routes/onboarding/git-identity'
import { useStore } from '@/store'
import { nextMemberOrder, type MemberPatch } from '@/store/members'
import { useCapability } from '@/store/hooks'
import { optimistic } from '@/store/optimistic'

// Sent to member.color as data; drawing a member colour inline is the sanctioned exception.
const presetColors = ['#e6194b', '#3cb44b', '#f58231', '#911eb4', '#46f0f0', '#4363d8']
// A chosen colour shows on both themes; each of these holds 3:1 on every surface of both.
const suggestedColors = ['#f00d45', '#cc5317', '#3e8a07', '#078872', '#0a80bb', '#9551f6']

export function ProfileDialog({ open, onOpenChange, client = api }: { open: boolean; onOpenChange: (open: boolean) => void; client?: Api }) {
  const self = useStore((s) => s.info?.member)
  const member = useStore((s) => (s.info ? s.members[s.info.member.id] : undefined)) ?? self
  const pictures = useStore((s) => !!s.info?.features?.includes('member-pictures'))
  const automatic = useStore((s) => !!s.info?.features?.includes('automatic-color'))
  const caps = useCapability()
  const identity = useStore((s) => s.identityKey)
  const [reopened, setReopened] = useState<{ draft: NameDraft; n: number }>()
  useReopenHost<NameDraft>('profile', (draft) => {
    setReopened((last) => ({ draft, n: (last?.n ?? 0) + 1 }))
    onOpenChange(true)
  })
  const [signIns, setSignIns] = useState(false)
  useReopenHost('sign-ins', () => {
    setSignIns(true)
    onOpenChange(true)
  })
  if (!self || !member) return null
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) {
          setReopened(undefined)
          setSignIns(false)
        }
        onOpenChange(next)
      }}
    >
      <DialogContent
        size="lg"
        onOpenAutoFocus={(event) => {
          // The display name field comes first; focusing it would raise a phone's keyboard on open.
          event.preventDefault()
          ;(event.currentTarget as HTMLElement).focus()
        }}
      >
        <DialogHeader>
          <DialogTitle>Profile</DialogTitle>
          <DialogDescription className="flex items-center gap-2">
            <Avatar name={self.display_name} member={member} size="header" />
            <span className="text-text">{self.display_name}</span>
            <span className="text-icon-faint">/</span>
            <span>{roleLabel[self.role]}</span>
          </DialogDescription>
        </DialogHeader>
        <div className="flex min-w-0 flex-col gap-6">
          {caps.hasMethod('member.rename') && <DisplayNameForm key={reopened?.n} client={client} self={self.id} current={self.display_name} reopened={reopened?.draft} />}
          {pictures && <PictureSection client={client} self={self.id} member={member} name={self.display_name} />}
          {caps.hasMethod('member.color') && (automatic
            ? <ColorChoice client={client} self={self.id} member={member} name={self.display_name} />
            : <ColorPicker client={client} self={self.id} current={member.color} />)}
          {caps.hasMethod('member.git') && (
            <section aria-label="Git identity" className="flex min-w-0 flex-col gap-2">
              <h3 className="text-title">Git identity</h3>
              <GitIdentityForm client={client} caps={caps} />
            </section>
          )}
          {caps.hasMethod('member.identity.list') && <SignInsSection key={identity} client={client} self={self} focus={signIns} />}
        </div>
      </DialogContent>
    </Dialog>
  )
}

interface NameDraft {
  name: string
  error: string
}

function DisplayNameForm({ client, self, current, reopened }: { client: Api; self: string; current: string; reopened?: NameDraft }) {
  const { patchMember, revertMember, confirmMember } = useStore.getState()
  const [name, setName] = useState(reopened?.name ?? current)
  const [reopenedError, setReopenedError] = useState(reopened?.error)
  const { failures, run } = useFailure()
  const save = () => {
    const typed = name
    let patch: MemberPatch | undefined
    const order = nextMemberOrder()
    setReopenedError(undefined)
    void run((answered) => optimistic({
      apply: () => {
        patch = patchMember(self, { display_name: typed.trim() }, order)
      },
      send: () => client.memberRename(typed),
      confirm: (member) => {
        answered()
        if (confirmMember(self, { display_name: member.display_name }, patch)) setName((value) => (value === typed ? member.display_name : value))
      },
      revert: () => revertMember(self, patch),
    }), {
      onDone: () => toast.success('Display name saved'),
      key: 'rename',
      reopen: (error) => reopen<NameDraft>('profile', { name: typed, error }),
    })
  }
  return (
    <form
      aria-label="Display name"
      className="flex min-w-0 flex-col gap-2"
      onSubmit={(e) => {
        e.preventDefault()
        save()
      }}
    >
      <h3 className="text-title">Display name</h3>
      <p className="text-ui-sm text-muted">Shown to teammates on your avatar, sessions and messages.</p>
      <div className="flex min-w-0 items-center gap-2">
        <Input
          aria-label="Display name"
          className="min-w-0 flex-1"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
        <Button type="submit" size="sm" variant="secondary" disabled={!name.trim() || name.trim() === current}>
          Save
        </Button>
      </div>
      {reopenedError && <FailureCallout error={reopenedError} />}
      {failures.map((failure) => <FailureCallout key={failure.id} error={failure.error} onRetry={failure.retry} />)}
    </form>
  )
}

function ColorPicker({ client, self, current }: { client: Api; self: string; current: string }) {
  const { patchMember, revertMember, confirmMember } = useStore.getState()
  const { failures, run } = useFailure()
  const recolor = (color: string) => {
    const order = nextMemberOrder()
    let patch: MemberPatch | undefined
    void run((answered) => optimistic({
      apply: () => {
        patch = patchMember(self, { color }, order)
      },
      send: () => client.memberColor(color),
      confirm: (member) => {
        answered()
        confirmMember(self, { color: member.color }, patch)
      },
      revert: () => revertMember(self, patch),
    }), { key: 'colour' })
  }
  return (
    <section aria-label="Your colour" className="flex min-w-0 flex-col gap-2">
      <h3 className="text-title">Colour</h3>
      <p className="text-ui-sm text-muted">Rings your avatar wherever your presence and sessions appear.</p>
      <div className="flex flex-wrap items-center gap-1">
        {presetColors.map((color) => (
          <Button key={color} variant="ghost" size="icon" label={`Set colour ${color}`} aria-pressed={current === color} onClick={() => recolor(color)}>
            <span
              className={cn('size-4 rounded-full', current === color && 'ring-2 ring-text ring-offset-2 ring-offset-raised')}
              style={{ backgroundColor: color }}
            />
          </Button>
        ))}
      </div>
      {failures.map((failure) => <FailureCallout key={failure.id} error={failure.error} onRetry={failure.retry} />)}
    </section>
  )
}

function PictureSection({ client, self, member, name }: { client: Api; self: string; member: Member; name: string }) {
  const [refresh, setRefresh] = useState<{ busy: boolean; error?: string }>({ busy: false })
  const ask = async () => {
    setRefresh({ busy: true })
    try {
      const answer = await client.memberPictureRefresh()
      useStore.getState().confirmMember(self, { picture: answer.picture, color: answer.color, color_dark: answer.color_dark, color_chosen: answer.color_chosen })
      setRefresh({ busy: false })
    } catch (err) {
      setRefresh({ busy: false, error: errorSentence(err) })
    }
  }
  return (
    <section aria-label="Picture" className="flex min-w-0 flex-col gap-2">
      <h3 className="text-title">Picture</h3>
      <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2">
        <Avatar name={name} member={member} size="header" className="size-10 text-prose" />
        <p className="min-w-0 flex-1 basis-48 text-ui-sm text-muted">
          {member.picture ? 'From GitHub. Change it there; the server keeps a copy.' : 'No picture from GitHub yet.'}
        </p>
        <Button size="sm" variant="secondary" busy={refresh.busy} onClick={() => void ask()}>
          <RefreshCw aria-hidden />
          Refresh from GitHub
        </Button>
      </div>
      {refresh.error && <FailureCallout error={refresh.error} />}
    </section>
  )
}

/** On a server that draws colours: automatic, or one the member picks, which the server then keeps. */
function ColorChoice({ client, self, member, name }: { client: Api; self: string; member: Member; name: string }) {
  const { patchMember, revertMember, confirmMember } = useStore.getState()
  const { failures, run } = useFailure()
  const [picking, setPicking] = useState(false)
  const own = Boolean(member.color_chosen) || picking
  const send = (applied: Partial<Member>, request: () => Promise<Member>) => {
    const order = nextMemberOrder()
    let patch: MemberPatch | undefined
    void run((answered) => optimistic({
      apply: () => {
        patch = patchMember(self, applied, order)
      },
      send: request,
      confirm: (answer) => {
        answered()
        confirmMember(self, { color: answer.color, color_dark: answer.color_dark, color_chosen: answer.color_chosen }, patch)
        // Saved, so the server's choice is shown from now on, also when another device turns it back to automatic.
        setPicking(false)
      },
      revert: () => revertMember(self, patch),
    }), { key: 'colour' })
  }
  const choose = (color: string) => send({ color, color_dark: undefined, color_chosen: true }, () => client.memberColor(color))
  return (
    <section aria-label="Your colour" className="flex min-w-0 flex-col gap-2">
      <h3 className="text-title">Colour</h3>
      <p className="text-ui-sm text-muted">Rings your avatar wherever your presence and sessions appear.</p>
      <RadioGroup
        aria-label="Colour"
        value={own ? 'own' : 'automatic'}
        onValueChange={(value) => {
          setPicking(value === 'own')
          if (value === 'automatic' && member.color_chosen) send({ color_chosen: false }, () => client.memberColorAutomatic())
        }}
      >
        <ChoiceCard value="automatic" label="Automatic, from your picture" description="Changes when your picture does.">
          {!own && (
            <span className="mt-1.5 flex items-center gap-2">
              <Avatar name={name} member={member} size="header" />
              <span aria-hidden className="size-4 rounded-full" style={{ backgroundColor: memberColor(member) }} />
            </span>
          )}
        </ChoiceCard>
        {/* The swatches cannot sit inside the radio item, so this card's surface wraps the item and them. */}
        <div className={cn('flex min-w-0 flex-col rounded-card bg-canvas shadow-card transition-[background-color,box-shadow] duration-hover motion-reduce:transition-none has-[[role=radio]:hover]:bg-hover has-[[role=radio]:focus-visible]:outline-2 has-[[role=radio]:focus-visible]:outline-offset-2 has-[[role=radio]:focus-visible]:outline-focus', own && 'shadow-card-chosen')}>
          <ChoiceCard value="own" label="Choose your own" description="Kept as you pick it, on both themes." className="bg-transparent shadow-none hover:enabled:bg-transparent focus-visible:outline-transparent data-[state=checked]:shadow-none" />
          {own && (
            <div role="group" aria-label="Your own colour" className="-mt-1.5 flex flex-wrap items-center gap-1 pr-3.5 pb-2 pl-9">
              {suggestedColors.map((color) => {
                const chosen = Boolean(member.color_chosen) && member.color === color
                return (
                  <Button key={color} variant="ghost" size="icon" label={`Set colour ${color}`} aria-pressed={chosen} onClick={() => choose(color)}>
                    <span className={cn('size-4 rounded-full', chosen && 'ring-2 ring-text ring-offset-2 ring-offset-canvas')} style={{ backgroundColor: color }} />
                  </Button>
                )
              })}
              <AnyColor value={member.color} onPick={choose} />
            </div>
          )}
        </div>
      </RadioGroup>
      {failures.map((failure) => <FailureCallout key={failure.id} error={failure.error} onRetry={failure.retry} />)}
    </section>
  )
}

/** The system colour picker; it sends once the picker closes, not on every colour dragged through. */
function AnyColor({ value, onPick }: { value: string; onPick: (color: string) => void }) {
  const input = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (input.current) input.current.value = value
  }, [value])
  useEffect(() => {
    const field = input.current
    if (!field) return
    const change = () => onPick(field.value)
    field.addEventListener('change', change)
    return () => field.removeEventListener('change', change)
  }, [onPick])
  return (
    <label className="ml-1 flex h-7 items-center gap-2 text-ui-sm text-muted">
      <input
        ref={input}
        type="color"
        defaultValue={value}
        className={cn(focusRing, 'h-6 w-8 cursor-pointer rounded-control-sm border border-seam bg-transparent p-0.5 [&::-webkit-color-swatch]:rounded-xs [&::-webkit-color-swatch]:border-0 [&::-webkit-color-swatch-wrapper]:p-0')}
      />
      Any colour
    </label>
  )
}
