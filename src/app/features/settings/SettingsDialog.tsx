import { useId, useLayoutEffect, useRef, useState } from 'react'
import { Box, ChevronLeft, MessageSquare, Settings, TextQuote, X, type LucideIcon } from 'lucide-react'
import { ChatSection } from './ChatSection'
import { GeneralSection } from './GeneralSection'
import { ModelsSection } from './ModelsSection'
import { PromptsSection } from './PromptsSection'
import { ModelPageTitle, useOpenModel } from '@app/features/models'
import { Dialog, DialogClose, DialogContent, DialogTitle } from '@app/ui/dialog'
import { Hint } from '@app/ui/Hint'
import { OverlayScroll } from '@app/ui/OverlayScroll'
import { cn } from '@app/lib/utils'
import { useAppDispatch, useAppSelector } from '@app/store/hooks'
import {
  modelsPageOpened,
  promptsPageOpened,
  selectModelsPage,
  selectPromptsPage,
  selectSettingsOpen,
  selectSettingsSection,
  settingsClosed,
  settingsSectionSelected,
  type SettingsSection
} from '@app/store/uiSlice'

const sections: {
  id: SettingsSection
  title: string
  icon: LucideIcon
  content: () => React.JSX.Element
}[] = [
  { id: 'general', title: 'General', icon: Settings, content: GeneralSection },
  { id: 'models', title: 'Models', icon: Box, content: ModelsSection },
  { id: 'chat', title: 'Chat', icon: MessageSquare, content: ChatSection },
  { id: 'prompts', title: 'Prompts', icon: TextQuote, content: PromptsSection }
]

const navItem =
  'flex h-8 items-center gap-2.5 rounded-sm px-2.5 text-left text-sm focus-visible:bg-focus-fill focus-visible:outline-hidden'

/**
 * Settings as a dialog over the app (design decision), not a page that replaces the chat. Base UI's Dialog keeps
 * focus inside while it's open, closes on Esc or a press on the dimmed area, and returns focus to whatever opened it.
 */
