import { useCallback, useEffect, useState } from 'react'
import { SetupScreen } from '@/components/assistant/setup/setup-screen'
import { Button } from '@/components/ui/button'
import { Radio, RadioGroup } from '@/components/ui/radio'
import { above, levelApi, levelLabel, levels, type LevelGetResult, type LevelWorkspace } from '@/lib/assistant-level'
import { carryAnswersFeature, setupApi, type SetupForm } from '@/lib/assistant-setup'
import { errorSentence } from '@/lib/format'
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

/** The member's level, where a cap, a Pause or a revoked grant changes it, and each change with its words. */
function LevelRows({ identity }: { identity: string | null }) {
  const [read, setRead] = useState<LevelGetResult | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [editing, setEditing] = useState(false)
  const [choice, setChoice] = useState('')
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)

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
  }, [load])

  if (error) return <SettingRow label="Level" help={error} control={<TryAgain onClick={load} />} />
  if (!read) return <SettingRow label="Level" help="Reading your level…" />
  const level = read.level?.level ?? ''
  const capped = (id: string) => read.workspaces.length > 0 && read.workspaces.every((w) => above(id, w.max))
  const lines = read.workspaces.map((w) => workspaceLine(w, level)).filter((l): l is string => l !== null)
  const save = () => {
    setSaving(true)
    setSaveError(null)
    levelApi.set(choice, read.level?.version ?? 0).then(() => {
      setEditing(false)
      load()
    }, (err: unknown) => setSaveError(errorSentence(err))).finally(() => setSaving(false))
  }
  return (
    <>
      <SettingRow
        label="Level"
        help={read.level ? levelLabel(level) : 'Not set'}
        control={!editing && <Button size="sm" variant="secondary" onClick={() => { setChoice(level || 'carry'); setSaveError(null); setEditing(true) }}>Change</Button>}
      >
        {lines.length > 0 && <ul className="flex flex-col gap-0.5 text-ui-sm text-muted">{lines.map((l) => <li key={l}>{l}</li>)}</ul>}
        {editing && (
          <div className="flex flex-col gap-2">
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
            <div className="flex gap-2">
              <Button size="sm" variant="primary" disabled={saving || choice === level} onClick={save}>{saving ? 'Saving…' : 'Save'}</Button>
              <Button size="sm" variant="secondary" disabled={saving} onClick={() => setEditing(false)}>Cancel</Button>
            </div>
          </div>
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

/** Settings → Assistant → How I work: the setup answers, and the form to change them, while carried answers are on. */
export function HowIWorkSection() {
  const on = useStore((s) => !!s.info?.features?.includes(carryAnswersFeature))
  const identity = useStore((s) => s.identityKey)
  const [form, setForm] = useState<SetupForm | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [open, setOpen] = useState(false)
  const [notice, setNotice] = useState<string | null>(null)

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
  }, [on, load])

  if (!on) return null
  const answered = form?.record && form.record.outcome !== 'card_shown'
  return (
    <SettingsSection title="How I work" id="how-i-work" scope="Your account">
      <LevelRows identity={identity} />
      <SettingRow
        label="Setup"
        help={error ?? (form ? (answered ? setupState(form) : 'You have not answered the setup questions.') : 'Reading the setup…')}
        control={error
          ? <TryAgain onClick={load} />
          : form && !open && <Button size="sm" variant="secondary" onClick={() => { setNotice(null); setOpen(true) }}>{answered ? 'Review all answers' : 'Answer them now'}</Button>}
      >
        {notice && <p role="status" className="text-ui-sm text-muted">{notice}</p>}
        {form && open && (
          <SetupScreen key={form.digest} form={{ ...form, offer: 'none' }} onDone={(line) => {
            setNotice(line)
            setOpen(false)
            load()
          }} />
        )}
      </SettingRow>
    </SettingsSection>
  )
}
