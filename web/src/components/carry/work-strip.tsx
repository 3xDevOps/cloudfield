import { Fragment, useState } from 'react'
import { registerSlot, type RunSlotProps } from '@/components/slots'
import { Copy, Sparkles, TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { IconTile } from '@/components/ui/icon-tile'
import { toneClasses } from '@/components/ui/status-dot'
import { Sep } from '@/components/ui/steps'
import { api } from '@/lib/api'
import { copyText } from '@/lib/clipboard'
import { useIsMobile } from '@/lib/breakpoints'
import { message } from '@/lib/format'
import type { CarryMark, RunCarryState } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { readCarryTree } from '@/store/carry-tree'
import { refusedByServer } from '@/store/optimistic'

/** The strip's line: its leading state words, the rest, and whether the tree may merge, which is shown apart. */
interface StripLine {
  state: string
  rest: string
  mayMerge?: boolean
  /** The sandbox runs with the owner's GitHub login, which is shown apart after rest. */
  login?: boolean
  /** Words after the login. */
  after?: string
  /** Each Pause that holds: who resumes it, and the command they run. */
  resumes?: Resume[]
}

interface Resume {
  who: string
  command: string
}

const resume = 'cloudfield grant resume'

/** name as one shell word. */
const shellWord = (name: string) => /^[\w.-]+$/.test(name) ? name : `'${name.replaceAll("'", "'\\''")}'`

const pausedState = {
  own: 'Carried, but your Assistant is paused',
  workspace: 'Carried, but Assistants are paused in this workspace',
  server: 'Carried, but Assistants are paused on this server',
}

function resumeOf(carry: RunCarryState, by: 'own' | 'workspace' | 'server'): Resume {
  switch (by) {
    case 'own':
      return { who: 'resume it with', command: resume }
    case 'workspace':
      return { who: 'a workspace admin resumes them with', command: `${resume} --workspace ${shellWord(carry.paused_workspace ?? '')}` }
    case 'server':
      return { who: 'a super admin resumes them with', command: `${resume} --server` }
  }
}

/** What the Assistant does on the session, by its tree's mark and mode; null when the strip says nothing. */
function stripLine(carry: RunCarryState): StripLine | null {
  // A lift lets a tree merge only while it is confined: one that started again unconfined keeps its lift and asks.
  const mayMerge = Boolean(carry.lifted_at) && carry.mode === 'confined'
  // An unconfined sandbox holds the owner's GitHub login and merges with it.
  const login = Boolean(carry.unconfined)
  const merges = login || mayMerge ? '' : ' / cannot merge'
  if (carry.still_carried) {
    return { state: 'This session started as a carried session and still runs as one.', rest: ' Its merges come to you as requests on Needs you.' }
  }
  if (carry.pre_setup) return { state: 'Not carried', rest: ': started before you set up your Assistant' }
  if (carry.ordinary) return { state: 'Not carried', rest: ': it started as an ordinary session' }
  switch (carry.mark) {
    case 'taken_over':
      return { state: 'You took this over.', rest: ' Your Assistant does nothing here.' }
    case 'ask_first':
      return { state: 'Your Assistant asks you first on this one', rest: '', mayMerge }
    case 'carried':
      if (carry.paused_by?.length) {
        const first = carry.paused_by[0]
        const state = first === 'workspace' && carry.paused_elsewhere ? `Carried, but Assistants are paused in the workspace ${carry.paused_workspace ?? ''}` : pausedState[first]
        return { state, rest: `: it answers nothing${merges}`, mayMerge, login, resumes: carry.paused_by.map((by) => resumeOf(carry, by)) }
      }
      if (mayMerge) return { state: 'Carried by your Assistant', rest: '', mayMerge }
      if (carry.mode === 'confined') return { state: 'Carried by your Assistant', rest: ': answers routine questions and one-time permissions / cannot merge' }
      if (carry.mode === 'fallback') {
        return { state: 'Carried by your Assistant', rest: `: answers only with this session's own default${merges}`, login, after: carry.reason ? ` / ${carry.reason}` : '' }
      }
  }
  return null
}

const choices: Record<CarryMark, { label: string; to: CarryMark }[]> = {
  carried: [
    { label: 'Ask me first on this one', to: 'ask_first' },
    { label: 'Take over', to: 'taken_over' },
  ],
  ask_first: [
    { label: 'Let it answer', to: 'carried' },
    { label: 'Take over', to: 'taken_over' },
  ],
  taken_over: [{ label: 'Carry it again', to: 'carried' }],
}

interface Action {
  label: string
  call: () => Promise<unknown>
  caution?: boolean
  /** A change of the mark, which carry.locked refuses. */
  mark?: boolean
  /** Letting the tree merge, which needs a signed-in device (carry.no_device). */
  lift?: boolean
}

const lower = (label: string) => `${label.charAt(0).toLowerCase()}${label.slice(1)}`

const slash = <> <Sep /> </>

const slashed = (text: string) => text.split(' / ').map((part, index) => <Fragment key={index}>{index > 0 && slash}{part}</Fragment>)

const warning = toneClasses('warning')

/**
 * The work strip below a session's header: what the owner's Assistant does on the session's tree and the buttons that
 * change it. Only the owner sees it, and only while the server sends the session's carried state.
 */
export function WorkStrip({ run }: RunSlotProps) {
  const selfID = useStore((s) => s.info?.member.id)
  const mobile = useIsMobile()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  // A change that may have been written while the session could not be read again: the strip claims no state and
  // takes no other change until a read succeeds.
  const [unsure, setUnsure] = useState(false)
  const carry = run.carry
  if (!carry || run.member_id !== selfID) return null
  const line = stripLine(carry)
  if (!line) return null
  const subsessions = carry.subsessions ?? 0
  const paused = Boolean(line.resumes) && !unsure
  const stacked = mobile || (line.resumes?.length ?? 0) > 1

  const read = (done: (failed?: unknown) => void) =>
    readCarryTree(useStore, api, run.id).then(() => done(), (failed: unknown) => done(failed))
  const act = ({ label, call }: Action) => {
    setBusy(true)
    setError(undefined)
    // Whatever the change's outcome, the tree is read again: another device may have changed it either way.
    call().then(
      () => read((failed) => {
        setBusy(false)
        setUnsure(failed !== undefined)
        if (failed !== undefined) setError(`${label} went through, but reading this session again failed: ${message(failed)}`)
      }),
      (err: unknown) => read((failed) => {
        setBusy(false)
        // A refusal the server gave wrote nothing; a call that got no answer, from the browser or the local gateway, may have.
        setUnsure(failed !== undefined && !refusedByServer(err))
        setError(`Could not ${lower(label)}: ${message(err)}`)
      }),
    )
  }
  const readAgain = () => {
    setBusy(true)
    read((failed) => {
      setBusy(false)
      setUnsure(failed !== undefined)
      setError(failed === undefined ? undefined : `Could not read this session again: ${message(failed)}`)
    })
  }

  const marks: Action[] = carry.pre_setup || carry.ordinary
    ? [{ label: 'Carry this one', call: () => api.carryAdopt([run.id]), mark: true }]
    : (carry.mark ? choices[carry.mark] : []).map(({ label, to }) => ({ label, call: () => api.carrySet(run.id, to, carry.version), mark: true }))
  const merge: Action | undefined = carry.liftable
    ? { label: 'Let this one merge', call: () => api.carryLift(run.id, carry.version), caution: true, lift: true }
    : carry.lifted_at && carry.mark !== 'taken_over' ? { label: 'Stop merging', call: () => api.carryLiftUndo(run.id, carry.version) } : undefined
  // Let this one merge is never the last button, so a press meant for the row's end does not let a tree merge.
  const actions = unsure ? [] : merge ? [...marks.slice(0, 1), merge, ...marks.slice(1)] : marks
  return (
    <div data-slot="work-strip" className={cn('border-b border-seam px-4 py-1.5 text-ui-sm', paused && 'bg-state-warning/(--tone-wash)')}>
      <div className={cn('flex gap-2', mobile ? 'flex-col' : 'items-center gap-3')}>
        <div className="flex min-w-0 flex-1 items-start gap-2">
          <IconTile aria-hidden className={cn('size-5 rounded-chip [&_svg]:size-3', paused && `${warning.soft} ${warning.text} shadow-none`)}>
            {paused ? <TriangleAlert /> : <Sparkles />}
          </IconTile>
          <p role="status" className="min-w-0 flex-1 py-0.5 text-muted">
            {unsure ? 'Not known until this session is read again' : (
              <>
                <span className="font-medium text-text">{line.state}</span>
                {slashed(line.rest)}
                {line.login && <>{slash}<span className="text-text">runs with your GitHub login</span></>}
                {line.after && slashed(line.after)}
                {line.mayMerge && <>{slash}<span className="text-state-warning">may merge</span></>}
                {subsessions > 0 && <>{slash}{`with ${subsessions} ${subsessions === 1 ? 'subsession' : 'subsessions'}`}</>}
                {line.resumes?.map(({ who, command }) => {
                  const copy = (
                    <Button variant="quiet" size="sm" hint="Copy command" aria-label={`Copy ${command}`} className="max-w-full items-start whitespace-normal text-left text-text" onClick={(event) => void copyText(command, event.currentTarget)}>
                      <span className="min-w-0 rounded-chip bg-soft px-1 font-code break-words">{command}</span>
                      <Copy aria-hidden />
                    </Button>
                  )
                  return stacked
                    ? <span key={command} className="block">{who.charAt(0).toUpperCase()}{who.slice(1)} {copy}</span>
                    : <span key={command}>{slash}{who} {copy}</span>
                })}
              </>
            )}
          </p>
        </div>
        <div className={cn('flex items-center gap-2', mobile ? 'flex-col items-stretch' : 'flex-wrap')}>
          {unsure && <Button type="button" size="sm" variant="secondary" disabled={busy} onClick={readAgain}>Read again</Button>}
          {actions.map((a) => (
            <Button key={a.label} type="button" size="sm" variant="secondary" disabled={busy || (a.mark && Boolean(carry.locked)) || (a.lift && carry.no_device)}
              onClick={() => act(a)} className={cn(a.caution && 'text-state-warning')}>
              {a.label}
            </Button>
          ))}
        </div>
      </div>
      {carry.ordinary && !unsure && <p className="max-w-[68ch] pl-7 text-ui-sm text-muted">Until its next start it runs with your GitHub login and your Assistant answers only with this session's own default; from its next start it runs in a restricted sandbox and cannot merge until you allow it.</p>}
      {carry.locked && !unsure && <p className="pl-7 text-ui-sm text-muted">{carry.locked}</p>}
      {error && <p role="alert" className="pl-7 break-words text-ui-sm text-state-failed">{error}</p>}
    </div>
  )
}

registerSlot('run:strip', 'work-strip', WorkStrip)
