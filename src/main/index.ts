import { app, Menu, net, session, WebContentsView } from 'electron'
import { rm } from 'fs/promises'
import { join } from 'path'
import { pathToFileURL } from 'url'
import { electronApp, is } from '@electron-toolkit/utils'
import { ipcChannels } from '../shared/ipc'
import { defaultSettingsFile, type SettingsFile } from '../shared/settings'
import { applyStartWithWindows, wasStartedAtLogin } from './autostart'
import { createPages, pagePreferences, type Pages } from './browser/pages'
import { type BrowserSession, createBrowserSession } from './browser/session'
import { readWebFile } from './browser/webFile'
import { createChatExport } from './core/chatExport'
import { createLocalApiKey } from './core/localApiKey'
import { createConfigClient } from './core/configClient'
import { createDataClient } from './core/dataClient'
import { createHost, type Host } from './core/host'
import { createRelayClient } from './core/relayClient'
import { createSources } from './core/sources'
import { registerIpc } from './ipc'
import { log, logsFolder, setUpLogging } from './logger'
import { startPerfLog } from './perfLog'
import { applySecurityPolicy } from './security'
import { loadSettings, logLoadOutcome } from './settings'
import { createSettingsService } from './settingsService'
import { createSettingsStore } from './settingsStore'
import { applyTheme } from './theme'
import { type AppTray, createTray } from './tray'
import { devServerOrigin, isAppUrl } from './urlPolicy'
import { type AppWindow, createMainWindow, hideOnClose, isE2eRun, showWindow } from './window'

// The only URL the app window may show: the dev server while developing, the bundled index.html otherwise.
const appUrl =
  is.dev && process.env['ELECTRON_RENDERER_URL']
    ? process.env['ELECTRON_RENDERER_URL']
    : pathToFileURL(join(__dirname, '../renderer/index.html')).href

// Packaged: shipped beside app.asar (electron-builder extraResources). Development: built by `npm run build:core`.
function coreExePath(): string {
  return app.isPackaged
    ? join(process.resourcesPath, 'core', 'core.exe')
    : join(app.getAppPath(), 'resources', 'core', 'core.exe')
}

/** Core's data folder, next to settings.json, so one folder holds the user's data. */
function dataDir(): string {
  return join(app.getPath('userData'), 'data')
}

/** A folder for large files Windows can rebuild, so not in userData. */
function localDir(name: string): string {
  // e2e cores must never update or clean the developer's real folders: each run gets its profile's own.
  if (!app.isPackaged && process.env['OPENVATRA_E2E'] === '1') return join(app.getPath('userData'), name)
  return join(process.env['LOCALAPPDATA'] ?? join(app.getPath('home'), 'AppData', 'Local'), 'OpenVatra', name)
}

/** Where llama.cpp engines downloaded later live. */
function enginesDir(): string {
  return localDir('engines')
}

/** Where core keeps the chats' prompt caches. */
function promptCacheDir(): string {
  return localDir('kv')
}

/** The folder holding llama-server.exe: `<resources>/llama` installed, `resources/llama/bin` in development. */
function bundledLlamaDir(): string {
  return app.isPackaged
    ? join(process.resourcesPath, 'llama')
    : join(app.getAppPath(), 'resources', 'llama', 'bin')
}

/** The pin file: beside the exe's folder in development (it is not inside bin/), inside it once installed. */
function llamaManifestPath(): string {
  return app.isPackaged
    ? join(process.resourcesPath, 'llama', 'llama.json')
    : join(app.getAppPath(), 'resources', 'llama', 'llama.json')
}

/** The bundled Tesseract: bin/ and tessdata/ lie side by side in the repo and in the installed app. */
function tesseractDir(): string {
  return app.isPackaged
    ? join(process.resourcesPath, 'tesseract')
    : join(app.getAppPath(), 'resources', 'tesseract')
}

