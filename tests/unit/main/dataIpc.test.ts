// @vitest-environment node
import { join } from 'path'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { CoreState } from '../../../src/shared/core'
import { DataRefusal, type DataClient } from '../../../src/main/core/dataClient'
import { registerDataIpc } from '../../../src/main/ipc/data'
import { createSenderCheck } from '../../../src/main/ipc/sender'
import type { AppWindow } from '../../../src/main/window'
import { ipcChannels } from '../../../src/shared/ipc'

type Handler = (event: unknown, ...args: unknown[]) => Promise<unknown>
type Dialog = (window: unknown, options: unknown) => Promise<object>

const { handlers, getPath, showSaveDialog, showOpenDialog, log } = vi.hoisted(() => ({
  handlers: new Map<string, Handler>(),
  getPath: vi.fn((name: string) => `C:\\Users\\ana\\${name}`),
  showSaveDialog: vi.fn<Dialog>(),
  showOpenDialog: vi.fn<Dialog>(),
  log: { warn: vi.fn(), info: vi.fn() }
}))
// Electron isn't there in a unit test, and electron-log needs it.
vi.mock('electron', () => ({
  ipcMain: { handle: (channel: string, handler: Handler) => void handlers.set(channel, handler) },
  app: { getPath },
  dialog: { showSaveDialog, showOpenDialog }
}))
vi.mock('../../../src/main/logger', () => ({ log }))

const appUrl = 'file:///C:/OpenVatra/index.html'
const appFrame = { url: appUrl }
const appWindow = { window: {}, contents: { mainFrame: appFrame } } as unknown as AppWindow
const path = 'C:\\Users\\ana\\private\\chosen.zip'
const refused = new DataRefusal('Another job is running.', 'data_busy')

/** What happened, in order. */
let calls: string[]
const data = {
  backup: vi.fn<DataClient['backup']>(),
  import: vi.fn<DataClient['import']>(),
  restore: vi.fn<DataClient['restore']>(),
  confirmRestore: vi.fn<DataClient['confirmRestore']>(),
  undoRestore: vi.fn<DataClient['undoRestore']>()
}
const restart = vi.fn<() => Promise<void>>()
let coreState: CoreState
const ready: CoreState = {
  status: 'ready',
  port: 1,
  version: '1',
  connection: { baseUrl: 'http://127.0.0.1:1', token: 't' }
}

const invoke = async (channel: string, ...args: unknown[]): Promise<unknown> =>
  handlers.get(channel)?.({ senderFrame: appFrame }, ...args)

beforeEach(() => {
  handlers.clear()
  calls = []
  coreState = ready
  log.warn.mockReset()
  log.info.mockReset()
  showSaveDialog.mockReset().mockResolvedValue({ canceled: false, filePath: path })
  showOpenDialog.mockReset().mockResolvedValue({ canceled: false, filePaths: [path] })
  for (const [name, call] of Object.entries(data))
    call.mockReset().mockImplementation(async () => void calls.push(name))
  restart.mockReset().mockImplementation(async () => void calls.push('restart'))
  registerDataIpc(
    { data, core: { state: () => coreState, restart } },
    createSenderCheck(appUrl, () => appWindow)
  )
})
afterEach(() => vi.useRealTimers())

const withDialog = [
  ['backup', ipcChannels.dataBackup, showSaveDialog, data.backup],
  ['chooseRestore', ipcChannels.dataChooseRestore, showOpenDialog, data.restore],
  ['importChats', ipcChannels.dataImportChats, showOpenDialog, data.import]
] as const
const withRestart = [
  ['confirmRestore', ipcChannels.dataConfirmRestore, data.confirmRestore],
  ['undoRestore', ipcChannels.dataUndoRestore, data.undoRestore]
] as const
const channels = [...withDialog, ...withRestart].map(([name, channel]) => [name, channel] as const)

