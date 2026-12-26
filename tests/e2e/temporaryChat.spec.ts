import { execFile } from 'child_process'
import { access, mkdir, mkdtemp, readdir, readFile, rm, writeFile } from 'fs/promises'
import { tmpdir } from 'os'
import { join } from 'path'
import { promisify } from 'util'
import {
  _electron as electron,
  expect,
  test,
  type ElectronApplication,
  type Locator,
  type Page
} from '@playwright/test'
import { windowMinSize } from '../../src/shared/settings'
import { ggufHeader } from './ggufHeader'
import { appArgs, createUserDataDir, removeUserDataDir, seedCoreModels, waitForCore } from './testProfile'

const run = promisify(execFile)
const answer = 'An answer of the fake model.'
const usual = { width: 1200, height: 800 }

let app: ElectronApplication
let page: Page
let userDataDir: string
let workDir: string

/** Starts the app on this test's profile. */
async function launch(): Promise<void> {
  app = await electron.launch({
    args: appArgs(userDataDir),
    env: { ...process.env, OPENVATRA_E2E: '1', FAKE_SERVER_REPLY: answer }
  })
  page = await app.firstWindow()
  // With animations a finished answer keeps its buttons back until its last words have faded in (useHeldAnswer).
  await page.emulateMedia({ reducedMotion: 'reduce' })
}

test.beforeAll(async () => {
  workDir = await mkdtemp(join(tmpdir(), 'openvatra-e2e-temporary-'))
  const fakeServer = join(workDir, 'fake-server.exe')
  await run('go', ['build', '-C', 'core', '-o', fakeServer, './testdata/fake-server'])
  const modelsDir = join(workDir, 'models')
  await mkdir(modelsDir)
  await writeFile(join(modelsDir, 'tiny.gguf'), ggufHeader('llama'))
  userDataDir = await createUserDataDir()
  await launch()
  await seedCoreModels(userDataDir, { llamaServerPath: fakeServer, modelsDir })
})

