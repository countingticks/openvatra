// Runs in a sandbox before the UI loads. Its only job: hand the UI the API defined in src/shared/ipc.ts.
import { contextBridge, ipcRenderer, webUtils, type IpcRendererEvent } from 'electron'
import { isAppShortcut, isNewTab, isPageState } from '../shared/browser'
import { isCoreState } from '../shared/core'
import { type Api, ipcChannels } from '../shared/ipc'
import type { Settings } from '../shared/settings'

/** Where a file the user picked is; '' for a File made by script, and for anything that is no File. */
function pathOf(file: File): string {
  try {
    return webUtils.getPathForFile(file)
  } catch {
    return ''
  }
}

/** Subscribes to a push from main: no IPC event reaches the UI, and a malformed value is dropped. */
function onPush<T>(
  channel: string,
  isValid: (value: unknown) => value is T,
  callback: (value: T) => void
): () => void {
  const listener = (_event: IpcRendererEvent, value: unknown): void => {
    if (isValid(value)) callback(value)
  }
  ipcRenderer.on(channel, listener)
  return () => {
    ipcRenderer.removeListener(channel, listener)
  }
}

const api: Api = {
  runtime: Object.freeze({
    platform: process.platform,
    versions: Object.freeze({
      electron: process.versions.electron,
      chrome: process.versions.chrome,
      node: process.versions.node
    })
  }),
  // Thin wrappers: only these channels can be reached, and main validates whatever arrives on them.
  settings: Object.freeze({
    get: () => ipcRenderer.invoke(ipcChannels.settingsGet),
    update: (patch) => ipcRenderer.invoke(ipcChannels.settingsUpdate, patch),
    onChange: (callback) => {
      // Main is the only sender, as with get(): only a plain object gets through (no zod in the sandbox).
      const listener = (_event: IpcRendererEvent, settings: unknown): void => {
        if (typeof settings === 'object' && settings !== null && !Array.isArray(settings))
          callback(settings as Settings)
      }
      ipcRenderer.on(ipcChannels.settingsChanged, listener)
      return () => {
        ipcRenderer.removeListener(ipcChannels.settingsChanged, listener)
      }
    }
  }),
  files: Object.freeze({
    locations: () => ipcRenderer.invoke(ipcChannels.filesLocations),
    openFolder: (folder) => ipcRenderer.invoke(ipcChannels.filesOpenFolder, folder),
    pick: (target) => ipcRenderer.invoke(ipcChannels.filesPick, target),
    exportChat: (chatId) => ipcRenderer.invoke(ipcChannels.filesExportChat, chatId),
    // The page hands over the File, never a path, so it can only name a file the user gave it.
    linkSource: async (attachmentId, file, sha256) => {
      const path = pathOf(file)
      return path !== '' && ipcRenderer.invoke(ipcChannels.filesLinkSource, attachmentId, path, sha256)
    },
    openFile: () => ipcRenderer.invoke(ipcChannels.filesOpenFile),
    openInOwnApp: (id) => ipcRenderer.invoke(ipcChannels.filesOpenInOwnApp, id),
    showInFolder: (id) => ipcRenderer.invoke(ipcChannels.filesShowInFolder, id)
  }),
  appWindow: Object.freeze({
    minimize: () => ipcRenderer.invoke(ipcChannels.windowMinimize),
    toggleMaximize: () => ipcRenderer.invoke(ipcChannels.windowToggleMaximize),
    close: () => ipcRenderer.invoke(ipcChannels.windowClose),
    isMaximized: () => ipcRenderer.invoke(ipcChannels.windowIsMaximized),
    onMaximizedChange: (callback) => {
      // The UI gets only the boolean: handing it the IPC event would give it access to ipcRenderer's sender.
      const listener = (_event: IpcRendererEvent, maximized: unknown): void => {
        if (typeof maximized === 'boolean') callback(maximized)
      }
      ipcRenderer.on(ipcChannels.windowMaximizedChanged, listener)
      return () => {
        ipcRenderer.removeListener(ipcChannels.windowMaximizedChanged, listener)
      }
    },
    edit: (command) => ipcRenderer.invoke(ipcChannels.windowEdit, command)
  }),
  app: Object.freeze({
    quit: () => ipcRenderer.invoke(ipcChannels.appQuit),
    apiKey: (action) => ipcRenderer.invoke(ipcChannels.appApiKey, action)
  }),
  core: Object.freeze({
    getState: () => ipcRenderer.invoke(ipcChannels.coreGetState),
    onState: (callback) => {
      // Same pattern as onMaximizedChange: no IPC event reaches the UI, and a malformed value is dropped.
      const listener = (_event: IpcRendererEvent, state: unknown): void => {
        if (isCoreState(state)) callback(state)
      }
      ipcRenderer.on(ipcChannels.coreStateChanged, listener)
      return () => {
        ipcRenderer.removeListener(ipcChannels.coreStateChanged, listener)
      }
    },
    restart: () => ipcRenderer.invoke(ipcChannels.coreRestart),
    openLog: () => ipcRenderer.invoke(ipcChannels.coreOpenLog),
    openCoreLog: () => ipcRenderer.invoke(ipcChannels.coreOpenCoreLog)
  }),
  browser: Object.freeze({
    open: (tab, url) => ipcRenderer.invoke(ipcChannels.browserOpen, tab, url),
    place: (tab, rect) => ipcRenderer.invoke(ipcChannels.browserPlace, tab, rect),
    hide: () => ipcRenderer.invoke(ipcChannels.browserHide),
    cover: (on) => ipcRenderer.invoke(ipcChannels.browserCover, on),
    audible: (tabs) => ipcRenderer.invoke(ipcChannels.browserAudible, tabs),
    close: (tab) => ipcRenderer.invoke(ipcChannels.browserClose, tab),
    back: (tab) => ipcRenderer.invoke(ipcChannels.browserBack, tab),
    forward: (tab) => ipcRenderer.invoke(ipcChannels.browserForward, tab),
    reload: (tab) => ipcRenderer.invoke(ipcChannels.browserReload, tab),
    stop: (tab) => ipcRenderer.invoke(ipcChannels.browserStop, tab),
    openInBrowser: (tab) => ipcRenderer.invoke(ipcChannels.browserOpenInBrowser, tab),
    readFile: (tab) => ipcRenderer.invoke(ipcChannels.browserReadFile, tab),
    saveScreenshot: (tab) => ipcRenderer.invoke(ipcChannels.browserSaveScreenshot, tab),
    setMuted: (tab, muted) => ipcRenderer.invoke(ipcChannels.browserSetMuted, tab, muted),
    setZoom: (tab, factor) => ipcRenderer.invoke(ipcChannels.browserSetZoom, tab, factor),
    setViewport: (tab, viewport) => ipcRenderer.invoke(ipcChannels.browserSetViewport, tab, viewport),
    clearData: () => ipcRenderer.invoke(ipcChannels.browserClearData),
    onState: (callback) => onPush(ipcChannels.browserState, isPageState, callback),
    onNewTab: (callback) => onPush(ipcChannels.browserNewTab, isNewTab, callback),
    onShortcut: (callback) => onPush(ipcChannels.browserShortcut, isAppShortcut, callback)
  }),
  // No arguments: main asks Windows for every path.
  data: Object.freeze({
    backup: () => ipcRenderer.invoke(ipcChannels.dataBackup),
    chooseRestore: () => ipcRenderer.invoke(ipcChannels.dataChooseRestore),
    confirmRestore: () => ipcRenderer.invoke(ipcChannels.dataConfirmRestore),
    undoRestore: () => ipcRenderer.invoke(ipcChannels.dataUndoRestore),
    importChats: () => ipcRenderer.invoke(ipcChannels.dataImportChats)
  })
}

// contextBridge copies the object into the page's isolated world: the page can call it but can't reach
// anything behind it. There is deliberately no fallback without context isolation.
contextBridge.exposeInMainWorld('api', api)
