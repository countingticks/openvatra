import { execFile } from 'child_process'
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'fs/promises'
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
import type { Api } from '../../src/shared/ipc'
import { windowMinSize } from '../../src/shared/settings'
import { ggufHeader } from './ggufHeader'
import { minimalPdf } from './pdfFixture'
import { appArgs, createUserDataDir, removeUserDataDir, seedCoreModels } from './testProfile'

const run = promisify(execFile)

// These callbacks run inside the app's page, where the preload put the API on `window`.
type WithApi = typeof globalThis & { api: Api }
/** A project's file as core lists it. */
interface ProjectFile {
  id: string
  name: string
  kind: 'text'
  mime: string
  size: number
  tokens: number
  index?: { state: 'waiting' | 'indexing' | 'failed'; done?: number; total?: number }
}
type Box = { x: number; y: number; width: number; height: number }

const longName = 'Regulatory compliance review for the new cooperative housing development, step 2'
const sidebarWidth = 224
/** What a row keeps free at its end for its … button. */
const actionsWidth = 32

const copied =
  'The lighthouse keeper recorded every passing vessel in a leather notebook, and the harbour master read the notebook aloud each winter evening.'
const other = 'Bananas ripen faster beside apples because ethylene gas speeds softening.'

let app: ElectronApplication
let mainWindow: Page
let userDataDir: string
let workDir: string

async function launch(): Promise<void> {
  app = await electron.launch({
    args: appArgs(userDataDir),
    env: {
      ...process.env,
      FAKE_SERVER_REPLY_FILE: join(workDir, 'reply.md'),
      FAKE_SERVER_TOKEN_DELAY: '1ms',
      FAKE_SERVER_REQUEST_LOG: join(workDir, 'requests.jsonl')
    }
  })
  mainWindow = await app.firstWindow()
}

async function coreReady(): Promise<void> {
  await expect
    .poll(() => mainWindow.evaluate(async () => (await (window as WithApi).api.core.getState()).status), {
      timeout: 20_000
    })
    .toBe('ready')
}

/** One request to core from the app's page, with the token it has; its JSON answer. */
async function core<T>(method: string, path: string, body?: object): Promise<T> {
  const answer = await mainWindow.evaluate(
    async ([method, path, body]) => {
      const state = await (window as WithApi).api.core.getState()
      if (state.status !== 'ready') throw new Error('core is not ready')
      const { baseUrl, token } = state.connection
      const response = await fetch(baseUrl + path, {
        method,
        headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
        ...(body === null ? {} : { body })
      })
      if (!response.ok) throw new Error(`${method} ${path}: HTTP ${response.status}`)
      return response.json() as Promise<unknown>
    },
    [method, path, body === undefined ? null : JSON.stringify(body)] as const
  )
  return answer as T
}

const projects = (): Locator => mainWindow.getByRole('region', { name: 'Projects' })
const chats = (): Locator => mainWindow.locator('#sidebar').getByRole('list', { name: 'Chats' })
const projectRow = (name: string): Locator => projects().getByRole('button', { name, exact: true })
const chevron = (name: string): Locator => projects().getByRole('button', { name: `Chats of ${name}` })
const box = (target: Locator): Promise<Box> => target.boundingBox() as Promise<Box>
/** The box of a row's name: the innermost element with the text. */
const nameBox = (row: Locator, name: string): Promise<Box> => box(row.getByText(name, { exact: true }))
const right = ({ x, width }: Box): number => x + width
const middle = ({ y, height }: Box): number => y + height / 2

async function settled(): Promise<void> {
  await mainWindow.evaluate(async () => {
    const moving = document.getElementById('root')?.getAnimations({ subtree: true }) ?? []
    await Promise.allSettled(moving.map((animation) => animation.finished))
  })
}

async function newProject(name: string): Promise<void> {
  await projects().getByRole('button', { name: 'New project' }).click()
  const dialog = mainWindow.getByRole('dialog', { name: 'New project' })
  await dialog.getByRole('textbox', { name: 'Name' }).fill(name)
  await dialog.getByRole('button', { name: 'Create' }).click()
  await expect(mainWindow.getByRole('heading', { level: 1, name, exact: true })).toBeVisible()
  await expect(dialog).toHaveCount(0)
  await expect(projectRow(name)).toHaveAttribute('aria-current', 'page')
}

