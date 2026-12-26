import { Fragment } from 'react'
import { MoreHorizontal } from 'lucide-react'
import type { Source } from '@app/core/generated'
import { ipcErrorText } from '@app/lib/ipcErrorText'
import { usePlatform } from '@app/platform/usePlatform'
import { useAppDispatch } from '@app/store/hooks'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger
} from '@app/ui/dropdown-menu'
import { Hint } from '@app/ui/Hint'
import { opensInOwnApp } from '@shared/fileTypes'
import { zoomed, type PanelTab } from './panelSlice'
import { useOpenFile } from './useOpenFile'
import { ZoomRow } from './ZoomRow'

interface MenuAction {
  label: string
  act(): Promise<void> | void
  message?(error: unknown): string
}

/** What can be done with a tab's file. */
export function FileMenu({
  chat,
  tab,
  id,
  source,
  onOpen,
  run
}: {
  chat: string
  tab: PanelTab
  /** The file's id. */
  id: string
  /** Where core says the file is; undefined while it isn't known. */
  source: Source | undefined
  /** The file may have moved since the last look. */
  onOpen(): void
  /** Does what was chosen; a rejection is the caller's to show, in the words of `message` if it is given. */
  run(action: MenuAction['act'], message?: MenuAction['message']): void
}): React.JSX.Element {
  const { files } = usePlatform()
  const dispatch = useAppDispatch()
  const openFile = useOpenFile(chat)
  const path = source?.path ?? ''
  const here = files !== undefined && source?.state === 'ok'

  const groups = [
    [
      path !== '' && {
        label: 'Copy path',
        act: () =>
          navigator.clipboard
            .writeText(path)
            .catch((error: unknown) => console.error('Could not copy', error))
      },
      openFile && { label: 'Open file…', act: openFile, message: ipcErrorText }
    ],
    [
      here && opensInOwnApp(path) && { label: 'Open in its own app', act: () => files.openInOwnApp(id) },
      here && { label: 'Show in folder', act: () => files.showInFolder(id) }
    ]
  ]
    .map((group): MenuAction[] => group.filter((item) => item !== false && item !== undefined))
    .filter((group) => group.length > 0)

  return (
    // Not modal, like the message box's menu: a click on another button works at once.
    <DropdownMenu
      modal={false}
      onOpenChange={(open) => {
        if (open) onOpen()
      }}
    >
      <Hint label="More" side="bottom">
        <DropdownMenuTrigger
          aria-label="More"
          className="grid size-7 shrink-0 place-items-center rounded-lg outline-hidden hover:bg-foreground/10 focus-visible:bg-focus-fill data-popup-open:bg-foreground/10"
        >
          <MoreHorizontal aria-hidden className="size-4" />
        </DropdownMenuTrigger>
      </Hint>
      <DropdownMenuContent align="end" className="w-56">
        {groups.map((group) => (
          <Fragment key={group[0].label}>
            {group.map(({ label, act, message }) => (
              <DropdownMenuItem key={label} className="h-7" onClick={() => run(act, message)}>
                {label}
              </DropdownMenuItem>
            ))}
            <DropdownMenuSeparator />
          </Fragment>
        ))}
        <ZoomRow
          tab={tab}
          onZoom={(zoom) => run(() => void dispatch(zoomed({ chat, key: tab.key, zoom })))}
        />
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
