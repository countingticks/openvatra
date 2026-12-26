import { useEffect, useRef, useState } from 'react'
import { Button } from '@app/ui/button'
import { useResumeDownloadMutation } from '@app/core/generated'
import { Dialog, DialogContent, DialogFooter, DialogTitle } from '@app/ui/dialog'
import { useCoreState } from '@app/core/useCoreState'
import { useAppSelector } from '@app/store/hooks'
import { selectRoute } from '@app/store/uiSlice'
import { DownloadBar } from './DownloadBar'
import { downloadName } from './downloadName'
import { downloadPercent } from './hfText'
import { progressText } from './setupText'
import { useSetup } from './useSetup'
import { useShowWelcome } from './useShowWelcome'
import { welcomeDownload } from './welcomeDownload'
import type { DownloadItem } from '@app/core/types'

/**
 * Once per start: if downloads were left unfinished by the last run, offers to continue them. "Left over" means
 * paused in the first non-empty queue we see. A download that pauses later in this run (lost connection) must have
 * been active before, so the queue was already non-empty and nothing is offered for it. What the welcome page shows
 * (its download and the engine, which its Resume continues too) is left out while that page is on screen.
 */
export function ResumeDownloadsDialog(): React.JSX.Element | null {
  const ready = useCoreState()?.status === 'ready'
  const { catalog, downloads } = useSetup()
  const showWelcome = useShowWelcome()
  // The page replaces a new chat and a project's page; a saved chat is read without it.
  const pageRoute = useAppSelector((state) => {
    const route = selectRoute(state)
    return route.tab === 'chat' && !route.chatId
  })
  const decided = useRef(false)
  const [offered, setOffered] = useState<DownloadItem[]>([])
  const [resumeDownload] = useResumeDownloadMutation()
  const resumeButton = useRef<HTMLButtonElement>(null)

  useEffect(() => {
    // The catalog is needed for the names; wait for it so the dialog never shows raw ids.
    if (decided.current || !ready || !catalog || downloads.length === 0 || showWelcome === null) return
    decided.current = true
    const onPage = showWelcome && pageRoute ? welcomeDownload(downloads) : undefined
    setOffered(
      downloads.filter(
        (item) => item.state === 'paused' && !(onPage && (item.id === onPage.id || item.id === 'engine-cuda'))
      )
    )
  }, [ready, catalog, downloads, showWelcome, pageRoute])

  if (offered.length === 0) return null

  function resume(): void {
    for (const item of offered) {
      resumeDownload({ id: item.id })
        .unwrap()
        .catch((error: unknown) => console.error('Could not resume a download', error))
    }
    setOffered([])
  }

  return (
    <Dialog open onOpenChange={(open) => !open && setOffered([])}>
      <DialogContent
        showCloseButton={false}
        initialFocus={resumeButton}
        className="flex flex-col gap-4 sm:max-w-[420px]"
      >
        <DialogTitle>Finish downloading?</DialogTitle>
        <ul className="flex max-h-[190px] flex-col gap-3.5 overflow-y-auto">
          {offered.map((item) => {
            const name = downloadName(item, catalog)
            return (
              <li key={item.id}>
                <div className="flex items-baseline justify-between gap-3">
                  <span className="min-w-0 truncate text-sm font-medium" title={name}>
                    {name}
                  </span>
                  <span className="shrink-0 text-[12.5px] text-muted-foreground tabular-nums">
                    {progressText(item)}
                  </span>
                </div>
                <DownloadBar percent={downloadPercent(item)} className="mt-2" />
              </li>
            )
          })}
        </ul>
        <DialogFooter className="mx-0 mb-0 border-t-0 bg-transparent p-0">
          <Button variant="outline" onClick={() => setOffered([])}>
            Not now
          </Button>
          <Button ref={resumeButton} onClick={resume}>
            {offered.length === 1 ? 'Resume' : 'Resume all'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
