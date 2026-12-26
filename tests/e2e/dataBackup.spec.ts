import { execFile } from 'child_process'
import { mkdir, mkdtemp, readdir, rm, writeFile } from 'fs/promises'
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
import { chatGptDates, chatGptExport, claudeExport } from './exportFixtures'
import { ggufHeader } from './ggufHeader'
import { appArgs, createUserDataDir, removeUserDataDir, seedCoreModels, waitForCore } from './testProfile'

const run = promisify(execFile)
const answer = 'An answer of the fake model.'
/** A job of core, or its restart. */
const slow = { timeout: 30_000 }

let app: ElectronApplication
let page: Page
let userDataDir: string
let workDir: string

test.beforeAll(async () => {
  workDir = await mkdtemp(join(tmpdir(), 'openvatra-e2e-data-'))
  const fakeServer = join(workDir, 'fake-server.exe')
  await run('go', ['build', '-C', 'core', '-o', fakeServer, './testdata/fake-server'])
  const modelsDir = join(workDir, 'models')
  await mkdir(modelsDir)
  await writeFile(join(modelsDir, 'tiny.gguf'), ggufHeader('llama'))
  await writeFile(join(workDir, 'chatgpt.zip'), chatGptExport())
  await writeFile(join(workDir, 'claude.zip'), claudeExport())
  userDataDir = await createUserDataDir()
  app = await electron.launch({
    args: appArgs(userDataDir),
    env: { ...process.env, OPENVATRA_E2E: '1', FAKE_SERVER_REPLY: answer }
  })
  page = await app.firstWindow()
  // With animations a finished answer keeps its buttons back until its last words have faded in (useHeldAnswer).
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await seedCoreModels(userDataDir, { llamaServerPath: fakeServer, modelsDir })
})

