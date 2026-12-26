import { app, dialog, ipcMain, shell } from 'electron'
import { mkdir, writeFile } from 'fs/promises'
import { dirname, extname, join } from 'path'
import { z } from 'zod'
import { attachableExtensions, opensInOwnApp } from '../../shared/fileTypes'
import {
  appFolders,
  ipcChannels,
  pickTargets,
  type AppFolder,
  type FileLocations,
  type OpenedFile
} from '../../shared/ipc'
import { log } from '../logger'
import { isE2eRun } from '../window'
import type { IpcDeps } from './index'
import type { SenderCheck } from './sender'

const appFolderSchema = z.enum(appFolders)
const pickTargetSchema = z.enum(pickTargets)
const chatIdSchema = z.string().regex(/^[0-9a-f-]{36}$/)
const fileIdSchema = z.string().regex(/^[0-9a-f-]{36}$/)
const linkSchema = z.tuple([
  fileIdSchema,
  // The longest path Windows takes, as in core.
  z.string().min(1).max(32_767),
  z.string().regex(/^[0-9a-f]{64}$/)
])

/** What the UI sent, or a refusal. The value stays out of the log: it may hold a path. */
function checked<T>(schema: z.ZodType<T>, value: unknown, action: string): T {
  const parsed = schema.safeParse(value)
  if (parsed.success) return parsed.data
  log.warn(`Refused to ${action} an unknown file`)
  throw new Error('Unknown file')
}

