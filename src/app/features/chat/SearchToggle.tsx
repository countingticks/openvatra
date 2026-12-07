import { Globe } from 'lucide-react'
import { useGetSearchQuery } from '@app/core/generated'
import { Hint } from '@app/ui/Hint'
import { cn } from '@app/lib/utils'
import { useChatOptions } from './useChatOptions'

/** The globe after the paperclip: turns web search on or off for the chat (decision 44). */
export function SearchToggle({ chatId }: { chatId: string | undefined }): React.JSX.Element {
  const { data: search } = useGetSearchQuery()
  const { options, set } = useChatOptions(chatId)
  const available =
    search !== undefined && (search.provider === 'searxng' || (search.provider === 'brave' && search.keySet))
  const on = options.search === true && available

  async function toggle(): Promise<void> {
    if (!available) return
    try {
      await set({ ...options, search: !on })
    } catch (error) {
      console.error('Could not change web search', error)
    }
  }

  return (
    <Hint label={available ? 'Search the web' : 'Set up web search in Settings › Chat'} describe={!available}>
      <button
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
      </button>
    </Hint>
  )
}