test.afterAll(async () => {
  await app.close().catch(() => undefined)
  await removeUserDataDir(userDataDir)
  await rm(workDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
})

const box = (): Locator => page.getByRole('textbox', { name: 'Message' })
const toggle = (): Locator => page.getByRole('button', { name: 'Temporary chat', exact: true })
const heading = (): Locator => page.getByRole('heading', { level: 1, name: 'Temporary chat' })
const save = (): Locator => page.getByRole('button', { name: 'Save this chat' })
const log = (): Locator => page.getByRole('log', { name: 'Conversation' })
/**
 * The sidebar's chats, the headers of their groups left out: one is named by its question ("an ordinary question"), then
 * by the model, which gives its one answer; one that started temporary keeps its question's name.
 */
const rows = (name = /^an? /i): Locator =>
  page.getByRole('list', { name: 'Chats' }).getByRole('button', { name })

/** Sends the box's text as a new chat's first message and gives the chat's id once its answer is whole. */
async function ask(text: string): Promise<string> {
  await box().fill(text)
  const started = page.waitForResponse(
    (response) => response.request().method() === 'POST' && response.url().endsWith('/api/runs')
  )
  await box().press('Enter')
  const { chatId } = (await (await started).json()) as { chatId: string }
  await expect(page.getByRole('button', { name: 'Copy answer' })).toHaveCount(1, { timeout: 20_000 })
  await expect(log().getByText(answer, { exact: true })).toHaveCount(1)
  return chatId
}

/** The status core answers GET /api/chats/{id} with. */
async function statusOf(chatId: string): Promise<number> {
  const { port, token } = await waitForCore(userDataDir)
  const response = await fetch(`http://127.0.0.1:${port}/api/chats/${chatId}`, {
    headers: { Authorization: `Bearer ${token}` }
  })
  return response.status
}

const hasFiles = (chatId: string): Promise<boolean> =>
  access(join(userDataDir, 'data', 'attachments', chatId)).then(
    () => true,
    () => false
  )

/** The files of the profile that hold the text, in the database, the logs, the window's storage and its cache. */
async function filesWith(text: string): Promise<string[]> {
  const found: string[] = []
  for (const entry of await readdir(userDataDir, { recursive: true, withFileTypes: true })) {
    if (!entry.isFile()) continue
    const path = join(entry.parentPath, entry.name)
    const bytes = await readFile(path).catch(() => Buffer.alloc(0)) // a lock file, or one that is gone by now
    if (bytes.includes(text) || bytes.includes(text, 0, 'utf16le')) found.push(path.slice(userDataDir.length))
  }
  return found
}

/** Looks for text in the sidebar's search and says how many chats have it. */
async function expectFound(text: string, count: number): Promise<void> {
  const button = page.getByRole('button', { name: 'Search chats' })
  await button.click()
  await page.getByRole('textbox', { name: 'Search chats' }).fill(text)
  if (count === 0) await expect(page.getByText('No chats found')).toBeVisible()
  else await expect(page.getByRole('list', { name: 'Chats' }).getByRole('listitem')).toHaveCount(count)
  await button.click()
}

async function resize(size: { width: number; height: number }): Promise<void> {
  await app.evaluate(
    ({ BaseWindow }, { width, height }) => BaseWindow.getAllWindows()[0].setSize(width, height),
    size
  )
  await expect.poll(() => page.evaluate(() => innerWidth)).toBeLessThanOrEqual(size.width)
}

/** The left and right edges of an element, once they stand still: the title row's sides ease. */
async function edges(of: Locator): Promise<{ left: number; right: number }> {
  let last = ''
  let now = { left: 0, right: 0 }
  await expect
    .poll(async () => {
      now = await of.evaluate((e) => {
        const { left, right } = e.getBoundingClientRect()
        return { left, right }
      })
      const still = JSON.stringify(now) === last
      last = JSON.stringify(now)
      return still
    })
    .toBe(true)
  return now
}

test('one with a file is in no list, and is gone with its file once another chat is opened', async () => {
  await ask('an ordinary question')
  await expect(rows()).toHaveCount(1, { timeout: 20_000 })

  await page.keyboard.press('Control+Shift+N')
  await expect(toggle()).toHaveAttribute('aria-pressed', 'true')
  await expect(page.getByText('Temporary chat. Not saved. Deleted when you leave it.')).toBeVisible()
  const uploaded = page.waitForResponse(
    (response) => response.request().method() === 'POST' && response.url().endsWith('/api/attachments')
  )
  await page
    .locator('input[type="file"]')
    .setInputFiles({ name: 'plan.txt', mimeType: 'text/plain', buffer: Buffer.from('the plan') })
  expect((await uploaded).status()).toBe(201)
  const chatId = await ask('a zebra question')

  await expect(heading()).toBeVisible()
  await expect(rows()).toHaveCount(1)
  await expectFound('zebra', 0)
  await expectFound('ordinary', 1)
  expect(await statusOf(chatId)).toBe(200)
  expect(await hasFiles(chatId)).toBe(true)

  await rows().click()

  await expect(log().getByText('an ordinary question')).toBeVisible()
  await expect.poll(() => statusOf(chatId)).toBe(404)
  await expect.poll(() => hasFiles(chatId)).toBe(false)

  await page.keyboard.press('Alt+ArrowLeft')
  await expect(heading()).toHaveCount(0)
  await expect(log().getByText('a zebra question')).toHaveCount(0)
  await expect(rows()).toHaveCount(1)
})

test('one that is open when the app closes leaves none of its words, and the next start opens a new chat', async () => {
  await page.getByRole('button', { name: 'New chat', exact: true }).click()
  await toggle().click()
  const chatId = await ask('a giraffe question')
  expect(await statusOf(chatId)).toBe(200)

  await app.close()
  await expect.poll(() => filesWith('zebra question'), { timeout: 20_000 }).toEqual([])
  await expect.poll(() => filesWith('giraffe question'), { timeout: 20_000 }).toEqual([])
  expect(await filesWith('ordinary question')).not.toEqual([])
  await launch()

  await expect(box()).toHaveAttribute('placeholder', 'Ask anything…')
  await expect(toggle()).toHaveAttribute('aria-pressed', 'false')
  await expect.poll(() => statusOf(chatId)).toBe(404)
  await expect(rows()).toHaveCount(1, { timeout: 20_000 })
})

test('its notice and Save fit the title row, and Save keeps the chat', async () => {
  // The model button has the model again once core has listed them.
  await expect(page.getByRole('button', { name: /^Model: tiny/ })).toBeVisible({ timeout: 20_000 })
  await toggle().click()

  const titleBar = page.getByRole('banner')
  const panelButton = titleBar.getByRole('button', { name: 'Side panel' })
  for (const size of [usual, windowMinSize]) {
    await resize(size)
    const [button, bar] = [await edges(toggle()), await edges(panelButton)]
    console.log('toggle', size.width, JSON.stringify({ button, bar }))
    expect(button.right).toBeLessThanOrEqual(bar.left)
  }

  const chatId = await ask('an okapi question')
  const notice = page.getByText('Not saved. Deleted when you leave it.', { exact: true })
  for (const panelOpen of [false, true]) {
    if (panelOpen) await panelButton.click()
    await expect(page.getByRole('region', { name: 'Side panel' })).toHaveCount(panelOpen ? 1 : 0)
    for (const size of [usual, windowMinSize]) {
      await resize(size)
      const saveAt = await edges(save())
      const found = {
        save: saveAt,
        bar: await edges(panelButton),
        panel: panelOpen ? await edges(page.getByRole('region', { name: 'Side panel' })) : null,
        notice: await notice.evaluate((e) => ({ width: e.clientWidth, content: e.scrollWidth }))
      }
      console.log('notice', size.width, JSON.stringify(found))
      expect(saveAt.right).toBeLessThanOrEqual(found.panel?.left ?? found.bar.left)
      await expect(save()).toBeInViewport({ ratio: 0.99 })
      expect(await save().evaluate((e) => e.scrollWidth - e.clientWidth)).toBeLessThanOrEqual(0)
      // Beside the side panel, the smallest window has no room for all of it.
      if (!panelOpen || size === usual) expect(found.notice.content).toBeLessThanOrEqual(found.notice.width)
    }
  }
  await panelButton.click()
  await resize(usual)

  await save().click()

  await expect(heading()).toHaveCount(0)
  await expect(save()).toHaveCount(0)
  await expect(box()).toBeFocused()
  await expect(rows()).toHaveCount(2, { timeout: 20_000 })

  await page.getByRole('button', { name: 'New chat', exact: true }).click()
  await expect(box()).toHaveAttribute('placeholder', 'Ask anything…')
  await expectFound('okapi', 1)
  await rows(/^an okapi question/).click()

  await expect(log().getByText('an okapi question')).toBeVisible()
  await expect(log().getByText(answer, { exact: true })).toHaveCount(1)
  await expect(heading()).toHaveCount(0)
  expect(await statusOf(chatId)).toBe(200)
})
