import { readFile } from 'fs/promises'
import { join } from 'path'
import { _electron as electron, expect, test, type ElectronApplication, type Page } from '@playwright/test'
import { appArgs, createUserDataDir, removeUserDataDir } from './testProfile'

let app: ElectronApplication
let mainWindow: Page
let userDataDir: string

async function launch(): Promise<void> {
  // Playwright pins pages to a light prefers-color-scheme by default; null lets the page see what the app sets.
  app = await electron.launch({ args: appArgs(userDataDir), colorScheme: null })
  mainWindow = await app.firstWindow()
}

async function settingsOnDisk(): Promise<unknown> {
  return readFile(join(userDataDir, 'settings.json'), 'utf8').then(JSON.parse, () => null)
}

const isDark = (): Promise<boolean> =>
  mainWindow.evaluate(() => document.documentElement.classList.contains('dark'))
const themeSource = (): Promise<string> => app.evaluate(({ nativeTheme }) => nativeTheme.themeSource)

async function chooseTheme(name: 'System' | 'Light' | 'Dark'): Promise<void> {
  await mainWindow.getByRole('radiogroup', { name: 'Theme' }).getByRole('radio', { name }).click()
}

test.beforeAll(async () => {
  userDataDir = await createUserDataDir()
  await launch()
  await mainWindow.getByRole('button', { name: 'Settings' }).click()
})

test.afterAll(async () => {
  await app.close()
  await removeUserDataDir(userDataDir)
})

test('choosing Dark turns the whole window dark at once', async () => {
  await chooseTheme('Dark')

  await expect.poll(isDark).toBe(true)
  // Electron's own parts (title bar, scrollbars) follow the same switch.
  await expect.poll(themeSource).toBe('dark')
})

test('choosing Light turns it light again', async () => {
  await chooseTheme('Light')

  await expect.poll(isDark).toBe(false)
  await expect.poll(themeSource).toBe('light')
})

test('System follows the Windows mode', async () => {
  await chooseTheme('System')

  await expect.poll(themeSource).toBe('system')
  const windowsIsDark = await app.evaluate(({ nativeTheme }) => nativeTheme.shouldUseDarkColors)
  await expect.poll(isDark).toBe(windowsIsDark)
})

test('the theme pill slides from Dark to Light inside their boxes', async () => {
  const group = mainWindow.getByRole('radiogroup', { name: 'Theme' })
  const box = (name: 'Dark' | 'Light'): Promise<{ left: number; right: number; width: number }> =>
    group.getByRole('radio', { name }).evaluate((el) => {
      const r = el.getBoundingClientRect()
      return { left: r.left, right: r.right, width: r.width }
    })

  await chooseTheme('Dark')
  await expect.poll(isDark).toBe(true)
  const dark = await box('Dark')
  await expect
    .poll(async () => {
      const pill = await group.locator('[data-pill]').evaluate((el) => {
        const r = el.getBoundingClientRect()
        return { left: r.left, width: r.width }
      })
      return Math.abs(pill.left - dark.left) <= 1 && Math.abs(pill.width - dark.width) <= 1
    })
    .toBe(true)

  await group.evaluate((root) => {
    const w = window as unknown as { __samples: unknown[]; __run: boolean }
    w.__samples = []
    w.__run = true
    const tick = (): void => {
      if (!w.__run) return
      const pill = root.querySelector('[data-pill]')
      if (pill) {
        const r = pill.getBoundingClientRect()
        w.__samples.push({
          left: r.left,
          right: r.right,
          width: r.width,
          dark: document.documentElement.classList.contains('dark')
        })
      }
      requestAnimationFrame(tick)
    }
    requestAnimationFrame(tick)
  })
  await chooseTheme('Light')
  const samples = await mainWindow.evaluate(async () => {
    const w = window as unknown as {
      __samples: { left: number; right: number; width: number; dark: boolean }[]
      __run: boolean
    }
    await new Promise((resolve) => setTimeout(resolve, 300))
    w.__run = false
    return w.__samples
  })
  const light = await box('Light')

  expect(samples.length).toBeGreaterThan(5)
  expect(samples.slice(-3).every((s) => !s.dark)).toBe(true)
  await expect.poll(themeSource).toBe('light')
  const minLeft = Math.min(dark.left, light.left) - 1
  const maxRight = Math.max(dark.right, light.right) + 1
  const minWidth = Math.min(dark.width, light.width) - 1
  const maxWidth = Math.max(dark.width, light.width) + 1
  for (const s of samples) {
    expect(s.left).toBeGreaterThanOrEqual(minLeft)
    expect(s.right).toBeLessThanOrEqual(maxRight)
    expect(s.width).toBeGreaterThanOrEqual(minWidth)
    expect(s.width).toBeLessThanOrEqual(maxWidth)
  }
  // The slide must keep running after the colour flips, not snap to Light in that frame.
  const sliding = samples.filter((s) => !s.dark && s.left > light.left + 2 && s.left < dark.left - 2)
  expect(sliding.length).toBeGreaterThanOrEqual(3)
  const last = samples[samples.length - 1]
  expect(Math.abs(last.left - light.left)).toBeLessThanOrEqual(1)
  expect(Math.abs(last.width - light.width)).toBeLessThanOrEqual(1)
})

test('the last tab, the theme and the sidebar survive a restart', async () => {
  // Settings is still open from the tests above: pick Dark there, close it (a modal blocks the app behind it),
  // then leave the app on Automations.
  await chooseTheme('Dark')
  await mainWindow.keyboard.press('Escape')
  await expect(mainWindow.getByRole('dialog')).toBeHidden()
  await mainWindow.keyboard.press('Control+3')
  await mainWindow.getByRole('button', { name: 'Sidebar' }).click()
  await expect
    .poll(settingsOnDisk)
    .toMatchObject({ lastRoute: 'automations', theme: 'dark', sidebarOpen: false })

  await app.close()
  await launch()

  // Dark before the page paints: no white flash on the way in.
  const background = await app.evaluate(({ BrowserWindow }) =>
    BrowserWindow.getAllWindows()[0].getBackgroundColor()
  )
  expect(background.toUpperCase()).toBe('#111113')
  await expect(mainWindow.getByRole('heading', { level: 1, name: 'Automations' })).toBeVisible()
  await expect.poll(isDark).toBe(true)
  await expect(mainWindow.locator('#sidebar')).toHaveAttribute('data-state', 'closed')
})
