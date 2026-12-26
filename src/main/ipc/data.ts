import { app, dialog, ipcMain, type BaseWindow } from 'electron'
import { join } from 'path'
import { ipcChannels } from '../../shared/ipc'
import { DataRefusal } from '../core/dataClient'
import { log } from '../logger'
import type { IpcDeps } from './index'
import type { SenderCheck } from './sender'

/** How often a core that is starting again is looked at. */
const pollMs = 100

/** `OpenVatra-backup-2026-12-26.zip`, by the user's own calendar. */
function backupName(now: Date): string {
  const two = (value: number): string => String(value).padStart(2, '0')
  return `OpenVatra-backup-${now.getFullYear()}-${two(now.getMonth() + 1)}-${two(now.getDate())}.zip`
}

/** In Documents. Windows opens the dialog where it likes when that folder can't be found, as with a moved one. */
function backupPlace(name: string): string {
  try {
    return join(app.getPath('documents'), name)
  } catch {
    return name
  }
}

/**
 * The window only names the action: every path comes from Windows' own dialog, so it is always the user's choice, and
 * goes to core alone. None is logged.
 */
export function registerDataIpc({ data, core }: Pick<IpcDeps, 'data' | 'core'>, sender: SenderCheck): void {
  let dialogOpen = false

  function assertNoDialog(): void {
    if (dialogOpen) throw new Error('A dialog is open already.')
  }

  /** What the user chose in the dialog, or undefined when they cancelled. */
  async function choose(show: () => Promise<string | undefined>): Promise<string | undefined> {
    assertNoDialog()
    dialogOpen = true
    try {
      return await show()
    } finally {
      dialogOpen = false
    }
  }

  function chooseFile(
    window: BaseWindow,
    title: string,
    type: { name: string; extensions: string[] }
  ): Promise<string | undefined> {
    return choose(async () => {
      const result = await dialog.showOpenDialog(window, {
        title,
        filters: [type],
        properties: ['openFile']
      })
      return result.canceled ? undefined : result.filePaths[0]
    })
  }

  /** Runs a request to core; a failure is logged by core's code and reaches the window as core's sentence. */
  async function ask(action: string, request: () => Promise<void>): Promise<void> {
    try {
      await request()
    } catch (error) {
      const reason = error instanceof DataRefusal ? error.code : 'core could not be asked'
      log.warn(`Could not ${action}: ${reason}`)
      throw error
    }
  }

  // Core has marked the data that goes in at its next start and refuses writes until then. The restart stops it the
  // way Quit does, so an answer being written ends and temporary chats are deleted, and it doesn't count as a crash.
  async function restartCore(): Promise<void> {
    await core.restart()
    // It returns while the new core is still starting. If that one doesn't come back, the core state says so.
    while (core.state().status === 'starting') await new Promise((wake) => setTimeout(wake, pollMs))
  }

  ipcMain.handle(ipcChannels.dataBackup, async (event): Promise<boolean> => {
    const window = sender.senderWindow(event)
    const path = await choose(async () => {
      const result = await dialog.showSaveDialog(window, {
        title: 'Back up OpenVatra',
        defaultPath: backupPlace(backupName(new Date())),
        filters: [{ name: 'Zip archive', extensions: ['zip'] }]
      })
      return result.canceled ? undefined : result.filePath
    })
    if (!path) return false
    await ask('start the backup', () => data.backup(path))
    return true
  })

  ipcMain.handle(ipcChannels.dataChooseRestore, async (event): Promise<boolean> => {
    const window = sender.senderWindow(event)
    const path = await chooseFile(window, 'Choose a backup', {
      name: 'OpenVatra backup',
      extensions: ['zip']
    })
    if (!path) return false
    await ask('check the backup', () => data.restore(path))
    return true
  })

  ipcMain.handle(ipcChannels.dataImportChats, async (event): Promise<boolean> => {
    const window = sender.senderWindow(event)
    const path = await chooseFile(window, 'Import chats', {
      name: 'ChatGPT or Claude export',
      extensions: ['zip', 'json']
    })
    if (!path) return false
    await ask('import chats', () => data.import(path))
    return true
  })

  ipcMain.handle(ipcChannels.dataConfirmRestore, async (event): Promise<void> => {
    sender.assertFromApp(event)
    assertNoDialog()
    await ask('restore the backup', () => data.confirmRestore())
    log.info('core: restarting to restore a backup')
    await restartCore()
  })

  ipcMain.handle(ipcChannels.dataUndoRestore, async (event): Promise<void> => {
    sender.assertFromApp(event)
    assertNoDialog()
    await ask('undo the restore', () => data.undoRestore())
    log.info('core: restarting to undo a restore')
    await restartCore()
  })
}
