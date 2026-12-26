// IPC handlers: main's side of the contract in src/shared/ipc.ts. Every request is treated as untrusted.
import type { FileLocations } from '../../shared/ipc'
import type { Pages } from '../browser/pages'
import type { ChatExport } from '../core/chatExport'
import type { ConfigClient } from '../core/configClient'
import type { DataClient } from '../core/dataClient'
import type { LocalApiKey } from '../core/localApiKey'
import type { Sources } from '../core/sources'
import type { SettingsService } from '../settingsService'
import type { AppWindow } from '../window'
import { registerAppIpc } from './app'
import { registerBrowserIpc } from './browser'
import { registerCoreIpc, type CoreControl } from './core'
import { registerDataIpc } from './data'
import { registerFilesIpc } from './files'
import { createSenderCheck } from './sender'
import { registerSettingsIpc } from './settings'
import { registerWindowIpc } from './window'

export type { CoreControl } from './core'

export interface IpcDeps {
  settings: SettingsService
  appUrl: string
  /** A function, because the handlers are registered before the window exists. */
  appWindow: () => AppWindow | null
  locations: FileLocations
  promptsFolder: string
  config: Pick<ConfigClient, 'getEngine' | 'getLlamacpp' | 'setModelPath'>
  core: CoreControl
  chats: ChatExport
  apiKey: LocalApiKey
  sources: Sources
  data: DataClient
  /** The web pages; a function for the same reason as `appWindow`. */
  browser: () => Pages | null
}

export function registerIpc(deps: IpcDeps): void {
  const sender = createSenderCheck(deps.appUrl, deps.appWindow)
  registerSettingsIpc(deps, sender)
  registerFilesIpc(deps, sender)
  registerWindowIpc(sender)
  registerAppIpc(deps, sender)
  registerCoreIpc(deps, sender)
  registerBrowserIpc(deps, sender)
  registerDataIpc(deps, sender)
}
