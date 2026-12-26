// A desktop-shaped Platform made of mocks: what the UI gets from its host, with a way to play the host's pushes.
import { vi, type Mock } from 'vitest'
import type { CoreState } from '../../src/shared/core'
import type { AppShortcut, NewTab, PageState } from '../../src/shared/browser'
import type {
  AppWindowApi,
  BrowserApi,
  DataApi,
  FileLocations,
  FilesApi,
  SettingsApi
} from '../../src/shared/ipc'
import { applyPatch, defaultSettings, type Settings } from '../../src/shared/settings'
import type { Platform } from '@app/platform/platform'

export const exampleLocations: FileLocations = {
  settingsFile: 'C:\\Users\\ana\\AppData\\Roaming\\OpenVatra\\settings.json',
  logsFolder: 'C:\\Users\\ana\\AppData\\Roaming\\OpenVatra\\logs'
}

export type OptionalMember =
  'window' | 'files' | 'browser' | 'data' | 'quit' | 'apiKey' | 'restart' | 'openLog' | 'openCoreLog'

export interface FakePlatformOptions {
  /** What core.state() answers; omitted: it never answers until core.answer() (store-only tests stay offline). */
  coreState?: CoreState
  /** What prefs hold at the start; default defaultSettings. */
  settings?: Settings
  /** What window.isMaximized() answers; default false. */
  maximized?: boolean
  /** Members left out, to test a host without them. */
  omit?: readonly OptionalMember[]
  /** What storage holds at the start. */
  storage?: Record<string, string>
}

export interface FakePlatform {
  platform: Platform
  prefs: {
    get: Mock<SettingsApi['get']>
    update: Mock<SettingsApi['update']>
    /** Plays main's settings:changed push; also becomes what get/update start from. */
    emit(settings: Settings): void
  }
  core: {
    state: Mock<() => Promise<CoreState>>
    restart: Mock<() => Promise<void>>
    openLog: Mock<() => Promise<void>>
    openCoreLog: Mock<() => Promise<void>>
    /** Plays main's core:state push. */
    emit(state: CoreState): void
    /** Resolves a state() call that is still pending (only when coreState was omitted). */
    answer(state: CoreState): void
  }
  window: {
    minimize: Mock<AppWindowApi['minimize']>
    toggleMaximize: Mock<AppWindowApi['toggleMaximize']>
    close: Mock<AppWindowApi['close']>
    isMaximized: Mock<AppWindowApi['isMaximized']>
    edit: Mock<AppWindowApi['edit']>
    emitMaximized(maximized: boolean): void
    /** How many onMaximizedChange subscribers are live. */
    listeners(): number
  }
  files: {
    locations: Mock<FilesApi['locations']>
    openFolder: Mock<FilesApi['openFolder']>
    pick: Mock<FilesApi['pick']>
    exportChat: Mock<FilesApi['exportChat']>
    linkSource: Mock<FilesApi['linkSource']>
    openFile: Mock<FilesApi['openFile']>
    openInOwnApp: Mock<FilesApi['openInOwnApp']>
    showInFolder: Mock<FilesApi['showInFolder']>
  }
  browser: {
    open: Mock<BrowserApi['open']>
    place: Mock<BrowserApi['place']>
    hide: Mock<BrowserApi['hide']>
    cover: Mock<BrowserApi['cover']>
    audible: Mock<BrowserApi['audible']>
    close: Mock<BrowserApi['close']>
    back: Mock<BrowserApi['back']>
    forward: Mock<BrowserApi['forward']>
    reload: Mock<BrowserApi['reload']>
    stop: Mock<BrowserApi['stop']>
    openInBrowser: Mock<BrowserApi['openInBrowser']>
    readFile: Mock<BrowserApi['readFile']>
    saveScreenshot: Mock<BrowserApi['saveScreenshot']>
    setMuted: Mock<BrowserApi['setMuted']>
    setZoom: Mock<BrowserApi['setZoom']>
    setViewport: Mock<BrowserApi['setViewport']>
    clearData: Mock<BrowserApi['clearData']>
    /** These play main's pushes. */
    emitState(state: PageState): void
    emitNewTab(opened: NewTab): void
    emitShortcut(keys: AppShortcut): void
  }
  data: {
    backup: Mock<DataApi['backup']>
    chooseRestore: Mock<DataApi['chooseRestore']>
    confirmRestore: Mock<DataApi['confirmRestore']>
    undoRestore: Mock<DataApi['undoRestore']>
    importChats: Mock<DataApi['importChats']>
  }
  quit: Mock<() => Promise<void>>
  apiKey: Mock<NonNullable<Platform['apiKey']>>
  /** A Map-backed storage: `values` is what it holds now. */
  storage: {
    values: Map<string, string>
    get: Mock<(key: string) => string | null>
    set: Mock<(key: string, value: string | null) => void>
  }
}

