import { execFile } from 'child_process'
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'fs/promises'
import { tmpdir } from 'os'
import { join } from 'path'
import { promisify } from 'util'
import { _electron as electron, expect, test, type ElectronApplication, type Page } from '@playwright/test'
import { ggufHeader } from './ggufHeader'
import { appArgs, createUserDataDir, removeUserDataDir, seedCoreModels } from './testProfile'

const run = promisify(execFile)

let app: ElectronApplication
let mainWindow: Page
let userDataDir: string
let workDir: string

/** The real core.exe is started by the app; only llama-server is replaced, by the fake server from core/testdata. */
test.beforeAll(async () => {
  workDir = await mkdtemp(join(tmpdir(), 'openvatra-e2e-models-'))
  const fakeServer = join(workDir, 'fake-server.exe')
  await run('go', ['build', '-C', 'core', '-o', fakeServer, './testdata/fake-server'])
  const modelsDir = join(workDir, 'models')
  await mkdir(modelsDir)
  await writeFile(join(modelsDir, 'tiny.gguf'), ggufHeader('llama'))

  userDataDir = await createUserDataDir()

  app = await electron.launch({ args: appArgs(userDataDir) })
  mainWindow = await app.firstWindow()
  await seedCoreModels(userDataDir, { llamaServerPath: fakeServer, modelsDir })
  // The window starts before core has this test's folder and may already show the models in this PC's default
  // folder; a reload makes it ask core again, now that the folder is the test's own.
  await mainWindow.reload()
})