describe('the dialogs', () => {
  it('asks where to save the backup, in Documents, under the local date', async () => {
    vi.useFakeTimers({ now: new Date(2026, 0, 5, 0, 30) })
    await invoke(ipcChannels.dataBackup)
    vi.setSystemTime(new Date(2026, 11, 26, 23, 30))
    await invoke(ipcChannels.dataBackup)

    const options = (name: string): object => ({
      title: 'Back up OpenVatra',
      defaultPath: join('C:\\Users\\ana\\documents', name),
      filters: [{ name: 'Zip archive', extensions: ['zip'] }]
    })
    expect(showSaveDialog.mock.calls).toEqual([
      [appWindow.window, options('OpenVatra-backup-2026-01-05.zip')],
      [appWindow.window, options('OpenVatra-backup-2026-12-26.zip')]
    ])
  })

  it.each([
    [ipcChannels.dataChooseRestore, 'Choose a backup', { name: 'OpenVatra backup', extensions: ['zip'] }],
    [
      ipcChannels.dataImportChats,
      'Import chats',
      { name: 'ChatGPT or Claude export', extensions: ['zip', 'json'] }
    ]
  ])('asks for one file: %s', async (channel, title, type) => {
    await invoke(channel)

    expect(showOpenDialog).toHaveBeenCalledExactlyOnceWith(appWindow.window, {
      title,
      filters: [type],
      properties: ['openFile']
    })
  })

  it.each(withDialog)(
    '%s gives core the chosen path and answers true',
    async (_name, channel, _show, call) => {
      expect(await invoke(channel, 'C:\\from\\the\\window.zip')).toBe(true)

      expect(call).toHaveBeenCalledExactlyOnceWith(path)
      expect(calls).toHaveLength(1)
    }
  )

  it.each(withDialog)('%s asks core nothing when the user cancels', async (_name, channel, show) => {
    show.mockResolvedValue({ canceled: true, filePath: '', filePaths: [] })

    expect(await invoke(channel)).toBe(false)

    expect(calls).toEqual([])
  })

  it.each(channels)('refuses %s while a dialog is open, and not after it', async (_name, channel) => {
    let close: (result: object) => void = () => {}
    showSaveDialog.mockReturnValueOnce(new Promise((resolve) => (close = resolve)))
    const first = invoke(ipcChannels.dataBackup)

    await expect(invoke(channel)).rejects.toThrow('A dialog is open already.')
    expect(calls).toEqual([])
    expect(showOpenDialog).not.toHaveBeenCalled()
    expect(showSaveDialog).toHaveBeenCalledOnce()

    close({ canceled: true, filePath: '' })
    expect(await first).toBe(false)
    await expect(invoke(channel)).resolves.not.toThrow()
    expect(calls).not.toEqual([])
  })

  it('still asks where to save when the Documents folder is missing', async () => {
    getPath.mockImplementationOnce(() => {
      throw new Error("Failed to get 'documents' path")
    })

    expect(await invoke(ipcChannels.dataBackup)).toBe(true)

    expect(showSaveDialog.mock.calls[0]?.[1]).toMatchObject({
      defaultPath: expect.stringMatching(/^OpenVatra-backup-[\d-]{10}\.zip$/)
    })
  })

  it('asks again after a dialog that failed', async () => {
    showSaveDialog.mockRejectedValueOnce(new Error('no dialog'))
    await expect(invoke(ipcChannels.dataBackup)).rejects.toThrow('no dialog')

    expect(await invoke(ipcChannels.dataBackup)).toBe(true)
  })
})

describe('the restart', () => {
  it.each(withRestart)('%s restarts core once core has marked the data', async (name, channel) => {
    await invoke(channel)

    expect(calls).toEqual([name, 'restart'])
  })

  it.each(withRestart)('%s does not restart a core that refuses', async (_name, channel, call) => {
    call.mockRejectedValue(refused)

    await expect(invoke(channel)).rejects.toThrow('Another job is running.')

    expect(restart).not.toHaveBeenCalled()
  })

  it.each<CoreState>([ready, { status: 'problem', reason: 'core exited' }])(
    'is done once core has started, or has failed to: $status',
    async (outcome) => {
      vi.useFakeTimers()
      restart.mockImplementation(async () => void (coreState = { status: 'starting' }))
      const done = vi.fn()
      void invoke(ipcChannels.dataConfirmRestore).then(done)

      await vi.advanceTimersByTimeAsync(5_000)
      expect(done).not.toHaveBeenCalled()

      coreState = outcome
      await vi.advanceTimersByTimeAsync(1_000)
      expect(done).toHaveBeenCalledOnce()
    }
  )
})

describe('what every call keeps to', () => {
  it.each(channels)('%s is refused for any other page, before anything else', async (_name, channel) => {
    const other = { senderFrame: { url: 'https://example.com/' } }

    await expect(handlers.get(channel)?.(other)).rejects.toThrow('Request refused')

    expect(showSaveDialog).not.toHaveBeenCalled()
    expect(showOpenDialog).not.toHaveBeenCalled()
    expect(calls).toEqual([])
    expect(restart).not.toHaveBeenCalled()
  })

  it.each([...withDialog.map(([name, channel, , call]) => [name, channel, call] as const), ...withRestart])(
    "%s logs a refusal by core's code, and no path",
    async (_name, channel, call) => {
      await invoke(channel)
      call.mockRejectedValue(refused)
      await expect(invoke(channel)).rejects.toThrow('Another job is running.')
      call.mockRejectedValue(new Error(`could not reach ${path}`))
      await expect(invoke(channel)).rejects.toThrow()

      expect(log.warn.mock.calls[0]?.[0]).toContain('data_busy')
      expect(JSON.stringify([...log.warn.mock.calls, ...log.info.mock.calls])).not.toContain('ana')
    }
  )
})
