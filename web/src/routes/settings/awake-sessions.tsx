import { useCallback, useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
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

/** Each number the row edits: `whole` refuses a fraction, `unit` is what one typed unit is in the setting's own. */
const fields: { key: NumberKey; label: string; help: string; off: string; whole?: boolean; unit?: number; max?: number }[] = [
  { key: 'max_awake_sessions', label: 'Sessions awake at once', help: 'With this many awake, a new start is queued until one of them sleeps or ends.', off: 'No limit', whole: true },
  { key: 'cpu_floor', label: 'Cores kept per awake session', help: 'Physical CPU cores. A new start is queued when admitting it would leave each awake session fewer than this.', off: 'Off' },
  { key: 'host_cpu_reserve', label: 'Cores kept for the host', help: 'Subtracted from the server’s cores first. With 16 cores, 2 kept for the host and 0.5 per session, at most 28 are awake.', off: '0' },
  { key: 'session_slice_weight', label: 'CPU weight of all sessions', help: '1 to 10000. systemd gives a slice 100 unless told otherwise.', off: 'Unchanged', whole: true, max: 10000 },
  { key: 'max_waiting_starts', label: 'Waiting launches per member', help: 'Never fewer than the sessions awake at once.', off: '', whole: true },
  { key: 'start_wait_seconds', label: 'Hours a start waits', help: 'After that it gives up and says why. At most 720.', off: '', unit: hour, max: 720 },
  { key: 'max_spares', label: 'Spare sessions', help: 'The most prepared sandboxes the server keeps for fast starts.', off: '', whole: true },
]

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
    if (!Number.isFinite(n) || n < 0 || (f.whole && !Number.isInteger(n)) || (f.max !== undefined && n > f.max)) {
      return { error: `${f.label} must be ${f.whole ? 'a whole number' : 'a number'}, 0 or more${f.max ? ` and at most ${f.max}` : ''}.` }
    }
    out[f.key] = Math.round(n * (f.unit ?? 1) * 1000) / 1000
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
  const defaults = draftOf(read.effective)
  const limit = read.effective.max_awake_sessions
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
  return (
    <SettingRow
      id="awake-sessions"
      label="Awake sessions"
      help={[
        managed
          ? 'A session is awake while its sandbox runs. A start past a limit is queued until there is room; a person’s start goes before an unattended one. These are set by your operator.'
          : 'A session is awake while its sandbox runs. Set limits here and a start past one is queued until there is room; a person’s start goes before an unattended one. An empty field keeps what the server does today.',
        `Now: ${read.awake} awake${limit ? ` of ${limit}` : ', no limit'}; the server has ${read.cores} ${read.cores_are_threads ? 'CPU threads (its cores could not be counted)' : 'cores'}.`,
      ].join(' ')}
      control={(
        <Button size="sm" disabled={managed || draft === null || saving || !parsed.settings} onClick={save}>
          {saving ? 'Saving…' : 'Save'}
        </Button>
      )}
    >
      <div className="grid grid-cols-2 gap-x-3 gap-y-3 max-sm:grid-cols-1">
        {fields.map((f) => (
          <FormField key={f.key} label={f.label} help={f.help}>
            <Input
              type="text"
              inputMode={f.whole ? 'numeric' : 'decimal'}
              placeholder={f.off || defaults[f.key]}
              value={shown[f.key]}
              disabled={saving || managed}
              onChange={(event) => setDraft({ ...shown, [f.key]: event.target.value })}
            />
          </FormField>
        ))}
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
              A limit a minute, an hour and a day. An unattended start waits at a limit; a person’s goes ahead until twice as many began, then waits.
            </p>
          </div>
        </div>
      </div>
      {(parsed.error ?? saveError) && <p role="alert" className="text-ui-sm text-state-failed">{parsed.error ?? saveError}</p>}
    </SettingRow>
  )
}
