import { useCallback, useEffect, useState } from 'react'
import { OrdinaryLines, SetupScreen } from '@/components/assistant/setup/setup-screen'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogTitle, stickyFooterClass } from '@/components/ui/dialog'
import { Radio, RadioGroup } from '@/components/ui/radio'
import { above, levelApi, levelLabel, levels, type LevelGetResult, type LevelWorkspace } from '@/lib/assistant-level'
import { carryAnswersFeature, setupApi, type SetupAgentLine, type SetupForm } from '@/lib/assistant-setup'
import { useIsMobile } from '@/lib/breakpoints'
import { errorSentence } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { SettingRow, SettingsSection, TryAgain } from '@/routes/settings/layout'

function setupState(form: SetupForm): string {
  const r = form.record
  if (!r) return 'Not answered'
  if (r.outcome === 'answered') return `Answered · ${new Date(r.answered_at ?? r.changed_at).toLocaleDateString()}`
  if (r.outcome === 'kept') return 'Kept your earlier settings'
  if (r.outcome === 'card_shown') return 'Not answered'
  return 'Using the defaults'
}

function workspaceLine(w: LevelWorkspace, level: string): string | null {
  if (w.pause || w.effective === 'paused') return `${w.name}: paused`
  if (w.revoked) return `${w.name}: revoked`
  if (w.pending) return `${w.name}: not applied yet`
  if (w.effective && w.effective !== level) return `${w.name}: ${levelLabel(w.effective)}, the most your team allows there`
  return null
}

/** What the setup's third question saved: its chips by name and the member's own line. */
function askFirstLine(form: SetupForm): string {
  const q = form.questions.find((x) => x.kind === 'ask_first')
  const chips = q?.options.filter((o) => form.prefill.chips.includes(o.id)).map((o) => o.label) ?? []
  const items = [...chips, ...(form.prefill.typed ? [`“${form.prefill.typed}”`] : [])]
  return items.length > 0 ? items.join(', ') : 'Nothing yet.'
}

/**
 * The level editor. It saves against the version it opened on, so a change made elsewhere meanwhile is refused rather
 * than overwritten. A level capped in every workspace is never chosen for the person nor saved. On a phone it is a
 * bottom sheet with Save pinned.
 */
function LevelEditor({ read, base, onSaved, onCancel }: { read: LevelGetResult; base: number; onSaved: () => void; onCancel: () => void }) {
  const level = read.level?.level ?? ''
  const capped = (id: string) => read.workspaces.length > 0 && read.workspaces.every((w) => above(id, w.max))
  const [choice, setChoice] = useState(() => (level && !capped(level) ? level : levels.find((l) => !capped(l.id))?.id ?? ''))
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)
  const phone = useIsMobile()
  const save = () => {
    setSaving(true)
    setSaveError(null)
    levelApi.set(choice, base).then(onSaved, (err: unknown) => setSaveError(errorSentence(err))).finally(() => setSaving(false))
  }
  const body = (
    <>
      <RadioGroup aria-label="Level" value={choice} onValueChange={setChoice} disabled={saving}>
        {levels.map((l) => (
          <label key={l.id} className="flex items-center gap-2 text-ui-sm">
            <Radio value={l.id} disabled={capped(l.id)} />
            {l.name}
            {capped(l.id) && <span className="text-muted">Your team allows less in every workspace you work in.</span>}
          </label>
        ))}
      </RadioGroup>
      {saveError && <p role="alert" className="text-ui-sm text-state-failed">{saveError}</p>}
      <div className={cn('flex gap-2', phone && stickyFooterClass)}>
        <Button size="sm" variant="primary" disabled={saving || !choice || capped(choice) || choice === level} onClick={save}>
          {saving ? 'Saving…' : 'Save'}
        </Button>
        <Button size="sm" variant="secondary" disabled={saving} onClick={onCancel}>Cancel</Button>
      </div>
    </>
  )
  if (phone) {
    return (
      <Dialog open onOpenChange={(open) => !open && onCancel()}>
        <DialogContent aria-describedby={undefined} className="flex flex-col gap-3 p-4">
          <DialogTitle>Level</DialogTitle>
          {body}
        </DialogContent>
      </Dialog>
    )
  }
  return <div className="flex flex-col gap-2">{body}</div>
}

/**
 * The member's level, where a cap, a Pause or a revoked grant changes it, the agents whose sessions start as ordinary
 * sessions, and each change with its words.
 */
