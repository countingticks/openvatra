// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { registerFilesIpc } from '../../../src/main/ipc/files'
import { createSenderCheck } from '../../../src/main/ipc/sender'
import type { AppWindow } from '../../../src/main/window'
import { ipcChannels } from '../../../src/shared/ipc'

const { handlers, openPath, mkdir, calls } = vi.hoisted(() => ({
  handlers: new Map<string, (event: unknown, ...args: unknown[]) => unknown>(),
  openPath: vi.fn<(path: string) => Promise<string>>(),
  mkdir: vi.fn<(path: string, options: { recursive: boolean }) => Promise<void>>(),
  calls: [] as string[]
}))
// Electron isn't there in a unit test, and electron-log needs it.
vi.mock('electron', () => ({
  ipcMain: {
    handle: (channel: string, handler: (event: unknown, ...args: unknown[]) => unknown) =>
      void handlers.set(channel, handler)
  },
  shell: { openPath },
  app: {},
  dialog: {}
}))
vi.mock('fs/promises', () => ({ mkdir, writeFile: vi.fn() }))
vi.mock('../../../src/main/logger', () => ({ log: { warn: vi.fn(), info: vi.fn() } }))
vi.mock('../../../src/main/window', () => ({ isE2eRun: () => false }))

const appUrl = 'file:///C:/OpenVatra/index.html'
const appFrame = { url: appUrl }
const appWindow = { window: {}, contents: { mainFrame: appFrame } } as unknown as AppWindow
const promptsFolder = 'C:\\Users\\ana\\data\\prompts'

beforeEach(() => {
  handlers.clear()
  calls.length = 0
  openPath.mockReset().mockImplementation(async (path) => {
    calls.push(`open ${path}`)
    return ''
  })
  mkdir.mockReset().mockImplementation(async (path) => {
    calls.push(`make ${path}`)
  })
  registerFilesIpc(
    {
      locations: { settingsFile: 'C:\\Users\\ana\\settings.json', logsFolder: 'C:\\Users\\ana\\logs' },
      promptsFolder,
      config: {} as never,
      chats: {} as never,
      sources: {} as never
    },
    createSenderCheck(appUrl, () => appWindow)
  )
})

const openFolder = async (folder: string): Promise<unknown> =>
  handlers.get(ipcChannels.filesOpenFolder)?.({ senderFrame: appFrame }, folder)

describe('opening a folder', () => {
  it('makes the prompts folder, then opens it', async () => {
    await openFolder('prompts')

    expect(mkdir).toHaveBeenCalledWith(promptsFolder, { recursive: true })
    expect(calls).toEqual([`make ${promptsFolder}`, `open ${promptsFolder}`])
  })

  it('opens the logs folder without making it', async () => {
    await openFolder('logs')

    expect(calls).toEqual(['open C:\\Users\\ana\\logs'])
  })

  it('says the folder could not be opened when it cannot be made', async () => {
    mkdir.mockRejectedValue(new Error('EPERM'))

    await expect(openFolder('prompts')).rejects.toThrow('The folder could not be opened')

    expect(openPath).not.toHaveBeenCalled()
  })
})