/** Sends a message in a new chat, waits for its answer and gives the chat this title; its id. */
async function newChat(title: string): Promise<string> {
  const before = new Set(
    (await core<{ chats: { id: string }[] }>('GET', '/api/chats')).chats.map(({ id }) => id)
  )
  await mainWindow.getByRole('button', { name: 'New chat' }).first().click()
  const message = mainWindow.getByRole('textbox', { name: 'Message' })
  await message.fill(title)
  await message.press('Enter')
  type Item = { id: string; activeRun?: object | null }
  let made: Item | undefined
  await expect
    .poll(
      async () => {
        const list = await core<{ chats: Item[] }>('GET', '/api/chats')
        made = list.chats.find(({ id }) => !before.has(id))
        return made !== undefined && !made.activeRun
      },
      { timeout: 20_000 }
    )
    .toBe(true)
  await core('PATCH', `/api/chats/${made!.id}`, { title })
  return made!.id
}

async function resize(size: { width: number; height: number }): Promise<void> {
  await app.evaluate(
    ({ BaseWindow }, wanted) => BaseWindow.getAllWindows()[0].setSize(wanted.width, wanted.height),
    size
  )
  await expect.poll(() => mainWindow.evaluate(() => innerWidth)).toBeLessThanOrEqual(size.width)
  await expect.poll(() => mainWindow.evaluate(() => innerWidth)).toBeGreaterThan(size.width - 40)
  await settled()
}

test.beforeAll(async () => {
  workDir = await mkdtemp(join(tmpdir(), 'openvatra-e2e-projects-'))
  const fakeServer = join(workDir, 'fake-server.exe')
  await run('go', ['build', '-C', 'core', '-o', fakeServer, './testdata/fake-server'])
  const modelsDir = join(workDir, 'models')
  await mkdir(modelsDir)
  await writeFile(join(modelsDir, 'tiny.gguf'), ggufHeader('llama'))
  await writeFile(join(workDir, 'reply.md'), `${copied} ${other}\n`)
  userDataDir = await createUserDataDir()
  await launch()
  await seedCoreModels(userDataDir, { llamaServerPath: fakeServer, modelsDir })
  await coreReady()
})

