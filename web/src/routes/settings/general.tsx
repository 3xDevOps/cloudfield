import type { ComponentType } from 'react'
import { Monitor, Moon, Sun } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Kbd } from '@/components/ui/kbd'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Switch } from '@/components/ui/switch'
import { surfaces } from '@/lib/surfaces'
import { SettingRow, SettingsSection } from '@/routes/settings/layout'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import type { TextSize, Theme } from '@/store/ui'

const themes: { value: Theme; label: string; Icon: ComponentType }[] = [
  { value: 'system', label: 'System', Icon: Monitor },
  { value: 'light', label: 'Light', Icon: Sun },
  { value: 'dark', label: 'Dark', Icon: Moon },
]

const textSizes: { value: TextSize; label: string }[] = [
  { value: 'default', label: 'Default' },
  { value: 'large', label: 'Large' },
  { value: 'larger', label: 'Larger' },
]

export function GeneralSections() {
  const theme = useStore((s) => s.theme)
  const setTheme = useStore((s) => s.setTheme)
  const textSize = useStore((s) => s.textSize)
  const setTextSize = useStore((s) => s.setTextSize)
  const singleKeys = useStore((s) => s.singleKeyShortcuts)
  const setSingleKeys = useStore((s) => s.setSingleKeyShortcuts)
  const member = useStore((s) => s.info?.member !== undefined)
  const openProfile = useStore((s) => s.setProfileOpen)
  const navigate = useStore((s) => s.navigate)
  const onboarding = surfaces(useCapability()).some((surface) => surface.name === 'onboarding')
  return (
    <>
      <SettingsSection title="Appearance" scope="This browser">
        <SettingRow
          id="theme"
          label="Theme"
          control={(
            <RadioPills aria-label="Theme" value={theme} onValueChange={(value) => setTheme(value as Theme)}>
              {themes.map(({ value, label, Icon }) => <RadioPillsItem key={value} value={value}><Icon />{label}</RadioPillsItem>)}
            </RadioPills>
          )}
        />
        <SettingRow
          id="text-size"
          label="Text size"
          help="Interface text. Terminals keep their own zoom."
          control={(
            <RadioPills aria-label="Text size" value={textSize} onValueChange={(value) => setTextSize(value as TextSize)}>
              {textSizes.map(({ value, label }) => <RadioPillsItem key={value} value={value}>{label}</RadioPillsItem>)}
            </RadioPills>
          )}
        />
      </SettingsSection>
      <SettingsSection title="Keyboard" id="keyboard" scope="This browser">
        <SettingRow
          label="Single-key shortcuts"
          labelFor="settings-single-keys"
          help={<>Keys such as <Kbd>N</Kbd>, <Kbd>?</Kbd> and <Kbd>G</Kbd> then <Kbd>B</Kbd>. Turn off if they fire by accident.</>}
          control={<Switch id="settings-single-keys" checked={singleKeys} onCheckedChange={setSingleKeys} />}
        />
      </SettingsSection>
      {member && (
        <SettingsSection title="Profile" id="profile">
          <SettingRow
            label="Name, colour and git identity"
            help="How members see you, and your commit author."
            control={<Button size="sm" variant="secondary" onClick={() => openProfile(true)}>Open profile</Button>}
          />
        </SettingsSection>
      )}
      {onboarding && (
        <SettingsSection title="Setup guide" id="setup-guide">
          <SettingRow
            label="Set up Cloudfield step by step"
            help="Add a repository, set up an agent and start a session."
            control={<Button size="sm" variant="secondary" onClick={() => navigate('onboarding')}>Open guide</Button>}
          />
        </SettingsSection>
      )}
    </>
  )
}
