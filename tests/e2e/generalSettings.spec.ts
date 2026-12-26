import { readFile } from 'fs/promises'
import { join } from 'path'
import { _electron as electron, expect, test, type ElectronApplication, type Page } from '@playwright/test'
import type { Api } from '../../src/shared/ipc'
import { windowMinSize } from '../../src/shared/settings'
import { appArgs, createUserDataDir, removeUserDataDir } from './testProfile'

let app: ElectronApplication
let mainWindow: Page
let userDataDir: string
let exited = false

// These callbacks run inside the app's page, where the preload put the API on `window`.
type WithApi = typeof globalThis & { api: Api }

async function settingsOnDisk(): Promise<unknown> {
  return readFile(join(userDataDir, 'settings.json'), 'utf8').then(JSON.parse, () => null)
}

test.beforeAll(async () => {
  userDataDir = await createUserDataDir()
  app = await electron.launch({ args: appArgs(userDataDir) })
  app.on('close', () => (exited = true))
  mainWindow = await app.firstWindow()
  // A click waits for the button to exist; a key press right after launch can land before React listens.
  await mainWindow.getByRole('button', { name: 'Settings' }).click()
})

test.afterAll(async () => {
  if (!exited) await app.close()
  await removeUserDataDir(userDataDir)
})

test('Settings shows where this profile keeps its settings and logs', async () => {
  const locations = await mainWindow.evaluate(() => (window as WithApi).api.files.locations())

  expect(locations.settingsFile).toBe(join(userDataDir, 'settings.json'))
  await expect(mainWindow.getByText(locations.settingsFile)).toBeVisible()
  await expect(mainWindow.getByText(locations.logsFolder)).toBeVisible()
})

test('main refuses to open anything but its own folders', async () => {
  // Without the UI's guard rails: the request a compromised page could send.
  const attempt = mainWindow.evaluate(() =>
    (window as WithApi).api.files.openFolder('C:\\Windows' as unknown as 'logs')
  )

  await expect(attempt).rejects.toThrow(/unknown folder/i)
})

test('only what is worth copying can be selected in Settings', async () => {
  const dialog = mainWindow.getByRole('dialog', { name: 'Settings' })
  const { settingsFile } = await mainWindow.evaluate(() => (window as WithApi).api.files.locations())
  const selected = (): Promise<string> =>
    mainWindow.evaluate(() => document.getSelection()?.toString().trim() ?? '')

  await dialog.getByRole('heading', { name: 'General' }).dblclick()
  expect(await selected()).toBe('')
  await dialog.getByText(settingsFile).dblclick()
  expect(await selected()).not.toBe('')
})

test('Settings fits the smallest window, and so does what is in it', async () => {
  await app.evaluate(
    ({ BaseWindow }, size) => BaseWindow.getAllWindows()[0].setSize(size.width, size.height),
    windowMinSize
  )
  await expect.poll(() => mainWindow.evaluate(() => innerWidth)).toBeLessThanOrEqual(windowMinSize.width)
  const dialog = mainWindow.getByRole('dialog', { name: 'Settings' })
  const view = await mainWindow.evaluate(() => ({ width: innerWidth, height: innerHeight }))
  // Polled: the box is scaled while the opening animation runs.
  await expect
    .poll(() => dialog.boundingBox())
    .toEqual({ x: 24, y: 24, width: view.width - 48, height: view.height - 48 })

  const body = dialog.getByRole('region', { name: 'Settings body' })
  for (const section of ['General', 'Models', 'Chat', 'Prompts']) {
    await dialog.getByRole('button', { name: section, exact: true }).click()
    await expect(dialog.getByRole('heading', { level: 2, name: section, exact: true })).toBeVisible()
    expect(await body.evaluate((element) => element.scrollWidth - element.clientWidth)).toBe(0)
  }
  await dialog.getByRole('button', { name: 'General', exact: true }).click()
})

test('with "Keep running when closed" off, closing the window quits the app', async () => {
  await mainWindow.getByRole('switch', { name: 'Keep running when closed' }).click()
  await expect.poll(settingsOnDisk).toMatchObject({ closeAction: 'quit' })

  await app.evaluate(({ BaseWindow }) => BaseWindow.getAllWindows()[0].close())

  // The whole app goes away, not just the window.
  await expect.poll(() => exited, { timeout: 15_000 }).toBe(true)
})
