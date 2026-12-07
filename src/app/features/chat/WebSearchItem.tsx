import { useId } from 'react'
import { Globe } from 'lucide-react'
import { useGetSearchQuery } from '@app/core/generated'
import { DropdownMenuSwitchItem } from '@app/ui/dropdown-menu'
import { useChatOptions } from './useChatOptions'

/** In the composer's + menu: turns web search on or off for the chat, and says where to set it up when it can't run. */
export function WebSearchItem({ chatId }: { chatId: string | undefined }): React.JSX.Element {
  const { data: search } = useGetSearchQuery()
  const { options, set } = useChatOptions(chatId)
  const noteId = useId()
  const available = search?.ready === true
  const on = options.search === true && available

  async function toggle(checked: boolean): Promise<void> {
    try {
      await set({ ...options, search: checked })
    } catch (error) {
      console.error('Could not change web search', error)
    }
  }

  return (
    <>
      <DropdownMenuSwitchItem
        checked={on}
        disabled={!available}
        aria-describedby={search && !available ? noteId : undefined}
        onCheckedChange={(checked) => void toggle(checked)}
      >
        <Globe aria-hidden />
        Web search
      </DropdownMenuSwitchItem>
      {search && !available && (
        <p id={noteId} className="px-1.5 pb-1 pl-7 text-xs text-muted-foreground">
          Set up web search in Settings › Chat.
        </p>
      )}
    </>
  )
}