export function SettingsDialog(): React.JSX.Element {
  const open = useAppSelector(selectSettingsOpen)
  const current = useAppSelector(selectSettingsSection)
  const dispatch = useAppDispatch()
  const headingId = useId()
  const body = useRef<HTMLDivElement>(null)
  const modelsPage = useAppSelector(selectModelsPage)
  const section = sections.find((candidate) => candidate.id === current) ?? sections[0]
  const Content = section.content
  const onMore = section.id === 'models' && modelsPage.page === 'more'
  const onModel = section.id === 'models' && modelsPage.page === 'model'
  const promptsPage = useAppSelector(selectPromptsPage)
  const onPrompt = section.id === 'prompts' && promptsPage.page !== 'list'
  const onPage = onMore || onModel || onPrompt
  const backLabel = onPrompt ? 'Back to Prompts' : 'Back to Models'
  const openModel = useOpenModel(onModel ? modelsPage.id : null)
  const backButton = useRef<HTMLButtonElement>(null)
  let title = section.title
  if (onMore) title = 'Get more models'
  if (onModel) title = openModel?.name ?? ''
  if (onPrompt && promptsPage.page === 'edit') title = promptsPage.name
  if (onPrompt && promptsPage.page === 'new') title = promptsPage.persona ? 'New persona' : 'New prompt'

  // Read while the list is shown: swapping the page's content scrolls the viewport by itself.
  const listScroll = useRef(0)
  const lastSection = useRef<SettingsSection | undefined>(undefined)
  // A new section starts at its top, not wherever the last one was scrolled to; a page opens at its top and the
  // list comes back where it was.
  useLayoutEffect(() => {
    if (!open) {
      lastSection.current = undefined
      listScroll.current = 0
      return
    }
    const fresh = lastSection.current !== section.id
    lastSection.current = section.id
    if (fresh) listScroll.current = 0
    // The scroll area mounts a moment after the dialog opens; a new one starts at the top anyway.
    if (body.current) body.current.scrollTop = fresh || onPage ? 0 : listScroll.current
  }, [open, section.id, onPage])

  // A model's page and a saved prompt's open with Back focused; Get more models and a new prompt focus their
  // first field themselves.
  const backFocused = onModel || (onPrompt && promptsPage.page === 'edit')
  useLayoutEffect(() => {
    if (open && backFocused) backButton.current?.focus({ preventScroll: true })
  }, [open, backFocused])

  // Opened right on a new prompt, its Name takes the focus before the dialog looks at what had it, so closing would
  // leave the focus nowhere: it is noted here.
  const opensOnNew = onPrompt && promptsPage.page === 'new'
  const [wasOpen, setWasOpen] = useState(false)
  const [opener, setOpener] = useState<HTMLElement | null>(null)
  if (open !== wasOpen) {
    setWasOpen(open)
    const focused = document.activeElement
    if (open) setOpener(opensOnNew && focused instanceof HTMLElement ? focused : null)
  }

  return (
    <Dialog open={open} onOpenChange={(next) => !next && dispatch(settingsClosed())}>
      <DialogContent
        showCloseButton={false}
        // The dialog must not take the focus from a new prompt's Name.
        initialFocus={!opensOnNew}
        finalFocus={() => (opener?.isConnected && opener !== document.body ? opener : true)}
        className="flex h-[640px] max-h-[calc(100%-48px)] w-[900px] gap-0 overflow-hidden rounded-[14px] bg-popover p-0 text-popover-foreground shadow-2xl ring-border sm:max-w-[calc(100%-48px)]"
      >
        <div className="flex w-[196px] shrink-0 flex-col gap-0.5 border-r border-border bg-sidebar px-2.5 py-4">
          <DialogTitle className="px-2.5 pb-3.5 text-[15px] font-semibold">Settings</DialogTitle>
          <nav aria-label="Settings sections" className="flex flex-col gap-0.5">
            {sections.map(({ id, title, icon: Icon }) => (
              <button
                key={id}
                type="button"
                aria-current={id === section.id ? 'page' : undefined}
                onClick={() => dispatch(settingsSectionSelected(id))}
                className={cn(
                  navItem,
                  id === section.id
                    ? 'bg-accent font-medium text-foreground'
                    : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground'
                )}
              >
                <Icon aria-hidden className="size-4 shrink-0" />
                {title}
              </button>
            ))}
          </nav>
        </div>

        <section aria-labelledby={headingId} className="flex min-w-0 flex-1 flex-col">
          <OverlayScroll
            insetTop={58}
            insetBottom={12}
            className="min-h-0 flex-1"
            viewport={{
              ref: body,
              role: 'region',
              'aria-label': 'Settings body',
              className: 'size-full',
              onScroll: (event) => {
                if (!onPage) listScroll.current = event.currentTarget.scrollTop
              }
            }}
          >
            <div className="sticky top-0 z-10 flex h-[58px] items-center justify-between bg-popover px-6">
              <div className="flex min-w-0 items-center">
                {onPage && (
                  <Hint label={backLabel} side="bottom">
                    <button
                      ref={backButton}
                      type="button"
                      aria-label={backLabel}
                      onClick={() => {
                        const list = { page: 'list' } as const
                        dispatch(onPrompt ? promptsPageOpened(list) : modelsPageOpened(list))
                      }}
                      className="-ml-2.5 mr-1 grid size-8 shrink-0 place-items-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:bg-focus-fill focus-visible:text-foreground focus-visible:outline-hidden"
                    >
                      <ChevronLeft aria-hidden className="size-4" />
                    </button>
                  </Hint>
                )}
                <h2
                  id={headingId}
                  title={onModel ? modelsPage.id : undefined}
                  className="truncate text-base font-semibold"
                >
                  {title}
                </h2>
                {onModel && openModel && <ModelPageTitle model={openModel} />}
              </div>
              <Hint label="Close" shortcut="Escape" side="bottom">
                <DialogClose
                  aria-label="Close settings"
                  className="-mr-3 grid size-8 place-items-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:bg-focus-fill focus-visible:text-foreground focus-visible:outline-hidden"
                >
                  <X aria-hidden className="size-4" />
                </DialogClose>
              </Hint>
            </div>
            {/* Clips the slide, so the body never scrolls sideways while a section comes in. */}
            <div className="overflow-x-clip">
              <div
                // Keyed by the section, so a new one slides in as Get more models does; the header and the nav stay.
                key={section.id}
                className="flex animate-in flex-col px-6 pb-6 duration-180 ease-(--panel-ease) fade-in-0 slide-in-from-right-3"
              >
                <Content />
              </div>
            </div>
          </OverlayScroll>
        </section>
      </DialogContent>
    </Dialog>
  )
}