// core learns which CUDA build is pinned from the same llama.json the bundled build is checked against.
// The order is fixed: these arguments are part of the fingerprint a running core is compared with.
function coreArgs(): string[] {
  const args = [
    '--llama-manifest',
    llamaManifestPath(),
    '--engines-dir',
    enginesDir(),
    '--cache-dir',
    promptCacheDir(),
    // Core resolves the default llama-server from it when no path is chosen.
    '--llama-dir',
    bundledLlamaDir(),
    // Core reads scanned pages with it.
    '--tesseract-dir',
    tesseractDir(),
    // Chats, attachments and documents: next to settings.json, so one folder holds the user's data.
    '--data-dir',
    dataDir()
  ]
  // Test seam: a catalog file that may name a local server. Never reachable in an installed app.
  const file = process.env['OPENVATRA_TEST_CATALOG']
  if (!app.isPackaged && process.env['OPENVATRA_E2E'] === '1' && file) args.push('--test-catalog', file)
  // The same for Hugging Face: a local server plays huggingface.co (the e2e search and download of a quant).
  const hfBase = process.env['OPENVATRA_TEST_HF']
  if (!app.isPackaged && process.env['OPENVATRA_E2E'] === '1' && hfBase) args.push('--hf-base', hfBase)
  // And for web search: a local server plays Brave and serves the pages it lists.
  const searchBase = process.env['OPENVATRA_TEST_SEARCH']
  if (!app.isPackaged && process.env['OPENVATRA_E2E'] === '1' && searchBase) {
    args.push('--search-base', searchBase)
  }
  // And for the side panel's pages: local servers play web sites, by names the relay takes for public ones.
  const sites = process.env['OPENVATRA_TEST_SITES']
  if (!app.isPackaged && process.env['OPENVATRA_E2E'] === '1' && sites) args.push('--browser-sites', sites)
  // A file:// page sends no Origin, so only the dev server's origin needs allowing.
  const origin = devServerOrigin(appUrl)
  if (origin) args.push('--origin', origin)
  return args
}

// e2e runs only: core exits with the Electron that started it, so a killed test leaves no core behind.
// Not part of the fingerprint.
function coreLaunchOnlyArgs(): string[] {
  const e2e = !app.isPackaged && process.env['OPENVATRA_E2E'] === '1'
  if (!e2e || process.env['OPENVATRA_E2E_KEEP_CORE'] === '1') return []
  return ['--parent-pid', String(process.pid)]
}

let mainWindow: AppWindow | null = null
let tray: AppTray | null = null
let core: Host | null = null
/** The side panel's web pages, while there is a window to show them in. */
let pages: Pages | null = null

// Set by 'before-quit'. Until then, closing the window only hides it to the tray.
let quitting = false

/** Brings the window back: from the tray, or when OpenVatra is started a second time. */
function focusMainWindow(): void {
  if (!mainWindow) return
  const { window, contents } = mainWindow
  if (window.isMinimized()) window.restore()
  showWindow(window)
  if (isE2eRun()) return
  window.focus()
  // The window's focus alone doesn't reach the page, and typing would go nowhere.
  contents.focus()
}

/** Settings are read before the first window, which will need them (theme, size). */
async function loadSettingsAtStartup(filePath: string): Promise<SettingsFile> {
  try {
    const { settings, outcome } = await loadSettings(filePath)
    logLoadOutcome(log, filePath, outcome)
    return settings
  } catch (error) {
    // e.g. the bad file couldn't be renamed to .bak. Defaults still apply; settings never stop the app.
    log.error(`Settings could not be loaded from ${filePath}; using defaults`, error)
    return structuredClone(defaultSettingsFile)
  }
}

/**
 * What web pages kept on disk, while it isn't to be kept: Electron leaves files behind when it clears a session, and
 * a crash can leave cookies. Only before that session is made.
 */
async function deleteKeptPageData(): Promise<void> {
  try {
    await rm(join(app.getPath('userData'), 'Partitions', 'browser'), { recursive: true, force: true })
  } catch {
    log.warn('What web pages had stored could not be deleted')
  }
}

