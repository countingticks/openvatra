import { memo, useState } from 'react'
import { flushSync } from 'react-dom'
import { FileText, FolderOpen, Globe } from 'lucide-react'
import { ipcErrorText } from '@app/lib/ipcErrorText'
import { useListProjectFilesQuery, type Attachment } from '@app/core/generated'
import { chatFiles, useRunView } from '@app/features/runs'
import { usePlatform } from '@app/platform/usePlatform'
import { useAppDispatch } from '@app/store/hooks'
import { focusAddress, focusContent } from './panelFocus'
import { fileShown, isChatId, pageOpened, panelFile, projectOfKey } from './panelSlice'
import { useOpenFile } from './useOpenFile'

const rowClass =
  'flex h-[34px] min-w-0 items-center gap-2.5 rounded-lg px-2.5 text-left outline-hidden hover:bg-accent focus-visible:bg-focus-fill'

/** What a new tab shows: any file of the PC, a web page and the text files of the chat or the project, to open one. */
export const StartPage = memo(function StartPage({ chat }: { chat: string }): React.JSX.Element | null {
  const dispatch = useAppDispatch()
  const { view } = useRunView(isChatId(chat) ? chat : undefined)
  const openFile = useOpenFile(chat)
  const [failure, setFailure] = useState<string | null>(null)
  const project = projectOfKey(chat)
  const { currentData: inProject } = useListProjectFilesQuery(
    { id: project ?? '' },
    { skip: project === null }
  )
  const files: readonly Attachment[] =
    project === null
      ? chatFiles(view?.entries ?? []).filter((file) => file.kind === 'text')
      : (inProject?.files ?? [])
  const { browser } = usePlatform()
  if (files.length === 0 && !openFile && !browser) return null

  const open = (file: Attachment): void => {
    flushSync(() => dispatch(fileShown({ chat, file: panelFile(file), place: null })))
    // The button that had it is gone.
    focusContent()
  }
  const openPage = (): void => {
    flushSync(() => dispatch(pageOpened({ chat, url: null })))
    focusAddress()
  }
  const pick = (): void => {
    setFailure(null)
    openFile?.().catch((error: unknown) => {
      console.error('Could not open the file', error)
      setFailure(ipcErrorText(error))
    })
  }

  return (
    <div className="mx-auto flex max-w-[340px] flex-col gap-0.5 pt-12">
      {openFile && (
        <button type="button" onClick={pick} className={rowClass}>
          <FolderOpen aria-hidden className="size-4 shrink-0 text-muted-foreground" />
          Open a file…
        </button>
      )}
      {failure !== null && (
        <p role="alert" className="px-2.5 py-1 text-[13px] text-destructive select-text">
          {failure}
        </p>
      )}
      {browser && (
        <button type="button" onClick={openPage} className={rowClass}>
          <Globe aria-hidden className="size-4 shrink-0 text-muted-foreground" />
          Open a web page
        </button>
      )}
      {files.length > 0 && (
        <h2 className="mt-[18px] mb-1 ml-2.5 text-xs font-medium text-muted-foreground">
          {project === null ? 'In this chat' : 'In this project'}
        </h2>
      )}
      {files.map((file) => (
        <button key={file.id} type="button" onClick={() => open(file)} className={rowClass}>
          <FileText aria-hidden className="size-4 shrink-0 text-muted-foreground" />
          <span title={file.name} className="truncate">
            {file.name}
          </span>
        </button>
      ))}
    </div>
  )
})
