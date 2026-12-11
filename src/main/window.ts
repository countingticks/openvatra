// The app window: opened where the user left it (kept on-screen), and its position saved as it moves.
import { app, BrowserWindow, screen } from 'electron'
import { join } from 'path'
import icon from '../../resources/icon.png?asset'
import { ipcChannels } from '../shared/ipc'
import { windowMinSize } from '../shared/settings'
import { debounce } from './debounce'
import { log } from './logger'
import type { SettingsStore } from './settingsStore'
import { followThemeBackground, windowBackground } from './theme'
import { safeWindowBounds } from './windowBounds'

/** How long the window must be still before its position is saved; a drag fires many move events. */
const saveBoundsDelayMs = 500

/** `show: false` keeps the window hidden (started at login: only the tray icon appears). */
/** e2e runs only: windows show without being activated, so a local test run never takes the developer's focus. */
export function isE2eRun(): boolean {
  return !app.isPackaged && process.env['OPENVATRA_E2E'] === '1'
}

export function showWindow(window: BrowserWindow): void {
  if (isE2eRun()) window.showInactive()
  else window.show()
}

export function createMainWindow(appUrl: string, store: SettingsStore, show: boolean): BrowserWindow {
  // Displays are read now, not when the bounds were saved: monitors may have changed since.
  const bounds = safeWindowBounds(
    store.get().window,
    screen.getAllDisplays().map((display) => display.workArea),
    screen.getPrimaryDisplay().workArea
  )

  const window = new BrowserWindow({
    ...bounds,
    minWidth: windowMinSize.width,
    minHeight: windowMinSize.height,
    title: 'OpenVatra',
    show: false,
    autoHideMenuBar: true,
    // No Windows caption: the UI draws its own title bar and window buttons. Resize borders, the shadow and
    // Aero Snap (drag to a screen edge) stay.
    titleBarStyle: 'hidden',
    backgroundColor: windowBackground(),
    icon,
    // Security baseline (AGENTS.md): the UI runs like an untrusted web page. It has no Node.js access, lives in
    // its own isolated JavaScript world, and the preload that bridges to it is sandboxed too.
    webPreferences: {
      preload: join(__dirname, '../preload/index.js'),
      sandbox: true,
      contextIsolation: true,
      nodeIntegration: false
    }
  })

  rememberBounds(window, store)
  followThemeBackground(window)
  // The UI's maximize button shows Maximize or Restore. Maximizing can also happen without it (double-click on
  // the title bar, dragging to the top edge), so main tells the UI whenever the state changes.
  const sendMaximized = (): void =>
    window.webContents.send(ipcChannels.windowMaximizedChanged, window.isMaximized())
  window.on('maximize', sendMaximized)
  window.on('unmaximize', sendMaximized)
  // The page can't write files, so its errors would only reach DevTools. Copy them into main.log, where a bug
  // report can find them. Errors only: warnings and info would bury the log.
  window.webContents.on('console-message', ({ level, message, sourceId, lineNumber }) => {
    if (level === 'error') log.error(`Page: ${message} (${sourceId}:${lineNumber})`)
  })
  // Hidden or not, the page loads now, so opening it from the tray later is instant.
  if (show) window.on('ready-to-show', () => showWindow(window))

  void window.loadURL(appUrl)
  return window
}

/**
 * Closing the window hides it to the tray while `shouldHide()` says so: false during a real quit (tray menu,
 * Windows shutdown) and when the user chose "Quit OpenVatra" for closing. Then the close goes through, and with
 * the last window gone Electron quits the app.
 */
export function hideOnClose(window: BrowserWindow, shouldHide: () => boolean, onHidden: () => void): void {
  window.on('close', (event) => {
    if (!shouldHide()) return
    event.preventDefault()
    window.hide()
    onHidden()
  })
}

function rememberBounds(window: BrowserWindow, store: SettingsStore): void {
  const saveBounds = debounce(() => {
    // Normal bounds: the size it returns to from maximized, so a maximized window doesn't save as the full screen.
    store
      .setWindowBounds(window.getNormalBounds())
      .catch((error) => log.warn('Window position could not be saved', error))
  }, saveBoundsDelayMs)

  window.on('move', saveBounds)
  window.on('resize', saveBounds)
  // Closing within the delay would lose the last move; save it now, while the window still exists.
  window.on('close', () => saveBounds.flush())
}
