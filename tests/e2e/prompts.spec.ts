import { execFile } from 'child_process'
import { mkdir, mkdtemp, readdir, readFile, rm, writeFile } from 'fs/promises'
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

// Nothing here deletes a prompt (it would land in the developer's Recycle Bin) or opens the folder (Explorer).
let app: ElectronApplication
let page: Page
let userDataDir: string

const folder = (): string => join(userDataDir, 'data', 'prompts')
const sizes = [{ width: 1200, height: 800 }, windowMinSize]

async function resize(size: { width: number; height: number }): Promise<void> {
  await app.evaluate(
    ({ BaseWindow }, { width, height }) => BaseWindow.getAllWindows()[0].setSize(width, height),
    size
  )
  await expect.poll(() => page.evaluate(() => innerWidth)).toBeLessThanOrEqual(size.width)
}

test.describe('in Settings', () => {
  const files = (): Promise<string[]> => readdir(folder()).then((names) => names.sort())
  const read = (file: string): Promise<string> => readFile(join(folder(), file), 'utf8')
  const dialog = (): Locator => page.getByRole('dialog', { name: 'Settings' })
  const body = (): Locator => dialog().getByRole('region', { name: 'Settings body' })
  const row = (name: string): Locator => dialog().getByRole('button', { name: new RegExp(`^${name}`) })
  /** What the window hears when Windows activates it; the test window is never activated. */
  const windowFocused = (): Promise<void> =>
    page.evaluate(() => void window.dispatchEvent(new Event('focus')))

  test.beforeAll(async () => {
    userDataDir = await createUserDataDir()
    app = await electron.launch({ args: appArgs(userDataDir) })
    page = await app.firstWindow()
    await waitForCore(userDataDir)
    await page.getByRole('button', { name: 'Settings' }).click()
    await dialog().getByRole('button', { name: 'Prompts', exact: true }).click()
  })

  test.afterAll(async () => {
    await app.close()
    await removeUserDataDir(userDataDir)
  })

  test('a prompt made in Settings is a file, and a rename renames it', async () => {
    await dialog().getByRole('button', { name: 'New prompt' }).click()
    await expect(dialog().getByRole('textbox', { name: 'Name' })).toBeFocused()
    await dialog().getByRole('textbox', { name: 'Name' }).fill('summary')
    await dialog().getByRole('textbox', { name: 'Description' }).fill('Five points')
    await dialog().getByRole('textbox', { name: 'Text' }).fill('Summarise {{text}}')
    await page.keyboard.press('Control+s')

    await expect(row('summary')).toBeFocused()
    expect(await files()).toEqual(['summary.md'])
    expect(await read('summary.md')).toContain('description: Five points')
    expect(await read('summary.md')).toContain('Summarise {{text}}')

    await row('summary').click()
    await dialog().getByRole('textbox', { name: 'Name' }).fill('digest')
    await dialog().getByRole('button', { name: 'Save' }).click()

    await expect(row('digest')).toBeFocused()
    expect(await files()).toEqual(['digest.md'])
  })

  test('what another program writes shows once the window has the focus again', async () => {
    const text = await read('digest.md')
    await writeFile(join(folder(), 'digest.md'), text.replace('Five points', 'Written elsewhere'))
    await windowFocused()
    await expect(row('digest')).toContainText('Written elsewhere')

    await writeFile(join(folder(), 'broken.md'), '---\ndescription: x\nnot a field\n---\ntext\n')
    await windowFocused()
    await expect(dialog().getByText(/^Line 3: /)).toBeVisible()
  })

  test('long names, texts and questions fit, at the usual size and the smallest', async () => {
    const long = 'a-persona-with-the-longest-name-there-is'
    const description = 'A description that goes on and on. '.repeat(4).slice(0, 120)
    await writeFile(
      join(folder(), `${long}.md`),
      `---\ndescription: ${description}\npersona: true\n---\nBe brief.\n`
    )
    await writeFile(join(folder(), 'huge.md'), 'word '.repeat(4000))
    await writeFile(join(folder(), 'A file name that is not a name for a prompt, at all.md'), 'text')
    await windowFocused()
    await expect(row(long)).toBeVisible()

    for (const size of sizes) {
      await resize(size)

      // No row is wider than the body. Polled: a page slides in from the side.
      await expect.poll(() => body().evaluate((e) => e.scrollWidth - e.clientWidth)).toBe(0)
      await expect
        .poll(() =>
          body().evaluate((e) => {
            const right = e.getBoundingClientRect().left + e.clientWidth
            const rows = [...e.querySelectorAll('li, li *')]
            return Math.max(...rows.map((item) => item.getBoundingClientRect().right - right))
          })
        )
        .toBeLessThanOrEqual(0)

      // The footer of a 20,000-character text is reached by scrolling.
      await row('huge').click()
      const save = dialog().getByRole('button', { name: 'Save' })
      await body().evaluate((e) => (e.scrollTop = e.scrollHeight))
      await expect(save).toBeInViewport({ ratio: 0.99 })
      await dialog().getByRole('button', { name: 'Back to Prompts' }).click()

      // The delete question of the longest persona is whole.
      await row(long).click()
      await dialog().getByRole('button', { name: 'Delete…' }).click()
      const question = dialog().getByRole('alert')
      // Not 1: Chromium's ratio comes out a hair under it for a box on fractional pixels.
      await expect(question).toBeInViewport({ ratio: 0.99 })
      expect(await question.evaluate((e) => e.scrollWidth - e.clientWidth)).toBe(0)
      await question.getByRole('button', { name: 'Keep' }).click()
      await dialog().getByRole('button', { name: 'Back to Prompts' }).click()
    }
  })
})