export function registerFilesIpc(
  {
    locations,
    promptsFolder,
    config,
    chats,
    sources
  }: Pick<IpcDeps, 'locations' | 'promptsFolder' | 'config' | 'chats' | 'sources'>,
  sender: SenderCheck
): void {
  const folders: Record<AppFolder, string> = {
    settings: dirname(locations.settingsFile),
    logs: locations.logsFolder,
    prompts: promptsFolder
  }

  ipcMain.handle(ipcChannels.filesLocations, (event): FileLocations => {
    sender.assertFromApp(event)
    return locations
  })

  // The UI only names what to pick; the path comes from Windows' own dialog, so it is always the user's choice.
  ipcMain.handle(ipcChannels.filesPick, async (event, target: unknown): Promise<boolean> => {
    const window = sender.senderWindow(event)
    const parsed = pickTargetSchema.safeParse(target)
    if (!parsed.success) {
      log.warn('Refused to pick an unknown path', target)
      throw new Error('Unknown path')
    }
    const chosen = parsed.data
    // Only a starting folder: the dialog still opens when core can't be read.
    const stored =
      chosen === 'llamaServer'
        ? config.getEngine().then((entry) => entry.value.path)
        : config.getLlamacpp().then((entry) => entry.value.modelsDir)
    const current = await stored.then((path) => path ?? undefined).catch(() => undefined)
    const result =
      chosen === 'llamaServer'
        ? await dialog.showOpenDialog(window, {
            title: 'Choose llama-server.exe',
            defaultPath: current,
            filters: [{ name: 'llama-server', extensions: ['exe'] }],
            properties: ['openFile']
          })
        : await dialog.showOpenDialog(window, {
            title: 'Choose the models folder',
            defaultPath: current,
            properties: ['openDirectory']
          })
    const [path] = result.filePaths
    if (result.canceled || !path) return false
    try {
      await config.setModelPath(chosen, path)
      return true
    } catch (error) {
      log.warn(`Could not set the ${chosen === 'llamaServer' ? 'llama-server path' : 'models folder'}`, error)
      // Electron sends only the message to the UI; the cause stays in main.
      throw new Error(error instanceof Error ? error.message : String(error), { cause: error })
    }
  })

  // The UI names only the chat: main reads its text from core and the path comes from Windows' own Save dialog.
  ipcMain.handle(ipcChannels.filesExportChat, async (event, chatId: unknown): Promise<boolean> => {
    const window = sender.senderWindow(event)
    const parsed = chatIdSchema.safeParse(chatId)
    if (!parsed.success) {
      log.warn('Refused to export an unknown chat', chatId)
      throw new Error('Unknown chat')
    }
    const fileName = await chats.fileName(parsed.data)
    const result = await dialog.showSaveDialog(window, {
      title: 'Export chat',
      defaultPath: join(app.getPath('documents'), fileName),
      filters: [
        { name: 'Markdown', extensions: ['md'] },
        { name: 'JSON', extensions: ['json'] }
      ]
    })
    if (result.canceled || !result.filePath) return false
    // Electron doesn't say which type was chosen: the extension does.
    const format = extname(result.filePath).toLowerCase() === '.json' ? 'json' : 'md'
    const text = await chats.read(parsed.data, format)
    try {
      await writeFile(result.filePath, text, 'utf8')
      return true
    } catch (error) {
      log.warn('Could not save the chat export', error)
      throw new Error('The file could not be saved', { cause: error })
    }
  })

  // No path is logged by the handlers below: where the user's files are is nobody else's business.
  ipcMain.handle(
    ipcChannels.filesLinkSource,
    async (event, attachmentId: unknown, path: unknown, sha256: unknown): Promise<boolean> => {
      sender.assertFromApp(event)
      const link = checked(linkSchema, [attachmentId, path, sha256], 'link')
      try {
        await sources.link(...link)
        return true
      } catch (error) {
        log.warn(`Could not link an attached file: ${error instanceof Error ? error.message : String(error)}`)
        return false
      }
    }
  )

  // The path comes from Windows' own dialog, so it is always the user's choice.
  ipcMain.handle(ipcChannels.filesOpenFile, async (event): Promise<OpenedFile | null> => {
    const window = sender.senderWindow(event)
    const result = await dialog.showOpenDialog(window, {
      title: 'Open file',
      filters: [{ name: 'Documents and text', extensions: [...attachableExtensions] }],
      properties: ['openFile']
    })
    const [path] = result.filePaths
    if (result.canceled || !path) return null
    return sources.open(path)
  })

  // Core checks the file again before it gives the path, so what Windows opens is the file the user attached.
  ipcMain.handle(ipcChannels.filesOpenInOwnApp, async (event, id: unknown): Promise<void> => {
    sender.assertFromApp(event)
    const path = await sources.verified(checked(fileIdSchema, id, 'open'))
    if (!opensInOwnApp(path)) throw new Error("This file can't be opened from here.")
    if (isE2eRun()) {
      log.info('skipped in tests: open')
      return
    }
    // openPath resolves with an error message instead of rejecting.
    const failure = await shell.openPath(path)
    if (failure) {
      log.warn(`Could not open a file in its own app: ${failure.replaceAll(path, '<path>')}`)
      throw new Error('The file could not be opened')
    }
  })

  ipcMain.handle(ipcChannels.filesShowInFolder, async (event, id: unknown): Promise<void> => {
    sender.assertFromApp(event)
    const path = await sources.verified(checked(fileIdSchema, id, 'show'))
    if (isE2eRun()) {
      log.info('skipped in tests: show')
      return
    }
    shell.showItemInFolder(path)
  })

  // The UI names one of our folders; it can never make Explorer open (or run) a path of its choosing.
  ipcMain.handle(ipcChannels.filesOpenFolder, async (event, folder: unknown): Promise<void> => {
    sender.assertFromApp(event)
    const parsed = appFolderSchema.safeParse(folder)
    if (!parsed.success) {
      log.warn('Refused to open an unknown folder', folder)
      throw new Error('Unknown folder')
    }
    // Core makes this one with the first prompt, and there is nothing to open before that.
    if (parsed.data === 'prompts') {
      try {
        await mkdir(folders.prompts, { recursive: true })
      } catch (error) {
        log.warn(
          `Could not make the prompts folder: ${error instanceof Error ? error.name : 'unknown error'}`
        )
        throw new Error('The folder could not be opened', { cause: error })
      }
    }
    // openPath resolves with an error message instead of rejecting.
    const failure = await shell.openPath(folders[parsed.data])
    if (failure) {
      log.warn(`Could not open the ${parsed.data} folder: ${failure}`)
      throw new Error('The folder could not be opened')
    }
  })
}
