import type { CoreState } from '@shared/core'
import type { ApiKeyAction, AppWindowApi, BrowserApi, DataApi, FilesApi, SettingsApi } from '@shared/ipc'

/** A small string store; `set(key, null)` removes the key. */
export interface PlatformStorage {
  get(key: string): string | null
  set(key: string, value: string | null): void
}

/** Everything the UI needs from the host it runs in. The desktop shell fills all of it; a host may leave out the optional parts. */
export interface Platform {
  kind: 'desktop' | 'web'
  /** How to reach core, and changes to it. restart/openLog/openCoreLog: desktop only. */
  core: {
    state(): Promise<CoreState>
    onState(callback: (state: CoreState) => void): () => void
    restart?(): Promise<void>
    openLog?(): Promise<void>
    openCoreLog?(): Promise<void>
  }
  /** The host's own preferences (desktop: settings.json through main). */
  prefs: SettingsApi
  /** Small per-window values that survive a restart, like drafts; not settings. */
  storage: PlatformStorage
  /** Desktop only: our own title bar buttons and the Edit commands. */
  window?: AppWindowApi
  /** Desktop only: pickers and opening folders. */
  files?: FilesApi
  /** Desktop only: web pages in the window. */
  browser?: BrowserApi
  /** Desktop only: backup, restore and import. */
  data?: DataApi
  /** Desktop only. */
  quit?(): Promise<void>
  /** Desktop only. */
  apiKey?(action: ApiKeyAction): Promise<string>
}
