import { flushSync } from 'react-dom'
import { useStore } from 'react-redux'
import { usePlatform } from '@app/platform/usePlatform'
import type { RootState } from '@app/store/store'
import type { FilesApi } from '@shared/ipc'
import { fileKind } from './fileKind'
import { focusContent } from './panelFocus'
import { fileShown, selectShownChat } from './panelSlice'

/** The hosts whose dialog is open: there is one dialog, and more than one place to ask for it. */
const asking = new WeakSet<FilesApi>()

/**
 * Lets the user pick a file on the PC and opens it in the chat's panel, also when another chat is shown by then. It
 * rejects when the file can't be opened. Undefined on a host without files.
 */
export function useOpenFile(chat: string): (() => Promise<void>) | undefined {
  const { files } = usePlatform()
  const store = useStore<RootState>()
  if (!files) return undefined

  return async () => {
    if (asking.has(files)) return
    asking.add(files)
    const picked = await files.openFile().finally(() => asking.delete(files))
    if (picked === null) return
    const { id, name } = picked
    const file = { id, name, pdf: fileKind(name) === 'pdf', opened: true }
    flushSync(() => store.dispatch(fileShown({ chat, file, place: null })))
    // What had it is gone, or shows another file now.
    if (selectShownChat(store.getState()) === chat) focusContent()
  }
}
