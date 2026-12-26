import { useShowWelcome } from '@app/features/models'
import { selectShownChat } from '@app/features/panel'
import { useAppSelector } from '@app/store/hooks'

/**
 * Whose side panel is on screen: the chat's id, newChatKey or a project page's key; null outside the Chat tab and on the
 * welcome page, which a saved chat is shown without.
 */
export function usePanelChat(): string | null {
  const chat = useAppSelector(selectShownChat)
  const saved = useAppSelector(({ ui: { route } }) => route.tab === 'chat' && !!route.chatId)
  return useShowWelcome() === true && !saved ? null : chat
}
