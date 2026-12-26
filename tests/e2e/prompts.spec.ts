import { readdir, readFile, writeFile } from 'fs/promises'
import { join } from 'path'
import {
  _electron as electron,
  expect,
  test,
  type ElectronApplication,
  type Locator,
  type Page
} from '@playwright/test'
import { windowMinSize } from '../../src/shared/settings'
import { appArgs, createUserDataDir, removeUserDataDir, waitForCore } from './testProfile'

// Nothing here deletes a prompt (it would land in the developer's Recycle Bin) or opens the folder (Explorer).
let app: ElectronApplication
let page: Page
let userDataDir: string

const folder = (): string => join(userDataDir, 'data', 'prompts')
const files = (): Promise<string[]> => readdir(folder()).then((names) => names.sort())
const read = (file: string): Promise<string> => readFile(join(folder(), file), 'utf8')
const dialog = (): Locator => page.getByRole('dialog', { name: 'Settings' })
const body = (): Locator => dialog().getByRole('region', { name: 'Settings body' })
const row = (name: string): Locator => dialog().getByRole('button', { name: new RegExp(`^${name}`) })
/** What the window hears when Windows activates it; the test window is never activated. */
const windowFocused = (): Promise<void> => page.evaluate(() => void window.dispatchEvent(new Event('focus')))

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

  for (const size of [{ width: 1200, height: 800 }, windowMinSize]) {
    await app.evaluate(
      ({ BaseWindow }, { width, height }) => BaseWindow.getAllWindows()[0].setSize(width, height),
      size
    )
    await expect.poll(() => page.evaluate(() => innerWidth)).toBeLessThanOrEqual(size.width)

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
