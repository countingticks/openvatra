// @vitest-environment node
import { join } from 'path'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { ChatExport } from '../../../src/main/core/chatExport'
import { registerFilesIpc } from '../../../src/main/ipc/files'
import { createSenderCheck } from '../../../src/main/ipc/sender'
import type { AppWindow } from '../../../src/main/window'
import { ipcChannels } from '../../../src/shared/ipc'

const { handlers, openPath, mkdir, writeFile, showSaveDialog, calls } = vi.hoisted(() => ({
  handlers: new Map<string, (event: unknown, ...args: unknown[]) => unknown>(),
  openPath: vi.fn<(path: string) => Promise<string>>(),
  mkdir: vi.fn<(path: string, options: { recursive: boolean }) => Promise<void>>(),
  writeFile: vi.fn<(path: string, text: string, encoding: string) => Promise<void>>(),
  showSaveDialog:
    vi.fn<
      (
        window: unknown,
        options: { defaultPath: string; filters: unknown[] }
      ) => Promise<{ canceled: boolean; filePath: string }>
    >(),
  calls: [] as string[]
}))
// Electron isn't there in a unit test, and electron-log needs it.
vi.mock('electron', () => ({
  ipcMain: {
    handle: (channel: string, handler: (event: unknown, ...args: unknown[]) => unknown) =>
      void handlers.set(channel, handler)
  },
  shell: { openPath },
  app: { getPath: () => 'C:\\Users\\ana\\Documents' },
  dialog: { showSaveDialog }
}))
vi.mock('fs/promises', () => ({ mkdir, writeFile }))
vi.mock('../../../src/main/logger', () => ({ log: { warn: vi.fn(), info: vi.fn() } }))
vi.mock('../../../src/main/window', () => ({ isE2eRun: () => false }))

const appUrl = 'file:///C:/OpenVatra/index.html'
const appFrame = { url: appUrl }
const appWindow = { window: {}, contents: { mainFrame: appFrame } } as unknown as AppWindow
const promptsFolder = 'C:\\Users\\ana\\data\\prompts'
const chats = {
  fileName: vi.fn<ChatExport['fileName']>(),
  read: vi.fn<ChatExport['read']>()
}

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
      chats,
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

describe('exporting a chat', () => {
  const chatId = '00000000-0000-0000-0000-000000000001'
  const exportChat = async (): Promise<unknown> =>
    handlers.get(ipcChannels.filesExportChat)?.({ senderFrame: appFrame, sender: appWindow.contents }, chatId)
  const saveAs = (filePath: string): void => {
    showSaveDialog.mockImplementation(async () => {
      calls.push('dialog')
      return { canceled: false, filePath }
    })
  }

  beforeEach(() => {
    writeFile.mockReset()
    showSaveDialog.mockReset()
    saveAs('C:\\out\\Trip.md')
    chats.fileName.mockReset().mockResolvedValue('Trip.md')
    chats.read.mockReset().mockImplementation(async (_, format) => {
      calls.push(`read ${format}`)
      return `the ${format}`
    })
  })

  it('offers Markdown, then JSON, on a name that ends in .md', async () => {
    await exportChat()

    expect(showSaveDialog.mock.calls[0]?.[1]).toMatchObject({
      defaultPath: join('C:\\Users\\ana\\Documents', 'Trip.md'),
      filters: [
        { name: 'Markdown', extensions: ['md'] },
        { name: 'JSON', extensions: ['json'] }
      ]
    })
  })

  it.each([
    ['C:\\out\\Trip.md', 'md'],
    ['C:\\out\\Trip.json', 'json'],
    ['C:\\out\\CHAT.JSON', 'json'],
    ['C:\\out\\Trip.MD', 'md'],
    ['C:\\out\\Trip.txt', 'md'],
    ['C:\\out\\Trip', 'md'],
    ['C:\\out.json\\Trip', 'md']
  ])('saves %s as %s, read from core after the dialog', async (path, format) => {
    saveAs(path)

    expect(await exportChat()).toBe(true)

    expect(calls).toEqual(['dialog', `read ${format}`])
    expect(writeFile).toHaveBeenCalledWith(path, `the ${format}`, 'utf8')
  })

  it('reads and writes nothing when the user cancels', async () => {
    showSaveDialog.mockResolvedValue({ canceled: true, filePath: '' })

    expect(await exportChat()).toBe(false)

    expect(chats.read).not.toHaveBeenCalled()
    expect(writeFile).not.toHaveBeenCalled()
  })

  it("rejects with core's message, before the dialog or after it", async () => {
    chats.read.mockRejectedValue(new Error('core is gone'))
    await expect(exportChat()).rejects.toThrow('core is gone')

    chats.fileName.mockRejectedValue(new Error('no such chat'))
    showSaveDialog.mockClear()
    await expect(exportChat()).rejects.toThrow('no such chat')
    expect(showSaveDialog).not.toHaveBeenCalled()
    expect(writeFile).not.toHaveBeenCalled()
  })

  it('says the file could not be saved when writing fails', async () => {
    writeFile.mockRejectedValue(new Error('EPERM'))

    await expect(exportChat()).rejects.toThrow('The file could not be saved')
  })
})