function subscribers<T>(): {
  add(callback: (value: T) => void): () => void
  emit(value: T): void
  size(): number
} {
  const callbacks = new Set<(value: T) => void>()
  return {
    add: (callback) => {
      callbacks.add(callback)
      return () => callbacks.delete(callback)
    },
    emit: (value) => callbacks.forEach((callback) => callback(value)),
    size: () => callbacks.size
  }
}

export function fakePlatform(options: FakePlatformOptions = {}): FakePlatform {
  const omit = new Set(options.omit ?? [])
  let current: Settings = options.settings ?? defaultSettings

  const settingsPushes = subscribers<Settings>()
  const prefs: FakePlatform['prefs'] = {
    get: vi.fn<SettingsApi['get']>(async () => current),
    update: vi.fn<SettingsApi['update']>(async (patch) => (current = applyPatch(current, patch))),
    emit: (settings) => {
      current = settings
      settingsPushes.emit(settings)
    }
  }

  const statePushes = subscribers<CoreState>()
  const pending: Array<(state: CoreState) => void> = []
  const { coreState } = options
  const core: FakePlatform['core'] = {
    state: vi.fn<() => Promise<CoreState>>(() =>
      coreState ? Promise.resolve(coreState) : new Promise((resolve) => pending.push(resolve))
    ),
    restart: vi.fn<() => Promise<void>>().mockResolvedValue(undefined),
    openLog: vi.fn<() => Promise<void>>().mockResolvedValue(undefined),
    openCoreLog: vi.fn<() => Promise<void>>().mockResolvedValue(undefined),
    emit: (state) => statePushes.emit(state),
    answer: (state) => pending.splice(0).forEach((resolve) => resolve(state))
  }

  const maximizedPushes = subscribers<boolean>()
  const windowFake: FakePlatform['window'] = {
    minimize: vi.fn<AppWindowApi['minimize']>().mockResolvedValue(undefined),
    toggleMaximize: vi.fn<AppWindowApi['toggleMaximize']>().mockResolvedValue(undefined),
    close: vi.fn<AppWindowApi['close']>().mockResolvedValue(undefined),
    isMaximized: vi.fn<AppWindowApi['isMaximized']>().mockResolvedValue(options.maximized ?? false),
    edit: vi.fn<AppWindowApi['edit']>().mockResolvedValue(undefined),
    emitMaximized: (maximized) => maximizedPushes.emit(maximized),
    listeners: () => maximizedPushes.size()
  }

  const files: FakePlatform['files'] = {
    locations: vi.fn<FilesApi['locations']>().mockResolvedValue(exampleLocations),
    openFolder: vi.fn<FilesApi['openFolder']>().mockResolvedValue(undefined),
    pick: vi.fn<FilesApi['pick']>().mockResolvedValue(false),
    exportChat: vi.fn<FilesApi['exportChat']>().mockResolvedValue(false),
    linkSource: vi.fn<FilesApi['linkSource']>().mockResolvedValue(true),
    openFile: vi.fn<FilesApi['openFile']>().mockResolvedValue(null),
    openInOwnApp: vi.fn<FilesApi['openInOwnApp']>().mockResolvedValue(undefined),
    showInFolder: vi.fn<FilesApi['showInFolder']>().mockResolvedValue(undefined)
  }

  const pageStates = subscribers<PageState>()
  const newTabs = subscribers<NewTab>()
  const shortcuts = subscribers<AppShortcut>()
  const pageCalls = {
    open: vi.fn<BrowserApi['open']>().mockResolvedValue(undefined),
    place: vi.fn<BrowserApi['place']>().mockResolvedValue(undefined),
    hide: vi.fn<BrowserApi['hide']>().mockResolvedValue(undefined),
    cover: vi.fn<BrowserApi['cover']>().mockResolvedValue(undefined),
    audible: vi.fn<BrowserApi['audible']>().mockResolvedValue(undefined),
    close: vi.fn<BrowserApi['close']>().mockResolvedValue(undefined),
    back: vi.fn<BrowserApi['back']>().mockResolvedValue(undefined),
    forward: vi.fn<BrowserApi['forward']>().mockResolvedValue(undefined),
    reload: vi.fn<BrowserApi['reload']>().mockResolvedValue(undefined),
    stop: vi.fn<BrowserApi['stop']>().mockResolvedValue(undefined),
    openInBrowser: vi.fn<BrowserApi['openInBrowser']>().mockResolvedValue(undefined),
    readFile: vi.fn<BrowserApi['readFile']>().mockRejectedValue(new Error('no file')),
    saveScreenshot: vi.fn<BrowserApi['saveScreenshot']>().mockResolvedValue(true),
    setMuted: vi.fn<BrowserApi['setMuted']>().mockResolvedValue(undefined),
    setZoom: vi.fn<BrowserApi['setZoom']>().mockResolvedValue(undefined),
    setViewport: vi.fn<BrowserApi['setViewport']>().mockResolvedValue(undefined),
    clearData: vi.fn<BrowserApi['clearData']>().mockResolvedValue(undefined)
  }
  const browser: FakePlatform['browser'] = {
    ...pageCalls,
    emitState: pageStates.emit,
    emitNewTab: newTabs.emit,
    emitShortcut: shortcuts.emit
  }

  const data: FakePlatform['data'] = {
    backup: vi.fn<DataApi['backup']>().mockResolvedValue(false),
    chooseRestore: vi.fn<DataApi['chooseRestore']>().mockResolvedValue(false),
    confirmRestore: vi.fn<DataApi['confirmRestore']>().mockResolvedValue(undefined),
    undoRestore: vi.fn<DataApi['undoRestore']>().mockResolvedValue(undefined),
    importChats: vi.fn<DataApi['importChats']>().mockResolvedValue(false)
  }

  const quit = vi.fn<() => Promise<void>>().mockResolvedValue(undefined)
  const apiKey = vi.fn<NonNullable<Platform['apiKey']>>().mockResolvedValue('ov-' + 'a'.repeat(64))

  const values = new Map<string, string>(Object.entries(options.storage ?? {}))
  const storage: FakePlatform['storage'] = {
    values,
    get: vi.fn((key: string) => values.get(key) ?? null),
    set: vi.fn((key: string, value: string | null) => {
      if (value === null) values.delete(key)
      else values.set(key, value)
    })
  }

  const platform: Platform = {
    kind: 'desktop',
    core: {
      state: core.state,
      onState: statePushes.add,
      ...(omit.has('restart') ? {} : { restart: core.restart }),
      ...(omit.has('openLog') ? {} : { openLog: core.openLog }),
      ...(omit.has('openCoreLog') ? {} : { openCoreLog: core.openCoreLog })
    },
    prefs: { get: prefs.get, update: prefs.update, onChange: settingsPushes.add },
    storage: { get: storage.get, set: storage.set },
    ...(omit.has('window')
      ? {}
      : {
          window: {
            minimize: windowFake.minimize,
            toggleMaximize: windowFake.toggleMaximize,
            close: windowFake.close,
            isMaximized: windowFake.isMaximized,
            edit: windowFake.edit,
            onMaximizedChange: maximizedPushes.add
          }
        }),
    ...(omit.has('files') ? {} : { files }),
    ...(omit.has('browser')
      ? {}
      : {
          browser: {
            ...pageCalls,
            onState: pageStates.add,
            onNewTab: newTabs.add,
            onShortcut: shortcuts.add
          }
        }),
    ...(omit.has('data') ? {} : { data }),
    ...(omit.has('quit') ? {} : { quit }),
    ...(omit.has('apiKey') ? {} : { apiKey })
  }

  return { platform, prefs, core, window: windowFake, files, browser, data, quit, apiKey, storage }
}
