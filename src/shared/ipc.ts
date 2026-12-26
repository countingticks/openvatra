// The complete API the renderer may use, exposed by the preload as `window.api`.
// This file is the trust boundary: the UI can do exactly what is listed here and nothing else.
// Keep it small; every addition must be reviewed (see AGENTS.md, "Ask first").
import type { AppShortcut, NewTab, PageRect, PageState, Viewport } from './browser'
import type { CoreState } from './core'
import type { Settings, SettingsPatch } from './settings'

/** Channel names shared by the preload (sends) and main (answers), so the two can't drift apart. */
export const ipcChannels = {
  settingsGet: 'settings:get',
  settingsUpdate: 'settings:update',
  /** Main → UI: sent with the full Settings after every saved change. */
  settingsChanged: 'settings:changed',
  filesLocations: 'files:locations',
  filesOpenFolder: 'files:open-folder',
  filesPick: 'files:pick',
  filesExportChat: 'files:export-chat',
  /** Carries (attachmentId, path, sha256): the preload reads the path, the UI never sends one. */
  filesLinkSource: 'files:link-source',
  filesOpenFile: 'files:open-file',
  filesOpenInOwnApp: 'files:open-in-own-app',
  filesShowInFolder: 'files:show-in-folder',
  windowMinimize: 'window:minimize',
  windowToggleMaximize: 'window:toggle-maximize',
  windowClose: 'window:close',
  windowIsMaximized: 'window:is-maximized',
  /** Main → UI: sent with a boolean whenever the window is maximized or restored. */
  windowMaximizedChanged: 'window:maximized-changed',
  windowEdit: 'window:edit',
  appQuit: 'app:quit',
  appApiKey: 'app:api-key',
  coreGetState: 'core:get-state',
  /** Main → UI: sent with the new CoreState on every change. */
  coreStateChanged: 'core:state-changed',
  coreRestart: 'core:restart',
  coreOpenLog: 'core:open-log',
  coreOpenCoreLog: 'core:open-core-log',
  browserOpen: 'browser:open',
  browserPlace: 'browser:place',
  browserHide: 'browser:hide',
  browserCover: 'browser:cover',
  browserAudible: 'browser:audible',
  browserClose: 'browser:close',
  browserBack: 'browser:back',
  browserForward: 'browser:forward',
  browserReload: 'browser:reload',
  browserStop: 'browser:stop',
  browserOpenInBrowser: 'browser:open-in-browser',
  browserReadFile: 'browser:read-file',
  browserSaveScreenshot: 'browser:save-screenshot',
  browserSetMuted: 'browser:set-muted',
  browserSetZoom: 'browser:set-zoom',
  browserSetViewport: 'browser:set-viewport',
  browserClearData: 'browser:clear-data',
  /** Main → UI: sent with a tab's PageState whenever it is another. */
  browserState: 'browser:state',
  /** Main → UI: a page asked for a window. */
  browserNewTab: 'browser:new-tab',
  /** Main → UI: one of the app's shortcuts was pressed in a page. */
  browserShortcut: 'browser:shortcut',
  dataBackup: 'data:backup',
  dataChooseRestore: 'data:choose-restore',
  dataConfirmRestore: 'data:confirm-restore',
  dataUndoRestore: 'data:undo-restore',
  dataImportChats: 'data:import-chats'
} as const

/** The Edit menu's commands, run by Chromium on whatever is focused in the page. */
export const editCommands = ['undo', 'redo', 'cut', 'copy', 'paste', 'selectAll'] as const
export type EditCommand = (typeof editCommands)[number]

export const apiKeyActions = ['show', 'new'] as const
export type ApiKeyAction = (typeof apiKeyActions)[number]

export interface AppApi {
  /** Quits OpenVatra (File → Quit, Ctrl+Q), whatever "Keep running when closed" says. */
  quit(): Promise<void>
  /** The local API key: 'show' the current one (core makes one if none), 'new' replaces it. Rejects when core can't answer. */
  apiKey(action: ApiKeyAction): Promise<string>
}

/** The window's own buttons, drawn by the UI because the native title bar is hidden. */
export interface AppWindowApi {
  minimize(): Promise<void>
  /** Maximizes, or restores if already maximized. */
  toggleMaximize(): Promise<void>
  /** Same as closing the window: hides to the tray or quits, per Settings → Keep running when closed. */
  close(): Promise<void>
  isMaximized(): Promise<boolean>
  /** Calls back with the new state whenever it changes (double-click on the bar, Aero Snap…); returns unsubscribe. */
  onMaximizedChange(callback: (maximized: boolean) => void): () => void
  /** Runs an Edit menu command on the page's focused element; rejects for anything not in `editCommands`. */
  edit(command: EditCommand): Promise<void>
}

/** The folders the UI may ask to open, by name. The UI never sends a path; main decides where each one is. */
export const appFolders = ['settings', 'logs', 'prompts'] as const
export type AppFolder = (typeof appFolders)[number]

export interface FileLocations {
  /** Full path of settings.json. */
  readonly settingsFile: string
  /** The folder holding main.log. */
  readonly logsFolder: string
}

/** The paths the user can choose in Settings → Models, by name. */
export const pickTargets = ['llamaServer', 'modelsDir'] as const
export type PickTarget = (typeof pickTargets)[number]

/** A file the user picked with *Open file…*; its id lasts until core stops. */
export interface OpenedFile {
  id: string
  name: string
  path: string
}

