import { useId } from 'react'
import { DataSettings } from './DataSettings'
import { FileLocations } from './FileLocations'
import { LocalApiSettings } from './LocalApiSettings'
import { Dropdown } from '@app/ui/Dropdown'
import { SettingGroup } from '@app/ui/SettingGroup'
import { SettingRow } from '@app/ui/SettingRow'
import { Switch } from '@app/ui/switch'
import { usePlatform } from '@app/platform/usePlatform'
import { useAppDispatch, useAppSelector } from '@app/store/hooks'
import { selectSettings, settingsChanged } from '@app/store/settingsSlice'
import type { SettingsPatch } from '@shared/settings'

const themeOptions = [
  { value: 'system', label: 'System' },
  { value: 'light', label: 'Light' },
  { value: 'dark', label: 'Dark' }
] as const

const motionOptions = [
  { value: 'system', label: 'System' },
  { value: 'on', label: 'On' },
  { value: 'off', label: 'Off' }
] as const

/** The General settings: one row per setting, saved as soon as it changes. */
export function GeneralSection(): React.JSX.Element {
  const settings = useAppSelector(selectSettings)
  const dispatch = useAppDispatch()
  const { files, data } = usePlatform()
  const change = (patch: SettingsPatch): void => {
    dispatch(settingsChanged(patch))
  }
  const ids = {
    theme: useId(),
    motion: useId(),
    startup: useId(),
    startupHint: useId(),
    close: useId(),
    closeHint: useId()
  }

  return (
    <div className="flex flex-col">
      <SettingGroup>
        <SettingRow label="Theme" labelId={ids.theme}>
          <Dropdown
            labelledBy={ids.theme}
            value={settings.theme}
            options={themeOptions}
            onChange={(theme) => change({ theme })}
          />
        </SettingRow>

        <SettingRow label="Animations" labelId={ids.motion}>
          <Dropdown
            labelledBy={ids.motion}
            value={settings.motion}
            options={motionOptions}
            onChange={(motion) => change({ motion })}
          />
        </SettingRow>

        <SettingRow
          label="Start with Windows"
          hint="Starts in the tray"
          controlId={ids.startup}
          hintId={ids.startupHint}
        >
          <Switch
            id={ids.startup}
            aria-describedby={ids.startupHint}
            checked={settings.startWithWindows}
            onCheckedChange={(checked) => change({ startWithWindows: checked })}
          />
        </SettingRow>

        <SettingRow
          label="Keep running when closed"
          hint="Stays in the tray"
          controlId={ids.close}
          hintId={ids.closeHint}
        >
          <Switch
            id={ids.close}
            aria-describedby={ids.closeHint}
            checked={settings.closeAction === 'tray'}
            onCheckedChange={(checked) => change({ closeAction: checked ? 'tray' : 'quit' })}
          />
        </SettingRow>
      </SettingGroup>

      <LocalApiSettings />

      {files && <FileLocations />}

      {data && <DataSettings host={data} />}
    </div>
  )
}
