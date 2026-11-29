import { execFile } from 'child_process'
import { mkdir, mkdtemp, rm, writeFile } from 'fs/promises'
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
import { ggufHeader } from './ggufHeader'
import { appArgs, createUserDataDir, removeUserDataDir, seedCoreModels } from './testProfile'

const run = promisify(execFile)

// Line 1 is wider than the card, so the collapsed box scrolls sideways too.
const wide = `const line1 = '${'x'.repeat(300)}'`
const source = [wide, ...Array.from({ length: 29 }, (_, i) => `const line${i + 2} = ${i + 2}`)].join('\n')
const reply = `Here is the code.\n\n\`\`\`ts\n${source}\n\`\`\`\n`

let app: ElectronApplication
let mainWindow: Page
let userDataDir: string
let workDir: string

type PageWithApi = { api: { core: { getState(): Promise<{ status: string }> } } }

test.beforeAll(async () => {
  workDir = await mkdtemp(join(tmpdir(), 'openvatra-e2e-codeblock-'))
  const fakeServer = join(workDir, 'fake-server.exe')
  await run('go', ['build', '-C', 'core', '-o', fakeServer, './testdata/fake-server'])
  const modelsDir = join(workDir, 'models')
  await mkdir(modelsDir)
  await writeFile(join(modelsDir, 'tiny.gguf'), ggufHeader('llama'))
  const replyFile = join(workDir, 'reply.md')
  await writeFile(replyFile, reply)

  userDataDir = await createUserDataDir()
  app = await electron.launch({
    args: appArgs(userDataDir),
    env: { ...process.env, FAKE_SERVER_REPLY_FILE: replyFile, FAKE_SERVER_TOKEN_DELAY: '1ms' }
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

test('a long code block collapses behind Expand, on an opaque card', async () => {
  const message = mainWindow.getByRole('textbox', { name: 'Message' })
  await message.fill('Show code')
  await message.press('Enter')

  const conversation = mainWindow.getByRole('log', { name: 'Conversation' })
  await expect(conversation.getByText('Show code', { exact: true })).toBeVisible()
  await expect(conversation.getByRole('button', { name: 'Copy answer' })).toBeVisible({
    timeout: 20_000
  })
  const expand = conversation.getByRole('button', { name: 'Expand' })
  await expect(expand).toBeVisible()

  const region = mainWindow.locator(`[id="${await expand.getAttribute('aria-controls')}"]`)
  const code = conversation.locator('pre')
  const height = async (el: Locator): Promise<number> => (await el.boundingBox())?.height ?? 0
  const before = await height(region)
  // Clipped, not removed: all 30 lines are in the DOM but the region shows about 12.
  expect(await height(code)).toBeGreaterThan(before)
  // The collapsed box scrolls both ways.
  const scrolled = await region.evaluate((el) => {
    el.scrollTop = el.scrollHeight
    el.scrollLeft = el.scrollWidth
    return { top: el.scrollTop, left: el.scrollLeft }
  })
  expect(scrolled.top).toBeGreaterThan(0)
  expect(scrolled.left).toBeGreaterThan(0)
  await expand.click()

  await expect(conversation.getByRole('button', { name: 'Collapse' })).toHaveAttribute(
    'aria-expanded',
    'true'
  )
  await expect.poll(() => height(region)).toBeGreaterThan(before)
  expect(await height(region)).toBeGreaterThanOrEqual(await height(code))

  // The first ancestor with any background must be solid: rgb(...) or rgba(..., 1), no alpha below 1.
  const background = await code.evaluate((pre) => {
    for (let el: Element | null = pre; el; el = el.parentElement) {
      const color = getComputedStyle(el).backgroundColor
      if (color !== 'rgba(0, 0, 0, 0)' && color !== 'transparent') return color
    }
    return 'transparent'
  })
  expect(background).not.toBe('transparent')
  expect(background).not.toMatch(/\/\s*0?\.\d+\s*\)|rgba\([^)]*,\s*0?\.\d+\s*\)/)
})

test('hovering Copy answer shows its styled hint', async () => {
  const conversation = mainWindow.getByRole('log', { name: 'Conversation' })

  const copy = conversation.getByRole('button', { name: 'Copy answer' })
  await copy.hover()
  // A second move inside the button: the hint opens from pointer movement, and the first one can land before the
  // answer has finished laying out.
  const box = await copy.boundingBox()
  if (box) await mainWindow.mouse.move(box.x + box.width / 2 + 1, box.y + box.height / 2 + 1)

  const hint = mainWindow.locator('[data-hint]')
  await expect(hint).toBeVisible()
  await expect(hint).toHaveText('Copy')

  // Onto the hint itself: it is not hoverable, so it closes once the pointer leaves the button.
  const hintBox = await hint.boundingBox()
  if (hintBox)
    await mainWindow.mouse.move(hintBox.x + hintBox.width / 2, hintBox.y + hintBox.height / 2, { steps: 4 })
  await expect(mainWindow.locator('[data-hint][data-open]')).toHaveCount(0)
})

test('the jump rail brings the first message back into view', async () => {
  const message = mainWindow.getByRole('textbox', { name: 'Message' })
  const conversation = mainWindow.getByRole('log', { name: 'Conversation' })
  const answers = conversation.getByRole('button', { name: 'Copy answer' })
  for (const [index, text] of ['Second', 'Third', 'Fourth'].entries()) {
    await message.fill(text)
    await message.press('Enter')
    await expect(answers).toHaveCount(index + 2, { timeout: 20_000 })
  }

  // The window fits the display: on CI's 1024 px screen the open sidebar leaves the transcript under the rail's
  // 760 px, so the sidebar closes to give the gutter room.
  await mainWindow.keyboard.press('Control+b')
  await expect(mainWindow.getByRole('button', { name: 'Sidebar' })).toHaveAttribute('aria-expanded', 'false')
  const rail = conversation.getByRole('navigation', { name: 'Messages' })
  await expect(rail).toBeVisible()
  await expect(rail.getByRole('button')).toHaveCount(4)
  // Four 30-line answers do not fit the window, so the conversation sits at its end.
  const first = conversation.locator('[data-message]').first()
  await expect(first).not.toBeInViewport()

  await rail.getByRole('button', { name: 'Message 1: Show code' }).click()

  await expect(first).toBeInViewport()
  await expect(rail.getByRole('button', { name: 'Message 1: Show code' })).toHaveAttribute(
    'aria-current',
    'true'
  )
})