test.afterAll(async () => {
  await app.close().catch(() => undefined) // the test below may already have closed it
  await removeUserDataDir(userDataDir)
  await rm(workDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
})

/** The pid of the running core.exe, from its core.json: core runs detached, not as a child of the app. */
async function coreExePid(): Promise<number> {
  const text = await readFile(join(userDataDir, 'data', 'core.json'), 'utf8')
  return (JSON.parse(text) as { pid: number }).pid
}

function isRunning(pid: number): boolean {
  try {
    process.kill(pid, 0) // signal 0 only checks that the process exists
    return true
  } catch {
    return false
  }
}

type CoreStateInPage = { status: string; connection?: { baseUrl: string } }
type PageWithApi = { api: { core: { getState(): Promise<CoreStateInPage>; restart(): Promise<void> } } }

test('after a core restart the models list fills again without reloading the page', async () => {
  // Core starts detached and can take several seconds on a busy CI runner; wait for it like coreHost.spec does.
  await expect
    .poll(
      () =>
        mainWindow.evaluate(
          async () => (await (window as unknown as PageWithApi).api.core.getState()).status
        ),
      { timeout: 20_000 }
    )
    .toBe('ready')
  const modelButton = mainWindow.getByRole('button', { name: /^Model:/ })
  // The button stands in for the welcome card until the list arrives; opening it earlier loses the popover.
  await expect(modelButton).toHaveAccessibleName(/^Model: tiny,/, { timeout: 20_000 })
  await modelButton.click()
  await expect(mainWindow.getByRole('option', { name: 'tiny' })).toBeVisible()

  await mainWindow.evaluate(() => {
    ;(window as unknown as { __marker: number }).__marker = 1
  })
  const baseUrl = await mainWindow.evaluate(
    async () => (await (window as unknown as PageWithApi).api.core.getState()).connection?.baseUrl
  )
  await mainWindow.evaluate(() => (window as unknown as PageWithApi).api.core.restart())

  // A new core run has a new port and token; the window follows without a reload.
  await expect
    .poll(
      () =>
        mainWindow.evaluate(async () => {
          const state = await (window as unknown as PageWithApi).api.core.getState()
          return state.status === 'ready' ? state.connection?.baseUrl : undefined
        }),
      { timeout: 20_000 }
    )
    .not.toBe(baseUrl)
  await expect(mainWindow.getByRole('option', { name: 'tiny' })).toBeVisible()
  expect(await mainWindow.evaluate(() => (window as unknown as { __marker: number }).__marker)).toBe(1)
  await mainWindow.keyboard.press('Escape')
})

test('a custom context size is passed to llama-server', async () => {
  await mainWindow.getByRole('button', { name: 'Settings', exact: true }).click()
  const dialog = mainWindow.getByRole('dialog', { name: 'Settings' })
  await dialog.getByRole('button', { name: 'Models' }).click()
  await dialog.getByRole('button', { name: 'Options for tiny' }).click()

  // The header-only file has no known shape, so the size is the user's number, with the whole model on the GPU.
  await dialog.getByRole('radio', { name: 'Custom' }).click()
  const size = dialog.getByLabel('Context size in tokens')
  await size.fill('4096')
  await size.press('Enter')
  await size.blur()
  await mainWindow.keyboard.press('Escape')
  await expect(dialog).toBeHidden()

  // Sending loads the chat's model.
  await mainWindow.getByRole('textbox', { name: 'Message' }).fill('hi')
  await mainWindow.keyboard.press('Enter')
  await expect(mainWindow.getByRole('button', { name: 'Model: tiny, loaded. Change model' })).toBeVisible()

  const coreLog = join(userDataDir, 'logs', 'core.log')
  await expect
    .poll(async () => {
      const text = await readFile(coreLog, 'utf8').catch(() => '')
      const line = text.split(/\r?\n/).find((l) => l.includes('fake-server args:') && l.includes('tiny'))
      return line ?? ''
    })
    .toMatch(/-c 4096\b.*--fit off|--fit off.*-c 4096\b/)
})

test('llama-server gets ngram-mod by default and not with Faster answers off', async () => {
  const coreLog = join(userDataDir, 'logs', 'core.log')
  const tinyLines = async (): Promise<string[]> => {
    const text = await readFile(coreLog, 'utf8').catch(() => '')
    return text.split(/\r?\n/).filter((l) => l.includes('fake-server args:') && l.includes('tiny'))
  }

  const before = await tinyLines()
  expect(before.length).toBeGreaterThanOrEqual(1)
  expect(before.at(-1)).toContain('--spec-type ngram-mod')

  await mainWindow.getByRole('button', { name: 'Settings', exact: true }).click()
  const dialog = mainWindow.getByRole('dialog', { name: 'Settings' })
  await dialog.getByRole('button', { name: 'Models' }).click()
  await dialog.getByRole('button', { name: 'Options for tiny' }).click()
  await dialog.getByRole('radiogroup', { name: 'Faster answers' }).getByRole('radio', { name: 'Off' }).click()
  // The new setting reaches llama-server at the next load.
  await dialog.getByRole('button', { name: 'Unload' }).click()
  await mainWindow.keyboard.press('Escape')
  await expect(dialog).toBeHidden()

  await mainWindow.getByRole('textbox', { name: 'Message' }).fill('hi again')
  await mainWindow.keyboard.press('Enter')
  await expect(mainWindow.getByRole('button', { name: 'Model: tiny, loaded. Change model' })).toBeVisible()

  await expect.poll(async () => (await tinyLines()).length).toBe(before.length + 1)
  expect((await tinyLines()).at(-1)).not.toContain('--spec-type')
})

test('Manage models… opens Settings on Models with every row closed', async () => {
  await mainWindow.getByRole('button', { name: /^Model:/ }).click()
  await mainWindow.getByRole('button', { name: 'Manage models…' }).click()

  const dialog = mainWindow.getByRole('dialog', { name: 'Settings' })
  await expect(dialog.getByRole('heading', { name: 'Models' })).toBeVisible()
  await expect(dialog.getByRole('list', { name: 'Installed models' })).toBeVisible()
  await expect(dialog.getByRole('group', { name: 'Options for tiny' })).toHaveCount(0)
  await mainWindow.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
})

test('the chosen model is selected in the picker, and quitting leaves no core.exe behind', async () => {
  const modelButton = mainWindow.getByRole('button', { name: /^Model:/ })
  await expect(modelButton).toHaveAccessibleName('Model: tiny, loaded. Change model')
  await expect(modelButton).toHaveText('tiny')

  await modelButton.click()
  await expect(mainWindow.getByRole('option', { name: 'tiny' })).toHaveAttribute('aria-selected', 'true')
  await expect(mainWindow.getByText(/Ready —/)).toHaveCount(0)
  await mainWindow.keyboard.press('Escape')

  const corePid = await coreExePid()
  expect(corePid).toBeGreaterThan(0)
  await app.close()
  await expect.poll(() => isRunning(corePid)).toBe(false)
})
