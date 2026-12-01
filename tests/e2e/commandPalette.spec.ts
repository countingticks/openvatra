import { execFile } from 'child_process'
import { mkdir, mkdtemp, rm, writeFile } from 'fs/promises'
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

type PageWithApi = { api: { core: { getState(): Promise<{ status: string }> } } }

test.beforeAll(async () => {
  workDir = await mkdtemp(join(tmpdir(), 'openvatra-e2e-palette-'))
  const fakeServer = join(workDir, 'fake-server.exe')
  await run('go', ['build', '-C', 'core', '-o', fakeServer, './testdata/fake-server'])
  const modelsDir = join(workDir, 'models')
  await mkdir(modelsDir)
  await writeFile(join(modelsDir, 'tiny.gguf'), ggufHeader('llama'))

  userDataDir = await createUserDataDir()
  app = await electron.launch({
    args: appArgs(userDataDir),
    env: { ...process.env, FAKE_SERVER_TOKEN_DELAY: '0' }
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

test('Ctrl+K finds a chat by a word in it and opens it', async () => {
  const message = mainWindow.getByRole('textbox', { name: 'Message' })
  const conversation = mainWindow.getByRole('log', { name: 'Conversation' })
  const copies = conversation.getByRole('button', { name: 'Copy answer' })

  await message.fill('the zebra crossing')
  await message.press('Enter')
  await expect(copies).toHaveCount(1, { timeout: 20_000 })

  await mainWindow.keyboard.press('Control+n')
  await message.fill('second chat')
  await message.press('Enter')
  await expect(copies).toHaveCount(1, { timeout: 20_000 })
  await expect(conversation.getByText('the zebra crossing')).toHaveCount(0)

  await mainWindow.keyboard.press('Control+k')
  const palette = mainWindow.getByRole('dialog', { name: 'Command palette' })
  await palette.getByRole('combobox', { name: 'Search commands' }).fill('zebra')
  await expect(palette.getByRole('group', { name: 'Chats' }).getByRole('option')).toHaveCount(1)
  await mainWindow.keyboard.press('Enter')

  await expect(palette).toHaveCount(0)
  await expect(conversation.getByText('the zebra crossing')).toBeVisible()
})
