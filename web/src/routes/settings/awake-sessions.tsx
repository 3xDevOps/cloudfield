import { useCallback, useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { SectionLabel } from '@/components/ui/section-label'
import { Switch } from '@/components/ui/switch'
import type { Api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { AwakeSettings, ServerAwakeSettings } from '@/lib/types'
import { SettingRow, TryAgain } from '@/routes/settings/layout'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'

type NumberKey = Exclude<keyof AwakeSettings, 'start_brakes'>
type Draft = Record<NumberKey, string> & { start_brakes: boolean }

const hour = 3600
/** The longest start wait the server takes: the most whole seconds it can count. */
const maxWaitSeconds = 9223372036

type Field = { key: NumberKey; label: string; help: (cores: number) => string; unset: string; whole?: boolean; unit?: number; max?: number }

/** The most sessions awake at `floor` cores each with `kept` for the host, for the example under the host's field. */
const fits = (cores: number, kept: number, floor: number) => Math.floor((cores - kept) / floor)

/**
 * Each number the row edits, by what it bounds: `whole` refuses a fraction,
 * `unit` is what one typed unit is in the setting's own, which takes whole
 * numbers of its own unit, `max` is the most the setting takes, and `unset` is
 * what an empty field does where the server has no number in force for it.
 */
const groups: { title: string; fields: Field[] }[] = [
  {
    title: 'Limits on awake sessions',
    fields: [
      { key: 'max_awake_sessions', label: 'Sessions awake at once', help: () => 'With this many awake, a new start is queued until one of them sleeps or ends.', unset: 'no limit', whole: true },
      {
        key: 'cpu_floor',
        label: 'Minimum cores per awake session',
        help: () => 'In physical cores; a fraction is fine. A new start is queued when the server’s cores, less those kept for the host, shared among the awake sessions would come to less than this. It limits starts: no core is set aside for a session.',
        unset: 'off',
      },
      {
        key: 'host_cpu_reserve',
        label: 'Cores kept for the host',
        help: (cores) => `Taken off the server’s cores before they are shared.${cores > 2 ? ` With ${cores} cores, 2 kept for the host and a minimum of 0.5, at most ${fits(cores, 2, 0.5)} sessions are awake.` : ''}`,
        unset: '0',
      },
      {
        key: 'session_slice_weight',
        label: 'CPU weight of all sessions',
        help: () => 'A systemd CPUWeight from 1 to 10000 for all sessions together. On a busy server the sessions get CPU in proportion to it against the server’s other services; it sets no fixed amount.',
        unset: 'unchanged',
        whole: true,
        max: 10000,
      },
    ],
  },
  {
    title: 'Starts that wait',
    fields: [
      { key: 'max_waiting_starts', label: 'Waiting launches per member', help: () => 'Never fewer than the sessions awake at once.', unset: '', whole: true },
      { key: 'start_wait_seconds', label: 'Hours a start waits', help: () => 'After that it gives up and says why. A fraction is fine where it comes to whole seconds.', unset: '', unit: hour, max: maxWaitSeconds },
    ],
  },
  {
    title: 'Fast starts',
    fields: [{ key: 'max_spares', label: 'Spare sessions', help: () => 'The most prepared sandboxes the server keeps for fast starts. A spare is not awake and is not counted above.', unset: '', whole: true }],
  },
]
const fields = groups.flatMap((g) => g.fields)

function draftOf(s: AwakeSettings): Draft {
  const out = { start_brakes: s.start_brakes } as Draft
  for (const f of fields) out[f.key] = s[f.key] ? String(s[f.key] / (f.unit ?? 1)) : ''
  return out
}

/** The settings a draft says, or the first field that is no number the setting takes. */
function parse(draft: Draft): { settings?: AwakeSettings; error?: string } {
  const out = { start_brakes: draft.start_brakes } as AwakeSettings
  for (const f of fields) {
    const text = draft[f.key].trim()
    const n = text === '' ? 0 : Number(text)
    const value = n * (f.unit ?? 1)
    if (!Number.isFinite(n) || n < 0 || (f.whole && !Number.isInteger(n)) || (f.max !== undefined && value > f.max)) {
      return { error: `${f.label} must be ${f.whole ? 'a whole number' : 'a number'}, 0 or more${f.max ? ` and at most ${Math.floor(f.max / (f.unit ?? 1))}` : ''}.` }
    }
    // 1.1 hours is 3960.0000000000005 seconds in floating point.
    if (f.unit && Math.abs(value - Math.round(value)) > 1e-6) return { error: `${f.label} must come to a whole number of seconds.` }
    out[f.key] = f.unit ? Math.round(value) : Math.round(value * 1000) / 1000
  }
  return { settings: out }
}

export function AwakeSessionsRow({ client }: { client: Api }) {
  const offered = useCapability().hasMethod('server.awake_settings')
  const identityKey = useStore((s) => s.identityKey)
  const [read, setRead] = useState<ServerAwakeSettings | null>(null)
  const [readError, setReadError] = useState<string | null>(null)
  const [draft, setDraft] = useState<Draft | null>(null)
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)
  const load = useCallback(() => {
    setReadError(null)
    const current = () => useStore.getState().identityKey === identityKey
    client.serverAwakeSettings().then(
      (next) => current() && setRead(next),
      (err: unknown) => current() && setReadError(errorSentence(err)),
    )
  }, [client, identityKey])
  useEffect(() => {
    setRead(null)
    setDraft(null)
    if (offered) load()
  }, [offered, load])
  if (!offered) return null
  if (!read) {
    return (
      <SettingRow id="awake-sessions" label="Awake sessions" help={readError ? null : 'Reading the settings…'}>
        {readError && <Callout tone="failed" role="alert">{readError}</Callout>}
        {readError && <TryAgain onClick={load} />}
      </SettingRow>
    )
  }
  const managed = read.managed === true
  const shown = managed ? draftOf(read.effective) : draft ?? draftOf(read.settings)
  const parsed = parse(shown)
  const defaults = draftOf(read.defaults)
  // Save leaves an empty waiting-launches field at no fewer than the sessions awake at once, as typed here.
  const awakeAtOnce = parsed.settings?.max_awake_sessions || read.defaults.max_awake_sessions
  defaults.max_waiting_starts = String(Math.max(read.defaults.max_waiting_starts, awakeAtOnce))
  const limit = read.effective.max_awake_sessions
  const dirty = !managed && draft !== null
  const save = () => {
    if (!parsed.settings) return
    setSaving(true)
    setSaveError(null)
    const current = () => useStore.getState().identityKey === identityKey
    client.serverAwakeSettings(parsed.settings).then(
      (next) => {
        if (!current()) return
        setRead(next)
        setDraft(null)
      },
      (err: unknown) => current() && setSaveError(errorSentence(err)),
    ).finally(() => setSaving(false))
  }
  const { minute, hour: hourly, day } = read.start_limits
  return (
    <SettingRow
      id="awake-sessions"
      label="Awake sessions"
      help={[
        'A session is awake while its sandbox runs. An open session that sleeps or is paused is not awake and is not counted. A start past a limit is queued until there is room; a person’s start goes before an unattended one.',
        managed ? 'These are set by your operator.' : 'An empty field uses the default shown in it.',
      ].join(' ')}
    >
      <dl className="grid grid-cols-[auto_1fr] gap-x-3 text-ui-sm leading-5">
        <dt className="text-muted">Awake now</dt>
        <dd>{limit ? `${read.awake} of ${limit}` : `${read.awake}, no limit`}</dd>
        <dt className="text-muted">Server</dt>
        <dd>{read.cores} {read.cores_are_threads ? 'CPU threads (its cores could not be counted)' : 'cores'}</dd>
      </dl>
      {groups.map((g) => (
        <div key={g.title} role="group" aria-label={g.title} className="flex min-w-0 flex-col gap-3 border-t border-seam/60 pt-3">
          <SectionLabel aria-hidden>{g.title}</SectionLabel>
          <div className="grid grid-cols-2 gap-x-3 gap-y-3 max-sm:grid-cols-1">
            {g.fields.map((f) => (
              <FormField key={f.key} label={f.label} help={f.help(read.cores)}>
                <Input
                  type="text"
                  inputMode={f.whole ? 'numeric' : 'decimal'}
                  placeholder={`Default: ${defaults[f.key] || f.unset}`}
                  value={shown[f.key]}
                  disabled={saving || managed}
                  onChange={(event) => setDraft({ ...shown, [f.key]: event.target.value })}
                />
              </FormField>
            ))}
            {g.title === 'Starts that wait' && (
              <div className="flex min-w-0 items-start gap-2.5">
                <Switch
                  id="awake-start-brakes"
                  className="mt-0.5"
                  checked={shown.start_brakes}
                  disabled={saving || managed}
                  aria-labelledby="awake-start-brakes-label"
                  aria-describedby="awake-start-brakes-help"
                  onCheckedChange={(on) => setDraft({ ...shown, start_brakes: on })}
                />
                <div className="min-w-0">
                  <p id="awake-start-brakes-label" className="text-ui leading-5">Limit how fast sessions start</p>
                  <p id="awake-start-brakes-help" className="text-ui-sm text-muted">
                    With the settings in force: {minute} a minute, {hourly} an hour and {day} a day. An unattended start waits at a limit; a person’s goes ahead until twice as many began, then waits. Default: off.
                  </p>
                </div>
              </div>
            )}
          </div>
        </div>
      ))}
      {!managed && (
        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 border-t border-seam/60 pt-3">
          <Button size="sm" disabled={!dirty || saving || !parsed.settings} onClick={save}>
            {saving ? 'Saving…' : 'Save'}
          </Button>
          <p role="status" className="text-ui-sm text-muted">
            {dirty ? 'Unsaved changes. Save keeps every field and the switch.' : 'Save keeps every field and the switch.'}
          </p>
        </div>
      )}
      {(parsed.error ?? saveError) && <p role="alert" className="text-ui-sm text-state-failed">{parsed.error ?? saveError}</p>}
    </SettingRow>
  )
}
