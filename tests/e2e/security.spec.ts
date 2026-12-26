import { createServer } from 'http'
import type { AddressInfo } from 'net'
import { _electron as electron, expect, test, type ElectronApplication, type Page } from '@playwright/test'
import { appArgs, createUserDataDir, removeUserDataDir } from './testProfile'

let app: ElectronApplication
let mainWindow: Page
let userDataDir: string

type Recorder = typeof globalThis & { openedExternally: string[] }

test.beforeAll(async () => {
  userDataDir = await createUserDataDir()
  app = await electron.launch({ args: appArgs(userDataDir) })
  mainWindow = await app.firstWindow()

  // Test double: record what would open in the user's browser instead of really opening it.
  await app.evaluate(({ shell }) => {
    const recorder = globalThis as Recorder
    recorder.openedExternally = []
    shell.openExternal = async (url: string): Promise<void> => {
      recorder.openedExternally.push(url)
    }
  })
})

async function openedExternally(): Promise<string[]> {
  return app.evaluate(() => (globalThis as Recorder).openedExternally)
}

/** Adds a link to the page and clicks it, like a user clicking a link inside a chat message. */
async function clickLink(href: string): Promise<void> {
  await mainWindow.evaluate((url) => {
    const link = document.createElement('a')
    link.href = url
    link.textContent = 'test link'
    document.body.append(link)
    link.click()
    link.remove()
  }, href)
}

test.afterAll(async () => {
  await app.close()
  await removeUserDataDir(userDataDir)
})

test('the window runs sandboxed and isolated, without Node integration', async () => {
  const prefs = await app.evaluate(({ webContents }) => {
    // getLastWebPreferences() is internal to Electron (not in its typings) but reports the settings the page
    // actually runs with, which is exactly what this test needs to prove. Test-only; never use it in the app.
    type Prefs = { sandbox?: boolean; contextIsolation?: boolean; nodeIntegration?: boolean }
    const contents = webContents.getAllWebContents()[0] as unknown as {
      getLastWebPreferences(): Prefs | null
    }
    const p = contents.getLastWebPreferences()
    return { sandbox: p?.sandbox, contextIsolation: p?.contextIsolation, nodeIntegration: p?.nodeIntegration }
  })

  expect(prefs).toEqual({ sandbox: true, contextIsolation: true, nodeIntegration: false })
})

test('the page cannot reach Node.js or raw Electron APIs', async () => {
  const reachable = await mainWindow.evaluate(() => {
    const w = window as unknown as Record<string, unknown>
    return {
      require: typeof w.require,
      process: typeof w.process,
      module: typeof w.module,
      electron: typeof w.electron
    }
  })

  expect(reachable).toEqual({
    require: 'undefined',
    process: 'undefined',
    module: 'undefined',
    electron: 'undefined'
  })
})

test('the page gets the typed, read-only window.api', async () => {
  const runtime = await mainWindow.evaluate(() => window.api.runtime)
  const actual = await app.evaluate(() => ({
    electron: process.versions.electron,
    node: process.versions.node
  }))

  expect(runtime.platform).toBe(process.platform)
  expect(runtime.versions.electron).toBe(actual.electron)
  expect(runtime.versions.node).toBe(actual.node)

  const frozen = await mainWindow.evaluate(() => Object.isFrozen(window.api.runtime))
  expect(frozen).toBe(true)
})