test.afterAll(async () => {
  await app.close().catch(() => undefined)
  await removeUserDataDir(userDataDir)
  await rm(workDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
})

interface Chat {
  id: string
  title: string
  updatedAt: number
}

/** Core's answer to a request with the shell token; it has another port and token after each restart. */
async function core(path: string, init?: RequestInit): Promise<Response> {
  const { port, token } = await waitForCore(userDataDir)
  const headers = { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }
  return fetch(`http://127.0.0.1:${port}${path}`, { ...init, headers })
}

const chats = async (): Promise<Chat[]> =>
  ((await (await core('/api/chats')).json()) as { chats: Chat[] }).chats
const titles = async (): Promise<string[]> => (await chats()).map((chat) => chat.title).sort()

/** The text of the first file of the chat with this title. */
async function fileText(title: string): Promise<string> {
  const chat = (await chats()).find((item) => item.title === title)
  const transcript = (await (await core(`/api/chats/${chat?.id}/messages`)).json()) as {
    items: { attachments?: { id: string }[] }[]
  }
  const file = transcript.items.flatMap((item) => item.attachments ?? [])[0]
  return (await core(`/api/attachments/${file?.id}/content`)).text()
}

const box = (): Locator => page.getByRole('textbox', { name: 'Message' })
const log = (): Locator => page.getByRole('log', { name: 'Conversation' })
const settings = (): Locator => page.getByRole('dialog', { name: 'Settings' })
const data = (): Locator => settings().getByRole('region', { name: 'Data' })
const row = (title: string): Locator =>
  page.locator('#sidebar').getByRole('button', { name: title, exact: true })
const prompts = (): Promise<string[]> => readdir(join(userDataDir, 'data', 'prompts')).catch(() => [])

const openSettings = async (): Promise<void> => {
  await page.getByRole('button', { name: 'Settings', exact: true }).click()
  await expect(data()).toBeVisible()
}
const closeSettings = async (): Promise<void> => {
  await settings().getByRole('button', { name: 'Close settings' }).click()
  await expect(settings()).toHaveCount(0)
}

/** Windows' dialogs answer with this file instead of showing. */
async function choose(path: string): Promise<void> {
  await app.evaluate(({ dialog }, filePath) => {
    dialog.showSaveDialog = (async () => ({ canceled: false, filePath })) as typeof dialog.showSaveDialog
    dialog.showOpenDialog = async () => ({ canceled: false, filePaths: [filePath] })
  }, path)
}

/** Sends the message box's text, waits for the whole answer and names the chat. */
async function ask(text: string, title: string): Promise<void> {
  await box().fill(text)
  const started = page.waitForResponse(
    (response) => response.request().method() === 'POST' && response.url().endsWith('/api/runs')
  )
  await box().press('Enter')
  const { chatId } = (await (await started).json()) as { chatId: string }
  await expect(log().getByRole('button', { name: 'Copy answer' })).toHaveCount(1, slow)
  const renamed = await core(`/api/chats/${chatId}`, { method: 'PATCH', body: JSON.stringify({ title }) })
  expect(renamed.ok).toBe(true)
  await expect(row(title)).toBeVisible()
}

test('a backup is restored, and the restore is undone', async () => {
  test.slow()
  await mkdir(join(userDataDir, 'data', 'prompts'), { recursive: true })
  const prompt = join(userDataDir, 'data', 'prompts', 'haiku.md')
  await writeFile(prompt, '---\ndescription: A haiku\n---\nWrite a haiku.\n')
  await page
    .locator('input[type="file"]')
    .setInputFiles({ name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('alpha beta') })
  await expect(page.getByRole('status', { name: 'Uploading notes.txt' })).toHaveCount(0, slow)
  await ask('the first question', 'First chat')

  await openSettings()
  const backup = join(workDir, 'backup.zip')
  await choose(backup)
  await data().getByRole('button', { name: 'Back up…' }).click()
  await expect(data().getByText('Backup saved.')).toBeVisible(slow)
  await closeSettings()

  // Another state: the first chat and the prompt are gone, a second chat is there.
  await row('First chat').hover()
  await page.getByRole('button', { name: 'Actions for First chat' }).click()
  await page.getByRole('menuitem', { name: 'Delete' }).click()
  await page.getByRole('dialog', { name: 'Delete chat' }).getByRole('button', { name: 'Delete' }).click()
  await expect(row('First chat')).toHaveCount(0)
  await rm(prompt)
  await page.locator('#sidebar').getByRole('button', { name: 'New chat', exact: true }).first().click()
  await ask('the second question', 'Second chat')

  await openSettings()
  await choose(backup)
  await data().getByRole('button', { name: 'Restore…' }).click()
  const restore = page.getByRole('dialog', { name: 'Restore this backup?' })
  await expect(restore.getByText(/: 1 chat, 0 projects, 1 file, 1 prompt\./)).toBeVisible(slow)
  await restore.getByRole('button', { name: 'Restore', exact: true }).click()
  await expect(restore).toHaveCount(0, slow)
  await expect(data().getByText(/^Restored\. What was here before/)).toBeVisible(slow)
  await closeSettings()

  await expect(row('First chat')).toBeVisible(slow)
  await expect(row('Second chat')).toHaveCount(0)
  // The open chat isn't in the restored data.
  await expect(box()).toHaveAttribute('placeholder', 'Ask anything…')
  expect(await titles()).toEqual(['First chat'])
  expect(await fileText('First chat')).toBe('alpha beta')
  expect(await prompts()).toEqual(['haiku.md'])

  await openSettings()
  await data().getByRole('button', { name: 'Undo' }).click()
  const undo = page.getByRole('dialog', { name: 'Undo the restore?' })
  await undo.getByRole('button', { name: 'Undo' }).click()
  await expect(undo).toHaveCount(0, slow)
  await closeSettings()

  await expect(row('Second chat')).toBeVisible(slow)
  await expect(row('First chat')).toHaveCount(0)
  expect(await titles()).toEqual(['Second chat'])
  expect(await prompts()).toEqual([])
})

test("ChatGPT's chats are imported once, found by the search and answered", async () => {
  test.slow()
  await openSettings()
  await choose(join(workDir, 'chatgpt.zip'))
  await data().getByRole('button', { name: 'Import…' }).click()
  await expect(data().getByText('2 chats imported.')).toBeVisible(slow)
  await closeSettings()

  const older = page.getByRole('list', { name: 'Older' })
  await expect(older.getByRole('button', { name: /^(Mountains|Old bread)/ })).toHaveText([
    'Mountains nearby',
    'Old bread recipe'
  ])
  const dated = (await chats()).filter((chat) => chat.title in chatGptDates)
  expect(dated.map((chat) => [chat.title, Math.floor(chat.updatedAt / 60_000)])).toEqual(
    Object.entries(chatGptDates).map(([title, at]) => [title, Math.floor((at + 60) / 60)])
  )

  const sidebar = page.locator('#sidebar')
  await sidebar.getByRole('button', { name: 'Search chats' }).click()
  await sidebar.getByRole('textbox', { name: 'Search chats' }).fill('massif')
  const hit = sidebar.getByRole('button', { name: /^Mountains nearby/ })
  await expect(hit).toContainText('massif')
  await expect(sidebar.getByRole('button', { name: /^Old bread recipe/ })).toHaveCount(0)
  await hit.click()
  await sidebar.getByRole('textbox', { name: 'Search chats' }).press('Escape')

  await expect(log().getByText('Try the Ceahlău massif.')).toBeVisible()
  await box().fill('And in winter?')
  await box().press('Enter')
  await expect(log().getByText(answer, { exact: true })).toBeVisible(slow)

  await openSettings()
  await data().getByRole('button', { name: 'Import…' }).click()
  await expect(data().getByText('No new chats: 2 were here already.')).toBeVisible(slow)
  await closeSettings()
})

test("Claude's chat comes with its file", async () => {
  await openSettings()
  await choose(join(workDir, 'claude.zip'))
  await data().getByRole('button', { name: 'Import…' }).click()
  await expect(data().getByText('1 chat imported.')).toBeVisible(slow)
  await closeSettings()

  await row('Plan review').click()
  await expect(log().getByText('Is this plan sound?')).toBeVisible()
  await expect(log().getByText('plan.md')).toBeVisible()
  expect(await fileText('Plan review')).toBe('Ship on Friday.')
})

test('the Data rows fit the usual window and the smallest', async () => {
  await openSettings()
  // The fullest row: a restore that can still be undone.
  await expect(data().getByRole('button', { name: 'Undo' })).toBeVisible()
  for (const size of [{ width: 1200, height: 800 }, windowMinSize]) {
    await app.evaluate(
      ({ BaseWindow }, to) => BaseWindow.getAllWindows()[0].setSize(to.width, to.height),
      size
    )
    await expect.poll(() => page.evaluate(() => innerWidth)).toBeLessThanOrEqual(size.width)
    await expect.poll(() => page.evaluate(() => innerWidth)).toBeGreaterThan(size.width - 40)
    const measured = await data().evaluate((region) => ({
      cut: [region, ...region.querySelectorAll('p, span, h3')].filter(
        (element) => element.clientWidth > 0 && element.scrollWidth > element.clientWidth
      ).length,
      buttons: [...region.querySelectorAll('button')].map((button) => ({
        height: button.getBoundingClientRect().height,
        right: button.getBoundingClientRect().right <= region.getBoundingClientRect().right
      }))
    }))
    expect(measured.cut).toBe(0)
    expect(measured.buttons).toHaveLength(4)
    for (const button of measured.buttons) {
      // One line high, and inside the group.
      expect(button.height).toBe(measured.buttons[0]!.height)
      expect(button.height).toBeLessThan(36)
      expect(button.right).toBe(true)
    }
    const tops = await data()
      .getByRole('button', { name: /^(Undo|Restore…)$/ })
      .evaluateAll((buttons) => buttons.map((button) => button.getBoundingClientRect().top))
    expect(tops[0]).toBe(tops[1])
  }
  await closeSettings()
})
