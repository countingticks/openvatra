import { MoreHorizontal } from 'lucide-react'
import { ipcErrorText } from '@app/lib/ipcErrorText'
import { useGetConfigSearchQuery } from '@app/core/generated'
import { updateSearchSettings } from '@app/core/searchSettings'
import { blockedBy, siteName } from '@app/lib/siteName'
import { usePlatform } from '@app/platform/usePlatform'
import { useAppDispatch, useAppSelector } from '@app/store/hooks'
import { selectSettings, settingsChanged } from '@app/store/settingsSlice'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger
} from '@app/ui/dropdown-menu'
import { Hint } from '@app/ui/Hint'
import { cookieKeeping, viewports, viewportSizes, type KeepCookies, type Viewport } from '@shared/browser'
import { PageChoice } from './PageChoice'
import { pageMuted, pageSized, zoomed, type PanelPage, type PanelTab } from './panelSlice'
import { useOpenFile } from './useOpenFile'
import { ZoomRow } from './ZoomRow'

interface MenuAction {
  label: string
  act(): Promise<void> | void
  message?(error: unknown): string
}

const viewportNames: Record<Viewport, string> = {
  responsive: 'Responsive',
  phone: 'Phone',
  tablet: 'Tablet',
  desktop: 'Desktop'
}
const viewportChoices = viewports.map((value) => ({
  value,
  label: viewportNames[value],
  detail:
    value === 'responsive' ? undefined : `${viewportSizes[value].width} × ${viewportSizes[value].height}`
}))

const keepNames: Record<KeepCookies, string> = { quit: 'Until you quit', clear: 'Until you clear them' }
const keepChoices = cookieKeeping.map((value) => ({ value, label: keepNames[value] }))

/** What can be done with a tab's web page. */
export function PageMenu({
  chat,
  tab,
  page,
  run
}: {
  chat: string
  tab: PanelTab
  page: PanelPage
  /** Does what was chosen; a rejection is the caller's to show, in the words of `message` if it is given. */
  run(action: MenuAction['act'], message?: MenuAction['message']): void
}): React.JSX.Element {
  const { browser } = usePlatform()
  const dispatch = useAppDispatch()
  const openFile = useOpenFile(chat)
  const keepCookies = useAppSelector((state) => selectSettings(state).browser.keepCookies)
  const address = page.url || page.opened
  const search = useGetConfigSearchQuery().data?.value
  const site = siteName(address)
  const blocked = search?.blockedDomains ?? []
  const covering = site === null ? [] : blockedBy(blocked, site)
  const block = (blockedDomains: string[]): Promise<void> =>
    dispatch(updateSearchSettings({ blockedDomains }))

  const items: MenuAction[] = [
    address !== '' && {
      label: 'Copy link',
      act: () =>
        navigator.clipboard
          .writeText(address)
          .catch((error: unknown) => console.error('Could not copy', error))
    },
    // A failed page leaves nothing on screen to save.
    address !== '' &&
      browser &&
      page.failure === null && {
        label: 'Save screenshot',
        act: async () => void (await browser.saveScreenshot(tab.id)),
        message: () => "Couldn't save the screenshot."
      },
    openFile && { label: 'Open file…', act: openFile, message: ipcErrorText },
    address !== '' && browser && { label: 'Open in your browser', act: () => browser.openInBrowser(tab.id) },
    address !== '' &&
      browser &&
      page.failure !== 'file' && {
        label: page.muted ? 'Unmute tab' : 'Mute tab',
        act: () => void dispatch(pageMuted({ chat, key: tab.key, muted: !page.muted }))
      },
    search !== undefined &&
      site !== null &&
      (covering.length > 0
        ? {
            label: 'Allow in web search',
            act: () => block(blocked.filter((entry) => !covering.includes(entry))),
            message: () => "Couldn't allow this site."
          }
        : {
            label: 'Block in web search',
            act: () => block([...blocked, site]),
            message: () => "Couldn't block this site."
          })
  ].filter((item) => item !== false && item !== undefined)

  return (
    // Not modal, like the file's: a click on another button works at once.
    <DropdownMenu modal={false}>
      <Hint label="More" side="bottom">
        <DropdownMenuTrigger
          aria-label="More"
          className="grid size-7 shrink-0 place-items-center rounded-lg outline-hidden hover:bg-foreground/10 focus-visible:bg-focus-fill data-popup-open:bg-foreground/10"
        >
          <MoreHorizontal aria-hidden className="size-4" />
        </DropdownMenuTrigger>
      </Hint>
      <DropdownMenuContent align="end" className="w-56">
        {items.map(({ label, act, message }) => (
          <DropdownMenuItem key={label} className="h-7" onClick={() => run(act, message)}>
            {label}
          </DropdownMenuItem>
        ))}
        {address !== '' && (
          <>
            {items.length > 0 && <DropdownMenuSeparator />}
            <ZoomRow
              tab={tab}
              onZoom={(zoom) => run(() => void dispatch(zoomed({ chat, key: tab.key, zoom })))}
            />
            {page.failure !== 'file' && (
              <PageChoice
                label="Viewport"
                value={page.viewport}
                choices={viewportChoices}
                onChange={(viewport) => run(() => void dispatch(pageSized({ chat, key: tab.key, viewport })))}
              />
            )}
          </>
        )}
        {browser && (
          <>
            {(items.length > 0 || address !== '') && <DropdownMenuSeparator />}
            <PageChoice
              label="Keep cookies"
              value={keepCookies}
              choices={keepChoices}
              onChange={(next) => {
                if (next !== keepCookies) dispatch(settingsChanged({ browser: { keepCookies: next } }))
              }}
            />
            <DropdownMenuItem
              variant="destructive"
              className="h-7"
              onClick={() =>
                run(
                  () => browser.clearData(),
                  () => "Couldn't clear the browsing data."
                )
              }
            >
              Clear browsing data
            </DropdownMenuItem>
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