test.afterAll(async () => {
  await app.close().catch(() => undefined)
  await removeUserDataDir(userDataDir)
  await rm(workDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
})

test('a chat in a project is under it after a restart, and the fold is kept', async () => {
  test.slow()
  expect(longName).toHaveLength(80)
  await newProject('Taxes 2026')
  await newProject(longName)

  const inProject = await newChat('Standard deduction')
  await newChat('Trip to Lisbon')
  const { projects: made } = await core<{ projects: { id: string; name: string }[] }>('GET', '/api/projects')
  await core('PATCH', `/api/chats/${inProject}`, {
    projectId: made.find(({ name }) => name === 'Taxes 2026')!.id
  })

  // The window hears of it from core; the project starts folded.
  await expect(chevron('Taxes 2026')).toHaveAttribute('aria-expanded', 'false')
  await expect(projects().getByTitle('Standard deduction')).toHaveCount(0)
  await expect(chats().getByTitle('Standard deduction')).toHaveCount(0)
  await expect(chats().getByTitle('Trip to Lisbon')).toBeVisible()
  await chevron('Taxes 2026').click()
  await expect(projects().getByTitle('Standard deduction')).toBeVisible()

  await app.close()
  await launch()
  await coreReady()

  await expect(chevron('Taxes 2026')).toHaveAttribute('aria-expanded', 'true')
  await expect(projects().getByTitle('Standard deduction')).toBeVisible()
  await expect(projects().getByRole('button', { name: /^Chats of Regulatory/ })).toHaveCount(0)

  await projectRow('Taxes 2026').click()
  const page = mainWindow.getByRole('main').getByRole('region', { name: 'Chats' })
  await expect(page.getByTitle('Standard deduction')).toBeVisible()
})

for (const size of [{ width: 1200, height: 800 }, windowMinSize]) {
  test(`the sidebar and the page fit a window of ${size.width} × ${size.height}`, async () => {
    await resize(size)
    await projectRow(longName).click()
    const heading = mainWindow.getByRole('heading', { level: 1, name: longName })
    await expect(heading).toBeVisible()

    const project = await nameBox(projectRow('Taxes 2026'), 'Taxes 2026')
    const nested = await nameBox(projects().getByTitle('Standard deduction'), 'Standard deduction')
    const other = await nameBox(chats().getByTitle('Trip to Lisbon'), 'Trip to Lisbon')
    expect(project.x).toBe(other.x)
    expect(nested.x).toBe(project.x + 12)
    const [mark, row] = [await box(chevron('Taxes 2026')), await box(projectRow('Taxes 2026'))]
    expect(Math.abs(middle(mark) - middle(row))).toBeLessThanOrEqual(1)

    for (const target of [projectRow('Taxes 2026'), projectRow(longName)]) {
      expect(right(await box(target))).toBeLessThanOrEqual(sidebarWidth)
    }
    const [longRow, long] = [await box(projectRow(longName)), await nameBox(projectRow(longName), longName)]
    expect(right(long)).toBeLessThanOrEqual(right(longRow) - actionsWidth)

    // Its name ends before the title bar's buttons, and the page doesn't scroll sideways.
    const buttons = mainWindow.getByRole('button', { name: 'Side panel', exact: true })
    const scroller = mainWindow.getByRole('main').locator('[data-scroller]')
    const fits = async (): Promise<void> => {
      await settled()
      expect(right(await box(heading))).toBeLessThanOrEqual((await box(buttons)).x)
      expect(await scroller.evaluate((element) => element.scrollWidth - element.clientWidth)).toBe(0)
    }
    await fits()
    await mainWindow.keyboard.press('Control+b')
    await expect(mainWindow.locator('#sidebar')).toHaveAttribute('data-state', 'closed')
    await fits()
    await mainWindow.keyboard.press('Control+b')
    await expect(mainWindow.locator('#sidebar')).toHaveAttribute('data-state', 'open')
    await settled()
  })
}

test('five folded projects leave Chats on screen in the smallest window', async () => {
  for (const name of ['Kitchen', 'Garden', 'Thesis']) await core('POST', '/api/projects', { name })
  for (const name of ['Kitchen', 'Garden', 'Thesis', 'Taxes 2026', longName]) {
    await expect(projectRow(name)).toBeVisible()
  }
  await chevron('Taxes 2026').click()
  await expect(chevron('Taxes 2026')).toHaveAttribute('aria-expanded', 'false')

  const heading = await box(mainWindow.getByRole('heading', { level: 2, name: 'Chats' }))
  const list = await box(mainWindow.locator('#sidebar .overflow-y-auto'))

  expect(await mainWindow.evaluate(() => innerHeight)).toBeLessThanOrEqual(windowMinSize.height)
  expect(heading.y).toBeGreaterThanOrEqual(list.y)
  expect(heading.y + heading.height).toBeLessThanOrEqual(list.y + list.height)
})

/** The bodies of the chat requests the fake model server saw, as their JSON lines. */
async function requests(): Promise<string[]> {
  const log = await readFile(join(workDir, 'requests.jsonl'), 'utf8').catch(() => '')
  return log.split('\n').filter((line) => line !== '')
}

const rowActions = (name: string): Locator =>
  mainWindow.locator('#sidebar').getByRole('button', { name: `Actions for ${name}`, exact: true })

test('a chat is moved into a project, answered with its instructions, and goes with it', async () => {
  test.slow()
  await resize({ width: 1200, height: 800 })
  const instructions = 'Always quote the form number.'
  await newChat('Move me')
  await newChat('Stays outside')
  await newProject('Flow')

  await chats().getByTitle('Move me').hover()
  await rowActions('Move me').click()
  await mainWindow.getByRole('menuitem', { name: 'Move to project' }).click()
  await mainWindow.getByRole('menuitemradio', { name: 'Flow', exact: true }).click()
  await expect(projects().getByTitle('Move me')).toBeVisible()
  await expect(chats().getByTitle('Move me')).toHaveCount(0)

  const field = mainWindow.getByRole('textbox', { name: 'Instructions' })
  await field.fill(instructions)
  await field.press('Tab')
  await expect
    .poll(async () => {
      const list = await core<{ projects: { instructions: string }[] }>('GET', '/api/projects')
      return list.projects.some((item) => item.instructions === instructions)
    })
    .toBe(true)

  await mainWindow.getByRole('main').getByRole('button', { name: 'New chat', exact: true }).click()
  await expect(mainWindow.getByRole('button', { name: 'Project Flow' })).toBeVisible()
  const message = mainWindow.getByRole('textbox', { name: 'Message' })
  await expect(message).toBeFocused()
  await message.fill('Question in Flow')
  await message.press('Enter')
  await expect
    .poll(async () =>
      (await requests()).some((line) => line.includes('Question in Flow') && line.includes(instructions))
    )
    .toBe(true)

  await projectRow('Flow').hover()
  await rowActions('Flow').click()
  await mainWindow.getByRole('menuitem', { name: 'Delete' }).click()
  const dialog = mainWindow.getByRole('dialog', { name: 'Delete project' })
  await expect(dialog).toContainText('Its 2 chats and instructions are deleted too.')
  await dialog.getByRole('button', { name: 'Delete' }).click()

  await expect(projectRow('Flow')).toHaveCount(0)
  await expect(mainWindow.locator('#sidebar').getByTitle('Move me')).toHaveCount(0)
  await expect(mainWindow.locator('#sidebar').getByTitle('Question in Flow')).toHaveCount(0)
  await expect(chats().getByTitle('Stays outside')).toBeVisible()
  await expect(message).toBeVisible()
})

const titleBarButtons = 176
const longTitle =
  'What the standard deduction is this year and which receipts to keep for the next one, in detail'
const inUse = 'There is already a project with this name.'

const rounded = ({ x, y, width, height }: Box): Box => ({
  x: Math.round(x),
  y: Math.round(y),
  width: Math.round(width),
  height: Math.round(height)
})

const inner = (): Promise<{ width: number; height: number }> =>
  mainWindow.evaluate(() => ({ width: innerWidth, height: innerHeight }))

async function insideWindow(target: Locator): Promise<Box> {
  const found = await box(target)
  const { width, height } = await inner()
  expect(found.x).toBeGreaterThanOrEqual(0)
  expect(found.y).toBeGreaterThanOrEqual(0)
  expect(right(found)).toBeLessThanOrEqual(width)
  expect(found.y + found.height).toBeLessThanOrEqual(height)
  return found
}

/** It takes a click at its middle, and the title bar's drag region doesn't have it. */
async function clickable(target: Locator): Promise<void> {
  const found = await target.evaluate((element) => {
    const { x, y, width, height } = element.getBoundingClientRect()
    const hit = document.elementFromPoint(x + width / 2, y + height / 2)
    return {
      hit: element === hit || element.contains(hit),
      region: getComputedStyle(element).getPropertyValue('-webkit-app-region')
    }
  })
  expect(found).toEqual({ hit: true, region: 'no-drag' })
}

/** All of the message is drawn: nothing cuts it or lies over its corners. */
async function whole(target: Locator): Promise<Box> {
  await expect(target).toHaveText(inUse)
  const found = await insideWindow(target)
  const cut = await target.evaluate((element) => {
    const { left, right, top, bottom } = element.getBoundingClientRect()
    const corners = [
      [left + 4, top + 4],
      [right - 4, top + 4],
      [left + 4, bottom - 4],
      [right - 4, bottom - 4]
    ]
    return {
      covered: corners.filter(([x, y]) => !element.contains(document.elementFromPoint(x, y))).length,
      overflow: element.scrollWidth - element.clientWidth
    }
  })
  expect(cut).toEqual({ covered: 0, overflow: 0 })
  return found
}

async function toggled(open: boolean, id: 'sidebar' | 'panel'): Promise<void> {
  const isOpen = async (): Promise<boolean> =>
    id === 'sidebar'
      ? (await mainWindow.locator('#sidebar').getAttribute('data-state')) === 'open'
      : (await mainWindow.getByRole('region', { name: 'Side panel' }).count()) > 0
  if ((await isOpen()) !== open) {
    if (id === 'sidebar') await mainWindow.keyboard.press('Control+b')
    else await mainWindow.getByRole('button', { name: 'Side panel', exact: true }).click()
    await expect.poll(isOpen).toBe(open)
  }
  await settled()
}

/** The header's parts from the left: nothing overlaps, the title keeps 80px, all end before the title bar's buttons. */
async function header(label: string, archived: boolean): Promise<void> {
  const main = mainWindow.getByRole('main')
  const parts: [string, Locator][] = [
    ['crumb', main.getByRole('button', { name: /^Project / })],
    ['slash', main.getByText('/', { exact: true })],
    ['title', main.getByRole('heading', { level: 1 })],
    ...(archived
      ? ([
          ['archived', main.getByText('Archived', { exact: true })],
          ['unarchive', main.getByRole('button', { name: 'Unarchive' })]
        ] as [string, Locator][])
      : [])
  ]
  const boxes: [string, Box][] = []
  // Only a row without room for a name one could read leaves the project out, and then all of it.
  const named = await parts[0][1].isVisible()
  for (const [name, target] of named ? parts : parts.slice(2)) boxes.push([name, rounded(await box(target))])
  if (named) expect(boxes[0][1].width).toBeGreaterThanOrEqual(60)
  const panel = mainWindow.getByRole('region', { name: 'Side panel' })
  const panelOpen = (await panel.count()) > 0
  const end = panelOpen ? (await box(panel)).x : (await inner()).width - titleBarButtons
  console.log(
    `${label}: ends at ${Math.max(...boxes.map(([, found]) => right(found)))} of ${Math.round(end)}; ` +
      boxes.map(([name, found]) => `${name} ${found.x}+${found.width}`).join(', ')
  )
  boxes.slice(1).forEach(([, found], i) => expect(found.x).toBeGreaterThanOrEqual(right(boxes[i][1]) - 1))
  for (const [, found] of boxes) expect(right(found)).toBeLessThanOrEqual(end + 1)
  expect(boxes.find(([name]) => name === 'title')![1].width).toBeGreaterThanOrEqual(80)
}

for (const size of [{ width: 1200, height: 800 }, windowMinSize]) {
  const at = `${size.width}×${size.height}`
  test(`the menus, the header, the dialog and the rename error fit ${at}`, async () => {
    test.slow()
    await resize(size)
    await toggled(true, 'sidebar')
    type Project = { id: string; name: string }
    const listed = async (): Promise<Project[]> =>
      (await core<{ projects: Project[] }>('GET', '/api/projects')).projects
    for (let i = (await listed()).length; i < 12; i++) {
      await core('POST', '/api/projects', { name: `Filler ${i}` })
    }
    const long = (await listed()).find(({ name }) => name === longName)!

    // 1. The submenu of the sidebar's last row.
    const title = `Last row ${at}`
    const id = await newChat(title)
    await core('PATCH', `/api/chats/${id}`, { archived: true })
    const archived = mainWindow.locator('#sidebar').getByRole('button', { name: 'Archived' })
    if ((await archived.getAttribute('aria-expanded')) !== 'true') await archived.click()
    const last = mainWindow.locator('#sidebar [data-chat-row]').last()
    await last.scrollIntoViewIfNeeded()
    await last.hover()
    await rowActions((await last.getAttribute('title'))!).click()
    await mainWindow.getByRole('menuitem', { name: 'Move to project' }).click()
    const create = mainWindow.getByRole('menuitem', { name: 'New project…' })
    await expect(create).toBeVisible()
    const submenu = mainWindow.getByRole('menu').last()
    await submenu.evaluate((element) =>
      Promise.allSettled(element.getAnimations().map((animation) => animation.finished))
    )
    const [menuBox, createBox] = [await insideWindow(submenu), await insideWindow(create)]
    const names = mainWindow.getByRole('menuitemradio').first().locator('..')
    const scroll = await names.evaluate(({ scrollHeight, clientHeight }) => ({ scrollHeight, clientHeight }))
    console.log(
      `${at} submenu ${JSON.stringify(rounded(menuBox))}, New project… ${JSON.stringify(rounded(createBox))}, ` +
        `names ${scroll.scrollHeight} in ${scroll.clientHeight}`
    )
    expect(scroll.scrollHeight).toBeGreaterThan(scroll.clientHeight)
    await mainWindow.keyboard.press('Escape')
    await mainWindow.keyboard.press('Escape')
    await expect(mainWindow.getByRole('menu')).toHaveCount(0)

    // 2 and 3. The header of a chat with a long title in the project with the long name.
    const chatId = await newChat(`${longTitle} ${at}`)
    await core('PATCH', `/api/chats/${chatId}`, { projectId: long.id })
    await projectRow(longName).click()
    await mainWindow.getByRole('main').getByTitle(`${longTitle} ${at}`).click()
    const crumb = mainWindow.getByRole('button', { name: `Project ${longName}` })
    await expect(crumb).toBeVisible()
    for (const isArchived of [false, true]) {
      await core('PATCH', `/api/chats/${chatId}`, { archived: isArchived })
      await expect(mainWindow.getByRole('button', { name: 'Unarchive' })).toHaveCount(isArchived ? 1 : 0)
      for (const sidebar of [true, false]) {
        for (const panel of [false, true]) {
          // A narrow window has room for one of the two: the second to open closes the first.
          await toggled(panel, 'panel')
          await toggled(sidebar, 'sidebar')
          const sidebarIs = await mainWindow.locator('#sidebar').getAttribute('data-state')
          const panelIs = (await mainWindow.getByRole('region', { name: 'Side panel' }).count()) > 0
          await header(
            `${at} ${isArchived ? 'archived' : 'open'} sidebar=${sidebarIs} panel=${panelIs}`,
            isArchived
          )
          // At the smallest window the open panel leaves an archived chat's title no room for its project.
          const tight = isArchived && panelIs && size === windowMinSize
          await expect(crumb).toBeVisible({ visible: !tight })
          if (!tight) await clickable(crumb)
          if (isArchived) await clickable(mainWindow.getByRole('button', { name: 'Unarchive' }))
        }
      }
    }
    await toggled(false, 'panel')
    await toggled(true, 'sidebar')
    // A short name stays whole beside the long title of an archived chat.
    await core('PATCH', `/api/projects/${long.id}`, { name: 'Taxes 2026 b' })
    const short = mainWindow.getByRole('button', { name: 'Project Taxes 2026 b' })
    await expect(short).toBeVisible()
    expect(await short.evaluate((element) => element.scrollWidth - element.clientWidth)).toBe(0)
    await core('PATCH', `/api/projects/${long.id}`, { name: longName })

    // 3 and 4. The page's … and name field, and the message in both places.
    await projectRow(longName).click()
    const main = mainWindow.getByRole('main')
    const actions = main.getByRole('button', { name: `Actions for ${longName}` })
    await clickable(actions)
    const rename = async (): Promise<void> => {
      await mainWindow.getByRole('menuitem', { name: 'Rename' }).click()
    }
    await actions.click()
    await rename()
    const name = main.getByRole('textbox', { name: 'Project name' })
    await expect(name).toBeFocused()
    await clickable(name)
    await name.fill('Taxes 2026')
    await name.press('Enter')
    console.log(`${at} title row error ${JSON.stringify(rounded(await whole(main.getByRole('alert'))))}`)
    await name.press('Escape')

    // Another of the rows the sidebar draws.
    const other = projects().locator('[data-project-row]').nth(1)
    await other.hover()
    await rowActions((await other.getAttribute('title'))!).click()
    await rename()
    const rowField = mainWindow.locator('#sidebar').getByRole('textbox', { name: 'Project name' })
    await expect(rowField).toBeFocused()
    await rowField.fill(longName)
    await rowField.press('Enter')
    const rowError = await whole(mainWindow.locator('#sidebar').getByRole('alert'))
    console.log(`${at} sidebar error ${JSON.stringify(rounded(rowError))}`)
    expect(right(rowError)).toBeLessThanOrEqual(sidebarWidth)
    await rowField.press('Escape')

    // 5. The delete dialog of the 80-character name.
    await actions.click()
    await mainWindow.getByRole('menuitem', { name: 'Delete' }).click()
    const dialog = mainWindow.getByRole('dialog', { name: 'Delete project' })
    await expect(dialog).toBeVisible()
    await dialog.evaluate((element) =>
      Promise.allSettled(element.getAnimations().map((animation) => animation.finished))
    )
    console.log(`${at} delete dialog ${JSON.stringify(rounded(await insideWindow(dialog)))}`)
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(dialog).toHaveCount(0)
  })
}

const files = (): Locator => mainWindow.getByRole('main').getByRole('region', { name: 'Files' })
const fileRows = (): Locator => files().getByRole('listitem')
const opener = (name: string): Locator => files().getByRole('button', { name: `Open ${name}`, exact: true })
const addFiles = (paths: string[]): Promise<void> =>
  mainWindow.getByRole('main').locator('input[type="file"]').setInputFiles(paths)

/** Writes a file to add; its path. */
async function onDisk(name: string, content: string | Buffer): Promise<string> {
  const path = join(workDir, name)
  await writeFile(path, content)
  return path
}

/** Holds the text recognition until the returned function is called; every page then says this. */
async function holdRecognition(text: string): Promise<() => Promise<void>> {
  const { promise, resolve } = Promise.withResolvers<void>()
  await mainWindow.route('**/api/attachments/ocr', async (call) => {
    await promise
    await call.fulfill({
      json: { texts: [text], language: 'en-US', unsure: [] },
      headers: { 'Access-Control-Allow-Origin': '*' }
    })
  })
  return async () => {
    resolve()
    // The route stays: `unroute` loses a request that is held at that moment, and the next file's upload often is.
    await expect(files().getByText(/^Page \d/)).toHaveCount(0)
  }
}

async function emulateFocus(): Promise<void> {
  // The focus is emulated: taking the real one would take it from the developer.
  const cdp = await mainWindow.context().newCDPSession(mainWindow)
  await cdp.send('Emulation.setFocusEmulationEnabled', { enabled: true })
}

test("an answer's sentence leads to the project's file, until that is removed", async () => {
  test.slow()
  await emulateFocus()
  await resize({ width: 1200, height: 800 })
  await newProject('Lighthouse')
  const main = mainWindow.getByRole('main')
  const tower = [
    ...Array.from({ length: 300 }, (_, i) => `Page ${i + 1} of the album is empty.`),
    copied,
    'Visitors climb the spiral staircase during summer weekends.'
  ].join('\n\n')
  await addFiles([
    await onDisk('tower.txt', tower),
    await onDisk('paper.pdf', minimalPdf(['A paper about the tides of the northern coast.']))
  ])
  await expect(fileRows()).toHaveText(['paper.pdf', 'tower.txt'], { timeout: 20_000 })

  await main.getByRole('button', { name: 'New chat', exact: true }).click()
  const message = mainWindow.getByRole('textbox', { name: 'Message' })
  await message.fill('Which notebook did the lighthouse keeper read?')
  await message.press('Enter')
  const conversation = mainWindow.getByRole('log', { name: 'Conversation' })
  const linked = conversation.locator('[aria-description="Closest passage: tower.txt"]')
  await expect(linked).toHaveText(copied, { timeout: 20_000 })
  await expect(conversation.locator('[aria-description^="Closest passage"]')).toHaveCount(1)

  await linked.focus()
  await mainWindow.keyboard.press('Enter')
  const panel = mainWindow.getByRole('region', { name: 'Side panel' })
  await expect(panel.getByRole('tab', { name: 'tower.txt', selected: true })).toBeVisible()
  await expect(panel.locator('[data-place]').filter({ hasText: copied })).toBeVisible()
  await mainWindow.keyboard.press('Escape')
  await expect(panel).toHaveCount(0)
  await expect(linked).toBeFocused()

  await mainWindow.getByRole('button', { name: 'Project Lighthouse' }).click()
  await opener('tower.txt').hover()
  await files().getByRole('button', { name: 'Remove tower.txt' }).click()
  await expect(fileRows()).toHaveText(['paper.pdf'])
  await main.getByRole('region', { name: 'Chats' }).getByRole('listitem').getByRole('button').click()
  await expect(conversation.getByText(copied)).toBeVisible()
  await expect(conversation.locator('[aria-description^="Closest passage"]')).toHaveCount(0)
})

test('a file is still being read after a visit to a chat', async () => {
  await newProject('Scans')
  const release = await holdRecognition('what the scanned page says')
  // Too little text for a page, so it is recognised.
  await addFiles([await onDisk('scan.pdf', minimalPdf(['Short'])), await onDisk('next.txt', 'The next one.')])
  await expect(fileRows()).toHaveText(['scan.pdfPage 0 of 1', 'next.txtReading…'])

  await mainWindow.locator('#sidebar').getByRole('button', { name: 'New chat', exact: true }).click()
  await expect(mainWindow.getByRole('textbox', { name: 'Message' })).toBeVisible()
  await projectRow('Scans').click()
  await expect(fileRows()).toHaveText(['scan.pdfPage 0 of 1', 'next.txtReading…'])

  await release()
  await expect(fileRows()).toHaveText(['next.txt', 'scan.pdf'])
})

for (const size of [{ width: 1200, height: 800 }, windowMinSize]) {
  const at = `${size.width}×${size.height}`
  test(`the files of a project fit ${at}`, async () => {
    test.slow()
    await emulateFocus()
    await resize(size)
    await toggled(true, 'sidebar')
    // In capitals, so that it is wider than the page.
    const name = (label: string): string =>
      `${label} ${'OF THE EXTRAORDINARY GENERAL MEETING '.repeat(3)}`.slice(0, 96)
    const states: Pick<ProjectFile, 'index'>[] = [
      { index: { state: 'waiting' } },
      { index: { state: 'indexing', done: 42, total: 100 } },
      { index: { state: 'failed' } },
      {}
    ]
    const others = Array.from({ length: 49 }, (_, i): ProjectFile => ({
      id: `file-${i}`,
      name: `${name(`Receipt ${i}`)}.txt`,
      kind: 'text',
      mime: 'text/plain',
      size: 5,
      tokens: 2,
      ...states[i % states.length]
    }))
    // Without an embedding model core indexes nothing: the window is told of more files than core has, in every state.
    let told = others.slice(0, states.length)
    const route = '**/api/projects/*/files'
    await mainWindow.route(route, async (call) => {
      if (call.request().method() !== 'GET') return call.continue()
      const response = await call.fetch()
      const list = (await response.json()) as { files: ProjectFile[] }
      await call.fulfill({ response, json: { ...list, files: [...list.files, ...told] } })
    })
    await newProject(`Files ${at}`)
    await expect(fileRows()).toHaveCount(states.length)

    const release = await holdRecognition('what the scanned page says')
    const added = `${name('Minutes')}.pdf`
    expect(added).toHaveLength(100)
    await addFiles([await onDisk(added, minimalPdf(['Short'])), await onDisk('photo.png', 'x')])
    const ends = ['Page 0 of 1', 'Waiting', 'Indexing 42%', 'Found by its words only']
    await expect(files().getByText(ends[0])).toBeVisible()

    const scroller = mainWindow.getByRole('main').locator('[data-scroller]')
    const sideways = (): Promise<number> =>
      scroller.evaluate((element) => element.scrollWidth - element.clientWidth)
    const row = (file: string): Locator =>
      fileRows().filter({ has: mainWindow.getByTitle(file, { exact: true }) })
    /** Where the end texts end; each file's name is cut before its own. */
    const edges = async (): Promise<number[]> => {
      const found: number[] = []
      for (const end of ends) {
        const text = files().getByText(end)
        const title = fileRows().filter({ hasText: end }).locator('[title]')
        const [textBox, titleBox] = [await box(text), await box(title)]
        expect(right(titleBox)).toBeLessThanOrEqual(textBox.x)
        expect(await title.evaluate((element) => element.scrollWidth > element.clientWidth)).toBe(true)
        found.push(right(textBox))
      }
      return found
    }

    // 1. The end texts stand on one edge, also while a row's remove button shows.
    const quiet = await edges()
    await row(others[0].name).hover()
    const hovered = await edges()
    for (const edge of [...quiet, ...hovered]) expect(edge).toBeCloseTo(quiet[0], 1)
    expect(await sideways()).toBe(0)

    // 2. A row is as high while its file is read as once it is there.
    const heights = [(await box(row(added))).height]
    told = others
    await release()
    await expect(opener(added)).toBeVisible()
    heights.push((await box(row(added))).height)
    expect(heights[1]).toBe(heights[0])

    // 3. The last of 50 files is whole above the window's edge, and the page says that it is full.
    await expect(fileRows()).toHaveCount(51)
    await expect(files().getByText(/^This project has 50 files, the most it can hold\./)).toBeVisible()
    await expect(files().getByRole('button', { name: 'Add files' })).toBeDisabled()
    await scroller.evaluate((element) => element.scrollTo(0, element.scrollHeight))
    const last = await insideWindow(fileRows().last())
    const { height } = await inner()
    expect(await sideways()).toBe(0)

    // 4. The file in the side panel, and the focus back on its name.
    await opener(added).click()
    const panel = mainWindow.getByRole('region', { name: 'Side panel' })
    await expect(panel.getByRole('tab', { name: added, selected: true })).toBeVisible()
    await expect(panel.getByRole('tabpanel').locator('canvas').first()).toBeVisible()
    await settled()
    const panelBox = await insideWindow(panel)
    await mainWindow.keyboard.press('Escape')
    await expect(panel).toHaveCount(0)
    await expect(opener(added)).toBeFocused()

    console.log(
      `${at} files: end texts at ${[...quiet, ...hovered].map((edge) => edge.toFixed(1)).join(' ')}; ` +
        `row ${heights.join(' then ')}; last row ends at ${last.y + last.height} of ${height}; ` +
        `panel ${JSON.stringify(rounded(panelBox))}`
    )
    await mainWindow.unroute(route)
  })
}
