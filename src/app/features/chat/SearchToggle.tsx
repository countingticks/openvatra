import { useRef, useState } from 'react'
import { Globe } from 'lucide-react'
import { useGetSearchQuery, type SearchStatus } from '@app/core/generated'
import { usePlatform } from '@app/platform/usePlatform'
import { Button } from '@app/ui/button'
import { Hint } from '@app/ui/Hint'
import { Popover, PopoverContent, PopoverDescription, PopoverTitle, PopoverTrigger } from '@app/ui/popover'
import { cn } from '@app/lib/utils'
import { useChatOptions } from './useChatOptions'

/** Set once the note on what web search sends out was closed. */
export const searchNoteSeenKey = 'search.noteSeen'

/** Where the note says a search goes, for each provider. */
const sentToNames: Record<SearchStatus['provider'], string> = {
  none: '',
  duckduckgo: 'DuckDuckGo',
  brave: 'Brave',
  google: 'Google through Serper',
  tavily: 'Tavily',
  searxng: 'your SearXNG'
}

/** The globe after the paperclip: turns web search on or off for the chat (decision 44). */
export function SearchToggle({ chatId }: { chatId: string | undefined }): React.JSX.Element {
  const { data: search } = useGetSearchQuery()
  const { options, set } = useChatOptions(chatId)
  const available = search?.ready === true
  const on = options.search === true && available
  const { storage } = usePlatform()
  const [noteOpen, setNoteOpen] = useState(false)
  const ok = useRef<HTMLButtonElement>(null)
  const sentTo = search ? sentToNames[search.provider] : ''

  function closeNote(): void {
    storage.set(searchNoteSeenKey, '1')
    setNoteOpen(false)
  }

  async function toggle(): Promise<void> {
    if (!available) return
    // The note doesn't wait for the PATCH (decision 59).
    if (!on && storage.get(searchNoteSeenKey) === null) setNoteOpen(true)
    try {
      await set({ ...options, search: !on })
    } catch (error) {
      console.error('Could not change web search', error)
    }
  }

  return (
    <Popover
      open={noteOpen}
      onOpenChange={(open) => {
        // Only closing comes from the popover; the globe's own click opens it through toggle.
        if (!open) closeNote()
      }}
    >
      <Hint
        label={available ? 'Search the web' : 'Set up web search in Settings › Chat'}
        describe={!available}
      >
        <PopoverTrigger
          type="button"
          aria-label="Search the web"
          aria-pressed={on}
          aria-disabled={available ? undefined : true}
          onClick={() => void toggle()}
          className={cn(
            'grid size-[34px] shrink-0 place-items-center rounded-[10px] text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring aria-disabled:opacity-50',
            on && 'bg-accent text-foreground'
          )}
        >
          <Globe aria-hidden className="size-[18px]" />
        </PopoverTrigger>
      </Hint>
      <PopoverContent side="top" align="start" initialFocus={ok}>
        <PopoverTitle>Web search</PopoverTitle>
        <PopoverDescription>
          Your search is sent to {sentTo}, and the top pages are fetched from their sites.
        </PopoverDescription>
        <Button ref={ok} size="sm" className="self-end" onClick={closeNote}>
          OK
        </Button>
      </PopoverContent>
    </Popover>
  )
}