test.describe('in the message box', () => {
  const run = promisify(execFile)
  /** The title row's height, which the menu stays under. */
  const titleRow = 40
  const sixty = Array.from({ length: 60 }, (_, i) => (i === 29 ? 'here {{text}} now' : `line ${i + 1}`))
  const filledSixty = sixty.join('\n').replace('{{text}}', '')
  let workDir: string

  const box = (): Locator => page.getByRole('textbox', { name: 'Message' })
  const menu = (): Locator => page.getByRole('listbox', { name: 'Commands and prompts' })
  const option = (name: string): Locator => menu().getByRole('option', { name: new RegExp(`^/${name}`) })

  /** The real core.exe is started by the app; only llama-server is replaced, by the fake server from core/testdata. */
  test.beforeAll(async () => {
    workDir = await mkdtemp(join(tmpdir(), 'openvatra-e2e-prompts-'))
    const fakeServer = join(workDir, 'fake-server.exe')
    await run('go', ['build', '-C', 'core', '-o', fakeServer, './testdata/fake-server'])
    const modelsDir = join(workDir, 'models')
    await mkdir(modelsDir)
    await writeFile(join(modelsDir, 'tiny.gguf'), ggufHeader('llama'))

    userDataDir = await createUserDataDir()
    await mkdir(folder(), { recursive: true })
    const prompt = (name: string, text: string, description = `What ${name} is for`): Promise<void> =>
      writeFile(join(folder(), `${name}.md`), `---\ndescription: ${description}\n---\n${text}\n`)
    await prompt('summary', 'Summarise these notes:\n{{text}}\nThank you.')
    await prompt('sixty', sixty.join('\n'))
    await prompt(
      'a-prompt-with-the-longest-name-of-all-12',
      'Text',
      'A description that goes on and on. '.repeat(4).slice(0, 120)
    )
    for (const name of [
      'brief',
      'checklist',
      'explain',
      'outline',
      'proofread',
      'reply',
      'rewrite',
      'translate',
      'weekly-sum'
    ]) {
      await prompt(name, 'Text')
    }

    app = await electron.launch({
      args: appArgs(userDataDir),
      env: {
        ...process.env,
        OPENVATRA_E2E: '1',
        FAKE_SERVER_REQUEST_LOG: join(workDir, 'requests.jsonl')
      }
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

  test('picking a prompt puts its text in the box, and Ctrl+Z gives the draft back', async () => {
    await box().pressSequentially('/sum')
    await expect(option('summary')).toBeVisible()

    await box().press('Enter')

    await expect(box()).toHaveValue('Summarise these notes:\n\nThank you.')
    await expect(menu()).toHaveCount(0)

    await box().press('Control+z')

    await expect(box()).toHaveValue('/sum')
    await expect(option('summary')).toBeVisible()
    await box().fill('')
  })

  test('text typed after the name, over two lines, goes where the prompt wants it', async () => {
    await box().pressSequentially('/summary first line')
    await box().press('Shift+Enter')
    await box().pressSequentially('second line')
    await expect(option('summary')).toBeVisible()

    await box().press('Enter')

    await expect(box()).toHaveValue('Summarise these notes:\nfirst line\nsecond line\nThank you.')
    await box().fill('')
  })

  test('the line the caret lands on in a long prompt is in view', async () => {
    await box().pressSequentially('/sixty')
    await expect(option('sixty')).toBeVisible()

    await box().press('Enter')

    await expect(box()).toHaveValue(filledSixty)
    const caret = await box().evaluate((e: HTMLTextAreaElement) => {
      const line = e.value.slice(0, e.selectionStart).split('\n').length - 1
      // Lines of 24 px under 5 px of padding.
      const top = 5 + line * 24
      return { line: line + 1, inView: top >= e.scrollTop && top + 24 <= e.scrollTop + e.clientHeight }
    })
    expect(caret).toEqual({ line: 30, inView: true })
    await box().fill('')
  })

  /** At both sizes: the menu's top is under the title row, its last row can be reached and no row is wider than it. */
  async function measure(): Promise<void> {
    for (const size of sizes) {
      await resize(size)
      await box().fill('/')
      await expect(option('weekly-sum')).toBeAttached()
      // The last row, one press up from the first, scrolls into view.
      await box().press('ArrowUp')
      await expect(menu().getByRole('option').last()).toHaveAttribute('aria-selected', 'true')
      const found = await menu().evaluate((e) => {
        const own = e.getBoundingClientRect()
        const rows = [...e.querySelectorAll('[role="option"]')].map((row) => row.getBoundingClientRect())
        const last = rows[rows.length - 1]
        return {
          top: Math.round(own.top),
          height: Math.round(own.height),
          rows: rows.length,
          wider: e.scrollWidth - e.clientWidth,
          past: Math.round(Math.max(...rows.map((row) => row.right - own.right))),
          lastShown: last.top >= own.top && last.bottom <= own.bottom
        }
      })
      console.log(size.width, size.height, JSON.stringify(found))
      expect(found.top).toBeGreaterThanOrEqual(titleRow)
      expect(found.height).toBeLessThanOrEqual(278)
      expect(found.wider).toBe(0)
      expect(found.past).toBeLessThanOrEqual(0)
      expect(found.lastShown).toBe(true)
      await box().fill('')
    }
    await resize(sizes[0])
  }

  test('the menu fits a new chat and a saved one, and the picked text reaches the model', async () => {
    await measure()

    await box().pressSequentially('/sixty')
    await expect(option('sixty')).toBeVisible()
    await box().press('Enter')
    await expect(box()).toHaveValue(filledSixty)
    await box().press('Enter')

    await expect(box()).toHaveAttribute('placeholder', 'Reply…')
    await expect
      .poll(() => readFile(join(workDir, 'requests.jsonl'), 'utf8').catch(() => ''), { timeout: 20_000 })
      .toContain(JSON.stringify(filledSixty).slice(1, -1))
    await expect(page.getByRole('button', { name: 'Copy answer' })).toHaveCount(1, { timeout: 20_000 })

    await measure()
  })

  const row = (): Locator => page.getByRole('button', { name: /^Persona: / })
  const modelButton = (): Locator => page.getByRole('button', { name: /^Model: / })
  const modelMenu = (): Locator => page.getByRole('dialog', { name: 'Models service' })
  const submenu = (): Locator => page.getByRole('menu')
  const gone = (): Locator => page.getByText(/^Persona not found: /)
  const persona = (name: string, text: string): Promise<void> =>
    writeFile(join(folder(), `${name}.md`), `---\npersona: true\n---\n${text}\n`)
  /** What the window hears when Windows activates it; the test window is never activated. */
  const windowFocused = (): Promise<void> =>
    page.evaluate(() => void window.dispatchEvent(new Event('focus')))

  interface Request {
    max_tokens?: number
    messages: { role: string; content: unknown }[]
  }

  /** The answer requests the fake model server saw; title requests set max_tokens, answers don't. */
  async function requests(): Promise<Request[]> {
    const log = await readFile(join(workDir, 'requests.jsonl'), 'utf8').catch(() => '')
    return log
      .split('\n')
      .filter((line) => line !== '')
      .map((line) => JSON.parse(line) as Request)
      .filter((body) => body.max_tokens === undefined)
  }

  /** Sends text and gives the request the answer was asked with, once the answer is whole. */
  async function ask(text: string, answers: number): Promise<string> {
    const before = (await requests()).length
    await box().fill(text)
    await box().press('Enter')
    await expect.poll(async () => (await requests()).length, { timeout: 20_000 }).toBeGreaterThan(before)
    await expect(page.getByRole('button', { name: 'Copy answer' })).toHaveCount(answers, { timeout: 20_000 })
    return JSON.stringify((await requests()).at(-1))
  }

  async function choose(from: string, name: string): Promise<void> {
    await modelButton().click()
    await page.getByRole('button', { name: `Persona: ${from}` }).click()
    await page.getByRole('menuitemradio', { name, exact: true }).click()
    await expect(page.getByRole('button', { name: `Persona: ${name}` })).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(submenu()).toHaveCount(0)
    await page.keyboard.press('Escape')
    await expect(modelMenu()).toHaveCount(0)
  }

  test('a persona goes from the menu to the answer, through a rename and until its file goes', async () => {
    await persona('tutor', 'Answer as a patient tutor.')
    await page.getByRole('button', { name: 'New chat', exact: true }).click()
    await expect(box()).toHaveAttribute('placeholder', 'Ask anything…')

    await choose('None', 'tutor')
    expect(await ask('first', 1)).toContain('Answer as a patient tutor.')

    await page.getByRole('button', { name: 'Settings' }).click()
    const settings = page.getByRole('dialog', { name: 'Settings' })
    await settings.getByRole('button', { name: 'Prompts', exact: true }).click()
    await settings.getByRole('button', { name: /^tutor/ }).click()
    await settings.getByRole('textbox', { name: 'Name' }).fill('teacher')
    await settings.getByRole('button', { name: 'Save' }).click()
    await expect(settings.getByRole('button', { name: /^teacher/ })).toBeFocused()
    await page.keyboard.press('Escape')
    await expect(settings).toHaveCount(0)

    expect(await ask('second', 2)).toContain('Answer as a patient tutor.')
    await expect(gone()).toHaveCount(0)

    await rm(join(folder(), 'teacher.md'))
    await windowFocused()
    await expect(page.getByText('Persona not found: teacher')).toBeVisible()

    await page.getByRole('button', { name: 'Remove the persona from this chat' }).click()
    await expect(gone()).toHaveCount(0)
    await expect(box()).toBeFocused()

    expect(await ask('third', 3)).not.toContain('Answer as a patient tutor.')
  })

  test('many personas and a long name fit, at the usual size and the smallest', async () => {
    const long = 'regulatory-compliance-review-for-housing'
    for (let i = 1; i <= 12; i++) await persona(`persona-${String(i).padStart(2, '0')}`, 'Be brief.')
    await persona(long, 'Be brief.')
    await windowFocused()
    await choose('None', long)

    for (const size of sizes) {
      await resize(size)
      await modelButton().click()
      await expect(row()).toHaveAccessibleName(`Persona: ${long}`)
      // By keyboard: Enter opens the submenu.
      await row().focus()
      await row().press('Enter')
      await expect(submenu().getByRole('menuitemradio')).toHaveCount(14)
      const manage = submenu().getByRole('menuitem', { name: 'Manage personas…' })
      await expect(manage).toBeInViewport({ ratio: 0.99 })
      // Polled: the menus grow into place.
      await expect
        .poll(() => submenu().evaluate((e) => e.getBoundingClientRect().width))
        .toBeGreaterThanOrEqual(207.5)
      const inside = (box: Element): object => {
        const r = box.getBoundingClientRect()
        return {
          left: Math.round(r.left),
          top: Math.round(r.top),
          right: Math.round(r.right),
          bottom: Math.round(r.bottom),
          inWindow: r.left >= 0 && r.top >= 0 && r.right <= innerWidth && r.bottom <= innerHeight,
          // Manage personas… is reached without scrolling the menu itself.
          scrolls: box.scrollHeight - box.clientHeight,
          wider: box.scrollWidth - box.clientWidth
        }
      }
      const found = {
        window: await page.evaluate(() => [innerWidth, innerHeight]),
        menu: await modelMenu().evaluate(inside),
        submenu: await submenu().evaluate(inside),
        names: await submenu()
          .getByRole('group')
          .evaluate((e) => ({ height: e.clientHeight, content: e.scrollHeight })),
        row: await row().evaluate((e) => {
          const [label, value] = [...e.children].map((child) => child.getBoundingClientRect())
          return { height: e.clientHeight, label: Math.round(label.width), value: Math.round(value.width) }
        })
      }
      console.log('persona menu', JSON.stringify(found))
      expect(found.menu).toMatchObject({ inWindow: true, wider: 0 })
      expect(found.submenu).toMatchObject({ inWindow: true, scrolls: 0, wider: 0 })
      expect(found.names.height).toBeLessThanOrEqual(224)

      // Escape closes the submenu alone.
      await page.keyboard.press('Escape')
      await expect(submenu()).toHaveCount(0)
      await expect(modelMenu()).toBeVisible()
      await page.keyboard.press('Escape')
      await expect(modelMenu()).toHaveCount(0)
    }

    const meter = page.getByRole('button', { name: /^Context: / })
    const boxes = async (): Promise<Record<string, unknown>> => {
      const [model, context] = await Promise.all([modelButton().boundingBox(), meter.boundingBox()])
      return { model, context }
    }
    const whole: Record<string, unknown>[] = []
    for (const size of sizes) {
      await resize(size)
      await expect(meter).toBeInViewport({ ratio: 0.99 })
      // Polled: the column eases to its width.
      let last = ''
      await expect
        .poll(async () => {
          const now = JSON.stringify(await boxes())
          const still = now === last
          last = now
          return still
        })
        .toBe(true)
      whole.push(await boxes())
    }

    await rm(join(folder(), `${long}.md`))
    await windowFocused()
    const line = page.getByText(`Persona not found: ${long}`)
    for (const [i, size] of sizes.entries()) {
      await resize(size)
      await expect(line).toBeVisible()
      await expect.poll(boxes).toEqual(whole[i])
      await expect(modelButton()).toBeInViewport({ ratio: 0.99 })
      const remove = page.getByRole('button', { name: 'Remove the persona from this chat' })
      await expect(remove).toBeInViewport({ ratio: 0.99 })
      const [text, button, model] = await Promise.all([
        line.evaluate((e) => ({ width: e.clientWidth, content: e.scrollWidth })),
        remove.boundingBox(),
        modelButton().boundingBox()
      ])
      console.log('persona gone', size.width, JSON.stringify({ text, remove: button, ...whole[i] }))
      expect(button!.x + button!.width).toBeLessThanOrEqual(model!.x)
    }
    await resize(sizes[0])
  })
})