function LevelRows({ identity, generation, ordinary, onSaved }: {
  identity: string | null
  generation: number
  ordinary: SetupAgentLine[]
  onSaved: () => void
}) {
  const [read, setRead] = useState<LevelGetResult | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [editBase, setEditBase] = useState<number | null>(null)

  const load = useCallback(() => {
    levelApi.get().then((r) => {
      if (useStore.getState().identityKey === identity) {
        setRead(r)
        setError(null)
      }
    }, (err: unknown) => {
      if (useStore.getState().identityKey === identity) setError(errorSentence(err))
    })
  }, [identity])

  useEffect(() => {
    load()
    window.addEventListener('focus', load)
    return () => window.removeEventListener('focus', load)
  }, [load, generation])

  if (error) return <SettingRow label="Level" help={error} control={<TryAgain onClick={load} />} />
  if (!read) return <SettingRow label="Level" help="Reading your level…" />
  const level = read.level?.level ?? ''
  const lines = read.workspaces.map((w) => workspaceLine(w, level)).filter((l): l is string => l !== null)
  return (
    <>
      <SettingRow
        label="Level"
        help={read.level ? levelLabel(level) : 'Not set'}
        control={editBase === null && <Button size="sm" variant="secondary" onClick={() => setEditBase(read.level?.version ?? 0)}>Change</Button>}
      >
        {lines.length > 0 && <ul className="flex flex-col gap-0.5 text-ui-sm text-muted">{lines.map((l) => <li key={l}>{l}</li>)}</ul>}
        <OrdinaryLines lines={ordinary} />
        {editBase !== null && (
          <LevelEditor read={read} base={editBase} onCancel={() => setEditBase(null)} onSaved={() => {
            setEditBase(null)
            onSaved()
          }} />
        )}
      </SettingRow>
      <SettingRow label="Changes" help={read.changes.length === 0 ? 'No changes yet.' : undefined}>
        {read.changes.length > 0 && (
          <ul className="flex flex-col gap-1 text-ui-sm">
            {read.changes.map((c) => (
              <li key={c.version}>{new Date(c.at).toLocaleDateString()} · {levelLabel(c.to)} · “{c.words}” · {c.via}</li>
            ))}
          </ul>
        )}
      </SettingRow>
    </>
  )
}

/**
 * Settings → Assistant → How I work: the level, the setup answers, and the form to change them, while carried answers
 * are on. A save in either part reads both again. Each signed-in member gets their own, so no draft crosses accounts.
 */
export function HowIWorkSection() {
  const identity = useStore((s) => s.identityKey)
  return <HowIWork key={identity ?? ''} identity={identity} />
}

function HowIWork({ identity }: { identity: string | null }) {
  const on = useStore((s) => !!s.info?.features?.includes(carryAnswersFeature))
  const [form, setForm] = useState<SetupForm | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [open, setOpen] = useState(false)
  const [notice, setNotice] = useState<string | null>(null)
  const [generation, setGeneration] = useState(0)
  const saved = useCallback(() => setGeneration((g) => g + 1), [])

  const load = useCallback(() => {
    setError(null)
    setupApi.get().then((f) => {
      if (useStore.getState().identityKey === identity) setForm(f)
    }, (err: unknown) => {
      if (useStore.getState().identityKey === identity) setError(errorSentence(err))
    })
  }, [identity])

  useEffect(() => {
    if (!on) return
    load()
    window.addEventListener('focus', load)
    return () => window.removeEventListener('focus', load)
  }, [on, load, generation])

  if (!on) return null
  const answered = form?.record && form.record.outcome !== 'card_shown'
  const review = () => {
    setNotice(null)
    setOpen(true)
  }
  return (
    <SettingsSection title="How I work" id="how-i-work" scope="Your account">
      {form?.assistant_off && (
        <p role="status" className="text-ui-sm text-muted">The Assistant is off. What you save here applies once you turn it on.</p>
      )}
      <LevelRows identity={identity} generation={generation} ordinary={open ? [] : form?.ordinary ?? []} onSaved={saved} />
      {form && answered && (
        <SettingRow label="Ask me first about" help={askFirstLine(form)}
          control={!open && <Button size="sm" variant="secondary" aria-label="Change what I ask first" onClick={review}>Change</Button>} />
      )}
      <SettingRow
        label="Setup"
        help={error ?? (form ? (answered ? setupState(form) : 'You have not answered the setup questions.') : 'Reading the setup…')}
        control={error
          ? <TryAgain onClick={load} />
          : form && !open && <Button size="sm" variant="secondary" onClick={review}>{answered ? 'Review all answers' : 'Answer them now'}</Button>}
      >
        {notice && <p role="status" className="text-ui-sm text-muted">{notice}</p>}
        {form && open && (
          <SetupScreen form={{ ...form, offer: 'none' }} onForm={setForm} onDone={(line) => {
            setNotice(line)
            setOpen(false)
            saved()
          }} />
        )}
      </SettingRow>
    </SettingsSection>
  )
}