export interface FilesApi {
  /** Where the app keeps its files, to show in Settings. */
  locations(): Promise<FileLocations>
  /** Opens that folder in File Explorer; rejects if it can't. */
  openFolder(folder: AppFolder): Promise<void>
  /**
   * Shows Windows' own Open dialog for that path and saves the choice in core. The UI never sends a path:
   * core runs llama-server.exe, so only a file the user picked in the system dialog may become it. true: saved;
   * false: the user cancelled.
   */
  pick(target: PickTarget): Promise<boolean>
  /**
   * Saves the chat where the user picks in Windows' Save dialog, as Markdown or JSON by the type chosen there. The
   * window names only the chat. true: saved; false: the user cancelled.
   */
  exportChat(chatId: string): Promise<boolean>
  /** Tells core where an attached file is. The preload reads the path from the File itself. true: core stored it. */
  linkSource(attachmentId: string, file: File, sha256: string): Promise<boolean>
  /** Windows' Open dialog for one file that can be attached, images left out. null: cancelled. */
  openFile(): Promise<OpenedFile | null>
  /** Opens a PDF, Word or plain text file in the app Windows uses for it, if it is still the same file; rejects if not. */
  openInOwnApp(id: string): Promise<void>
  /** Shows the file in File Explorer, if it is still the same file; rejects if not. */
  showInFolder(id: string): Promise<void>
}

export interface RuntimeInfo {
  /** Operating system, as Node reports it (e.g. 'win32'). */
  readonly platform: string
  readonly versions: {
    readonly electron: string
    readonly chrome: string
    readonly node: string
  }
}

export interface SettingsApi {
  get(): Promise<Settings>
  /** Validates, saves, and resolves with the full new settings; rejects (and saves nothing) if invalid. */
  update(patch: SettingsPatch): Promise<Settings>
  /** Calls back with the full settings after every saved change, wherever it came from; returns unsubscribe. */
  onChange(callback: (settings: Settings) => void): () => void
}

/** The models service (core.exe). The UI can watch it and ask for a restart; it never learns the shell token. */
export interface CoreApi {
  getState(): Promise<CoreState>
  /** Calls back with every new state; returns unsubscribe. */
  onState(callback: (state: CoreState) => void): () => void
  /** Stops core and starts a fresh one; resolves once the new one is launching (watch `onState` for the result). */
  restart(): Promise<void>
  /** Opens main.log in the default app (or shows it in Explorer); rejects if it can't. */
  openLog(): Promise<void>
  /** Opens core.log (core's log, with the model servers' output) in the default app (or shows it in Explorer); rejects if it can't. */
  openCoreLog(): Promise<void>
}

/** The web pages of the side panel. `tab` is the window's own number for a tab; every call rejects a malformed argument. */
export interface BrowserApi {
  /** Loads an http or https address in the tab's page; how it goes arrives through onState. */
  open(tab: number, url: string): Promise<void>
  /** Shows this tab's page, and only this one, at this place of the window. */
  place(tab: number, rect: PageRect): Promise<void>
  hide(): Promise<void>
  /** Something of the app lies over the page. */
  cover(on: boolean): Promise<void>
  /** The tabs whose pages may be heard; all others are silent. */
  audible(tabs: readonly number[]): Promise<void>
  close(tab: number): Promise<void>
  back(tab: number): Promise<void>
  forward(tab: number): Promise<void>
  reload(tab: number): Promise<void>
  stop(tab: number): Promise<void>
  /** Opens the page's address in the default browser; rejects for a tab without a page. */
  openInBrowser(tab: number): Promise<void>
  /** The file the tab's address answered with (its failure is `file`), loaded into memory only; rejects when it can't be. */
  readFile(tab: number): Promise<ArrayBuffer>
  /** Saves what is visible of the page on screen where the user picks in Windows' Save dialog. true: saved; false: cancelled. */
  saveScreenshot(tab: number): Promise<boolean>
  setMuted(tab: number, muted: boolean): Promise<void>
  /** 1 is the page's own size. */
  setZoom(tab: number, factor: number): Promise<void>
  setViewport(tab: number, viewport: Viewport): Promise<void>
  /** Deletes what the pages of every tab stored; open pages load again. */
  clearData(): Promise<void>
  /** Each of these calls back with every push from main and returns unsubscribe. */
  onState(callback: (state: PageState) => void): () => void
  onNewTab(callback: (opened: NewTab) => void): () => void
  onShortcut(callback: (keys: AppShortcut) => void): () => void
}

/** The user's data as a whole. The window never sends or learns a path. */
export interface DataApi {
  /** Save dialog, then core writes the backup. true: started; false: cancelled. Rejects with a sentence. */
  backup(): Promise<boolean>
  /** Open dialog, then core checks the backup. Nothing is replaced yet. */
  chooseRestore(): Promise<boolean>
  /**
   * Puts the checked backup in place: core marks it and main restarts core. Resolves once core has restarted, or
   * hasn't come back: then the core state says so.
   */
  confirmRestore(): Promise<void>
  /** Goes back to the data before the last restore, the same way. */
  undoRestore(): Promise<void>
  /** Open dialog, then core imports the chats. */
  importChats(): Promise<boolean>
}

export interface Api {
  /** Static facts about the running app; safe to read, nothing to change. */
  readonly runtime: RuntimeInfo
  readonly settings: SettingsApi
  readonly files: FilesApi
  readonly appWindow: AppWindowApi
  readonly app: AppApi
  readonly core: CoreApi
  readonly browser: BrowserApi
  readonly data: DataApi
}