test('window.api offers exactly the reviewed functions, nothing more', async () => {
  // An allow-list: anything added to the API must be added here too, on purpose.
  const shape = await mainWindow.evaluate(() => ({
    api: Object.keys(window.api).sort(),
    settings: Object.keys(window.api.settings).sort(),
    settingsFrozen: Object.isFrozen(window.api.settings),
    files: Object.keys(window.api.files).sort(),
    filesFrozen: Object.isFrozen(window.api.files),
    appWindow: Object.keys(window.api.appWindow).sort(),
    appWindowFrozen: Object.isFrozen(window.api.appWindow),
    app: Object.keys(window.api.app).sort(),
    appFrozen: Object.isFrozen(window.api.app),
    core: Object.keys(window.api.core).sort(),
    coreFrozen: Object.isFrozen(window.api.core),
    browser: Object.keys(window.api.browser).sort(),
    browserFrozen: Object.isFrozen(window.api.browser),
    data: Object.keys(window.api.data).sort(),
    dataFrozen: Object.isFrozen(window.api.data)
  }))

  expect(shape).toEqual({
    api: ['app', 'appWindow', 'browser', 'core', 'data', 'files', 'runtime', 'settings'],
    // Added in 024 (core-config): main pushes saved settings.
    settings: ['get', 'onChange', 'update'],
    settingsFrozen: true,
    // Added in T25 (approved 2026-11-02): read-only locations, and opening one of the named folders. (T56's bundledLlama/useBundledLlama went in 040: core answers them.)
    // 071 (decision 24, approved 2026-11-21) adds exportChat: the window names a chat id, main picks the path.
    // 241 (audit slice 27b, approved 2026-12-22) adds linkSource (takes the picked File, never a path), openFile (main
    // shows Windows' dialog), openInOwnApp and showInFolder (an id; core checks the file before main uses its path).
    files: [
      'exportChat',
      'linkSource',
      'locations',
      'openFile',
      'openFolder',
      'openInOwnApp',
      'pick',
      'showInFolder'
    ],
    filesFrozen: true,
    // Added in T27 (approved 2026-11-02): the window buttons, acting only on the sender's own window.
    // T28 adds edit: one of six named Edit commands, checked against an allow-list in main.
    appWindow: ['close', 'edit', 'isMaximized', 'minimize', 'onMaximizedChange', 'toggleMaximize'],
    appWindowFrozen: true,
    // Added in T28 (approved 2026-11-02): File → Quit and Ctrl+Q.
    // 222 (audit decision 101, approved 2026-12-17) adds apiKey: 'show' or 'new'; main asks core with its own token,
    // the window never sees that token.
    app: ['apiKey', 'quit'],
    appFrozen: true,
    // Added in T37: watch the models service, restart it, open its log. Never its token.
    // 218 (audit decision 90, approved 2026-12-17) adds openCoreLog: no argument, main picks core.log.
    core: ['getState', 'onState', 'openCoreLog', 'openLog', 'restart'],
    coreFrozen: true,
    // 250 (audit slice 27d, approved 2026-12-22, cover and audible on 2026-12-24): the side panel's web pages, by the
    // window's own tab numbers. Main checks every argument, and only http and https addresses are loaded.
    // 253 (27e, approved 2026-12-22): the rest of the page menu. The UI never names a path or gets a picture.
    browser: [
      'audible',
      'back',
      'clearData',
      'close',
      'cover',
      'forward',
      'hide',
      'onNewTab',
      'onShortcut',
      'onState',
      'open',
      'openInBrowser',
      'place',
      // The bytes of a file a page's address answered with: the UI names only the tab.
      'readFile',
      'reload',
      'saveScreenshot',
      'setMuted',
      'setViewport',
      'setZoom',
      'stop'
    ],
    browserFrozen: true,
    // 295 (audit decision 376, approved 2026-12-26): backup, restore and import. No call takes an argument or answers
    // with a path: main gets each from Windows' own dialog and gives it to core alone.
    data: ['backup', 'chooseRestore', 'confirmRestore', 'importChats', 'undoRestore'],
    dataFrozen: true
  })
})

test('a web link opens in the browser and the app stays on its own page', async () => {
  const appUrl = mainWindow.url()

  await clickLink('https://example.com/from-link')

  await expect.poll(openedExternally).toContain('https://example.com/from-link')
  expect(mainWindow.url()).toBe(appUrl)
})

test('window.open never creates an app window', async () => {
  const result = await mainWindow.evaluate(() => window.open('https://example.org/popup') === null)

  expect(result).toBe(true)
  await expect.poll(openedExternally).toContain('https://example.org/popup')
  expect(app.windows()).toHaveLength(1)
})

test("the page reaches core's port and no other loopback port", async () => {
  // Stands in for llama-server or any other local service the page must not reach.
  let received = 0
  const other = createServer((_request, response) => {
    received++
    response.end('reached')
  })
  await new Promise<void>((resolve) => other.listen(0, '127.0.0.1', resolve))
  try {
    const { port } = other.address() as AddressInfo
    const blocked = await mainWindow.evaluate(async (url) => {
      try {
        await fetch(url)
        return false
      } catch {
        return true
      }
    }, `http://127.0.0.1:${port}/`)
    expect(blocked).toBe(true)
    expect(received).toBe(0)
  } finally {
    await new Promise((resolve) => other.close(resolve))
  }

  await expect
    .poll(() => mainWindow.evaluate(async () => (await window.api.core.getState()).status), {
      timeout: 30_000
    })
    .toBe('ready')
  const answer = await mainWindow.evaluate(async () => {
    const state = await window.api.core.getState()
    if (state.status !== 'ready') throw new Error('core is not ready')
    const { baseUrl, token } = state.connection
    const response = await fetch(`${baseUrl}/api/version`, { headers: { Authorization: `Bearer ${token}` } })
    return { status: response.status, body: (await response.json()) as { api?: unknown } }
  })
  expect(answer.status).toBe(200)
  expect(answer.body.api).toBe(1)
})

test('links to local files or other protocols go nowhere', async () => {
  const appUrl = mainWindow.url()

  await clickLink('file:///C:/Windows/win.ini')
  await clickLink('ms-settings:privacy')

  // Give a blocked navigation time to (not) happen, then check nothing moved or opened.
  await mainWindow.waitForTimeout(500)
  expect(mainWindow.url()).toBe(appUrl)
  expect(await openedExternally()).not.toContain('file:///C:/Windows/win.ini')
  expect(await openedExternally()).not.toContain('ms-settings:privacy')
})
