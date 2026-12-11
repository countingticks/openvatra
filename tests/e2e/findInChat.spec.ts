import { execFile } from 'child_process'
import { mkdir, mkdtemp, rm, writeFile } from 'fs/promises'
import { tmpdir } from 'os'
import { join } from 'path'
import { promisify } from 'util'
import { _electron as electron, expect, test, type ElectronApplication, type Page } from '@playwright/test'
import { ggufHeader } from './ggufHeader'
import { appArgs, createUserDataDir, removeUserDataDir, seedCoreModels } from './testProfile'

const run = promisify(execFile)

// About 14,000 characters: one answer outgrows the transcript window, so older turns are not rendered.
// Numbered words: an answer that repeats one block exactly would be cut as a loop.
const reply = Array.from({ length: 1700 }, (_, i) => 'word' + i).join(' ')

let app: ElectronApplication
let mainWindow: Page
let userDataDir: string
let workDir: string

type PageWithApi = { api: { core: { getState(): Promise<{ status: string }> } } }

test.beforeAll(async () => {
  workDir = await mkdtemp(join(tmpdir(), 'openvatra-e2e-find-'))
  const fakeServer = join(workDir, 'fake-server.exe')
  await run('go', ['build', '-C', 'core', '-o', fakeServer, './testdata/fake-server'])
  const modelsDir = join(workDir, 'models')
  await mkdir(modelsDir)
  await writeFile(join(modelsDir, 'tiny.gguf'), ggufHeader('llama'))

  userDataDir = await createUserDataDir()
  app = await electron.launch({
    args: appArgs(userDataDir),
    env: { ...process.env, FAKE_SERVER_REPLY: reply, FAKE_SERVER_TOKEN_DELAY: '0' }
  })
  mainWindow = await app.firstWindow()
  await seedCoreModels(userDataDir, { llamaServerPath: fakeServer, modelsDir })
  await expect
    .poll(
      () =>
        mainWindow.evaluate(
          async () => (await (window as unknown as PageWithApi).api.core.getState()).status
        ),
      { timeout: 20_000 }
    )
    .toBe('ready')
})

test.afterAll(async () => {
  await app.close().catch(() => undefined)
  await removeUserDataDir(userDataDir)
  await rm(workDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
})

test('Ctrl+F finds a word in the first turn of a long chat', async () => {
  const message = mainWindow.getByRole('textbox', { name: 'Message' })
  const conversation = mainWindow.getByRole('log', { name: 'Conversation' })
  const copies = conversation.getByRole('button', { name: 'Copy answer' })

  const texts = ['find the zebra here', 'second', 'third']
  for (const [index, text] of texts.entries()) {
    await message.fill(text)
    await message.press('Enter')
    await expect(copies).toHaveCount(index + 1, { timeout: 20_000 })
  }

  // Opening the chat again renders its latest turns only.
  await mainWindow.reload()
  await expect(conversation.getByText('third', { exact: true })).toBeVisible({ timeout: 20_000 })
  await expect(conversation.getByText('find the zebra here')).toHaveCount(0)

  await mainWindow.keyboard.press('Control+f')
  const search = mainWindow.getByRole('search', { name: 'Find in chat' })
  await search.getByRole('textbox', { name: 'Find in chat' }).fill('zebra')
  await expect(search.getByRole('status')).toHaveText('1 of 1')

  const first = conversation.getByText('find the zebra here')
  await expect(first).toBeVisible()
  await expect(first).toBeInViewport()
  expect(
    await mainWindow.evaluate(() => (CSS.highlights.get('find-current') as unknown as Set<Range>).size)
  ).toBe(1)

  await mainWindow.keyboard.press('Escape')
  await expect(search).toHaveCount(0)
  expect(await mainWindow.evaluate(() => CSS.highlights.get('find'))).toBeUndefined()
})