function start(): void {
  setUpLogging()
  // Core's default models folder is under the home folder: an e2e run must start without the developer's own models.
  if (isE2eRun()) process.env['USERPROFILE'] = app.getPath('userData')
  log.info(`OpenVatra ${app.getVersion()} starting`)

  app.on('second-instance', focusMainWindow)
  app.on('before-quit', () => (quitting = true))

  app.whenReady().then(async () => {
    electronApp.setAppUserModelId('com.countingticks.openvatra')

    let browserSession: BrowserSession | null = null
    // Before any window exists, so every window and web view is guarded from its first moment.
    applySecurityPolicy(
      appUrl,
      () => {
        const state = core?.state()
        return state?.status === 'ready' ? state.port : undefined
      },
      // A view's session is set before it is announced, so a page is known from its first moment too.
      (contents) => browserSession?.owns(contents.session) ?? false
    )

    // Core's answers aren't cached; versions before 2026-12-26 left the text of chats there, deleted ones too.
    void session.defaultSession
      .clearCache()
      .catch((error: unknown) => log.warn('Could not clear the cache', error))

    // No Electron menu: the app draws its own (≡ in the title bar), and Alt must reach it instead of revealing a
    // hidden native menu bar. Editing shortcuts (Ctrl+C/V/Z…) are handled by Chromium itself, menu or not.
    Menu.setApplicationMenu(null)

    const settingsPath = join(app.getPath('userData'), 'settings.json')
    const store = createSettingsStore(settingsPath, await loadSettingsAtStartup(settingsPath))
    // Created (not started) before the IPC handlers, which need it; started after the window, which never waits for
    // core. Every state change is pushed to the window (nothing to push to before it exists or after it closed).
    const request = (path: string, init?: RequestInit): Promise<Response> =>
      core?.request(path, init) ?? Promise.reject(new Error('core is not running'))
    const configClient = createConfigClient(request)
    const settings = createSettingsService(store)
    const sendToWindow = (channel: string, value: unknown): void => {
      if (mainWindow && !mainWindow.contents.isDestroyed()) mainWindow.contents.send(channel, value)
    }
    // Every change, wherever it came from, reaches the window.
    settings.onChange((value) => sendToWindow(ipcChannels.settingsChanged, value))
    const { keepCookies } = store.get().browser
    if (keepCookies === 'quit') await deleteKeptPageData()
    const pageSession = createBrowserSession({
      keep: keepCookies,
      // Without `persist:` it lives in memory and is gone at quit.
      makeSession: (keep) => session.fromPartition(keep === 'clear' ? 'persist:browser' : 'browser'),
      relay: createRelayClient(request),
      userAgent: session.defaultSession.getUserAgent(),
      onFile: (contentsId, file) => pages?.fileAnswered(contentsId, file)
    })
    browserSession = pageSession
    // The relay asks for its password this way. A site that asks for one gets an empty answer, which cancels.
    app.on('login', (event, _contents, { firstAuthAttempt }, info, callback) => {
      event.preventDefault()
      const answer = pageSession.signIn(info, firstAuthAttempt)
      if (answer) callback(answer.user, answer.password)
      else callback()
    })
    core = createHost({
      exePath: coreExePath(),
      args: coreArgs(),
      launchOnlyArgs: coreLaunchOnlyArgs(),
      dataDir: dataDir(),
      logsDir: logsFolder(),
      onState: (state) => {
        // The relay went with the core that had it.
        if (state.status !== 'ready') pageSession.forget()
        sendToWindow(ipcChannels.coreStateChanged, state)
      },
      log
    })
    // Before the window, so the UI's first request always finds a handler.
    registerIpc({
      settings,
      appUrl,
      appWindow: () => mainWindow,
      locations: { settingsFile: settingsPath, logsFolder: logsFolder() },
      // Where core keeps them; the window never learns the path.
      promptsFolder: join(dataDir(), 'prompts'),
      config: configClient,
      core: { state: core.state, restart: core.restart },
      chats: createChatExport(request),
      apiKey: createLocalApiKey(request),
      sources: createSources(request),
      data: createDataClient(request),
      browser: () => pages
    })

    // At startup too, so the Run entry points at this install even if the app moved since it was written.
    applyStartWithWindows(store.get().startWithWindows)
    // Before the window, so its first frame already has the right colours.
    applyTheme(store.get().theme)
    store.onChange((settings, previous) => {
      if (settings.startWithWindows !== previous.startWithWindows)
        applyStartWithWindows(settings.startWithWindows)
      if (settings.theme !== previous.theme) applyTheme(settings.theme)
      const { keepCookies } = settings.browser
      if (keepCookies !== previous.browser.keepCookies) {
        const changed = pages?.keepCookies(keepCookies) ?? pageSession.use(keepCookies)
        changed.catch(() => log.warn('The cookies of web pages could not all be moved'))
      }
    })

    mainWindow = createMainWindow(appUrl, store, !wasStartedAtLogin(process.argv))
    const { window, contents } = mainWindow
    pages = createPages({
      appWindow: mainWindow,
      session: pageSession,
      makeView: () => new WebContentsView({ webPreferences: pagePreferences(pageSession.session) }),
      readFile: (file, signal) => {
        const from = pageSession.session
        const request = net.request({
          url: file.url,
          session: from,
          credentials: 'include',
          headers: { 'User-Agent': from.getUserAgent() }
        })
        return readWebFile(file, { request, signIn: pageSession.signIn, signal })
      },
      onState: (state) => sendToWindow(ipcChannels.browserState, state),
      onNewTab: (opened) => sendToWindow(ipcChannels.browserNewTab, opened),
      onShortcut: (keys) => sendToWindow(ipcChannels.browserShortcut, keys),
      quiet: isE2eRun()
    })
    // A reloaded window numbers its tabs from the start again. A link to elsewhere starts loading too, before the
    // guards stop it, and must not end the pages.
    contents.on('did-start-navigation', ({ url, isMainFrame, isSameDocument }) => {
      if (isMainFrame && !isSameDocument && isAppUrl(url, appUrl)) pages?.closeAll()
    })
    // Before core.start(): the listener must exist before the first load finishes.
    const stopPerfLog = startPerfLog({
      env: process.env,
      page: {
        run: (code) => contents.executeJavaScript(code),
        onLoad: (listener) => contents.on('did-finish-load', listener),
        isDestroyed: () => contents.isDestroyed()
      },
      appMetrics: () => app.getAppMetrics(),
      log
    })
    window.on('closed', () => {
      mainWindow = null
      pages?.closeAll()
      pages = null
      stopPerfLog()
    })

    core.start()

    tray = createTray({ open: focusMainWindow, quit: () => app.quit() })
    hideOnClose(
      window,
      () => !quitting && store.get().closeAction === 'tray',
      () => {
        if (store.get().closeToTrayNoticeShown) return
        tray?.notify(
          'OpenVatra is still running',
          'Open it again or quit from the tray icon. To quit when you close the window, see Settings → General.'
        )
        void store
          .markCloseToTrayNoticeShown()
          .catch((error) => log.warn('Close-to-tray notice flag could not be saved', error))
      }
    )

    // Electron exits without waiting for file writes, so the quit pauses until pending saves (like the window
    // position saved on close) have finished. Then exit(), not quit(): will-quit is the last step, and a second
    // quit() from inside it is ignored, which left the process running.
    app.once('will-quit', (event) => {
      event.preventDefault()
      // core gets up to 8 s to shut down; the pending saves finish in the meantime.
      // exit() doesn't promise to write the kept cookies either.
      const saved = pageSession.save().catch(() => log.warn('The cookies of web pages could not be saved'))
      void Promise.all([store.whenIdle(), core?.stop(), saved]).finally(() => app.exit())
    })
  })
}

// Entry point. One OpenVatra at a time: a second copy would fight the first over settings and the local AI
// services' ports, so a second launch hands over to the first ('second-instance' above) and exits right away.
if (!app.requestSingleInstanceLock()) {
  app.quit()
} else {
  start()
}
