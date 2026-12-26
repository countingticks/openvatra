import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { Shell } from '@app/shell/Shell'
import { navigated, selectActiveTab, selectRoute } from '@app/store/uiSlice'
import { coreWrites } from '../../fakeCoreHttp'
import { renderWithStore } from '../../renderWithStore'
import { showHint } from '../../showHint'

const sidebar = (): HTMLElement => screen.getByRole('navigation', { name: 'Main' })
const tabButton = (name: string): HTMLElement => within(sidebar()).getByRole('button', { name })

describe('Shell', () => {
  it('shows a sidebar with the three tabs in order', () => {
    renderWithStore(<Shell />)

    const names = within(sidebar())
      .getAllByRole('button')
      .map((button) => button.textContent)
    expect(names).toEqual(['Chat', 'Code', 'Automations'])
  })

  it('hints the tab name and its shortcut instead of a native title', async () => {
    renderWithStore(<Shell />)

    expect(tabButton('Chat')).not.toHaveAttribute('title')
    expect(await showHint(tabButton('Chat'))).toHaveTextContent('ChatCtrl+1')
  })

  it('opens on Chat the first time', () => {
    renderWithStore(<Shell />)

    expect(tabButton('Chat')).toHaveAttribute('aria-current', 'page')
    expect(screen.getByPlaceholderText('Ask anything…')).toBeInTheDocument()
    expect(screen.getByRole('img', { name: 'Ember, idle' })).toBeInTheDocument()
  })

  it('opens on the tab saved last time', () => {
    renderWithStore(<Shell />, { lastRoute: 'automations' })

    expect(tabButton('Automations')).toHaveAttribute('aria-current', 'page')
    expect(screen.getByRole('heading', { level: 1, name: 'Automations' })).toBeInTheDocument()
  })

  it.each(['code', 'automations'] as const)('shows Ember awake on %s', (lastRoute) => {
    renderWithStore(<Shell />, { lastRoute })

    expect(screen.getByRole('img', { name: 'Ember, idle' })).toBeInTheDocument()
  })

  it('switches tabs when a sidebar item is clicked', () => {
    renderWithStore(<Shell />)

    fireEvent.click(tabButton('Code'))

    expect(tabButton('Code')).toHaveAttribute('aria-current', 'page')
    expect(tabButton('Chat')).not.toHaveAttribute('aria-current')
    expect(screen.getByRole('heading', { level: 1, name: 'Code' })).toBeInTheDocument()
    expect(screen.getByText(/coming in a later version/i)).toBeInTheDocument()
  })

  it.each([
    ['1', 'Chat'],
    ['2', 'Code'],
    ['3', 'Automations']
  ])('Ctrl+%s opens %s', (key, name) => {
    // Start somewhere else, so Ctrl+1 really has to switch.
    renderWithStore(<Shell />, { lastRoute: key === '1' ? 'code' : 'chat' })

    fireEvent.keyDown(window, { key, ctrlKey: true })

    expect(tabButton(name)).toHaveAttribute('aria-current', 'page')
  })

  it('Ctrl+N opens the Chat tab on a new chat', () => {
    const { store } = renderWithStore(<Shell />, { lastRoute: 'code' })

    fireEvent.keyDown(window, { key: 'n', ctrlKey: true })

    expect(tabButton('Chat')).toHaveAttribute('aria-current', 'page')
    expect(selectRoute(store.getState())).toEqual({ tab: 'chat' })
  })

  it('Ctrl+Shift+N opens the Chat tab on a new temporary chat', () => {
    const { store } = renderWithStore(<Shell />, { lastRoute: 'code' })

    fireEvent.keyDown(window, { key: 'N', ctrlKey: true, shiftKey: true })

    expect(tabButton('Chat')).toHaveAttribute('aria-current', 'page')
    expect(selectRoute(store.getState())).toEqual({ tab: 'chat', temporary: true })
  })

  it('Ctrl+Shift+N leaves a temporary chat with messages for a new one', async () => {
    const { store, coreHttp } = renderWithStore(<Shell />)
    coreHttp.respond('DELETE', '/api/chats/c1', () => ({ status: 204 }))
    // Core is reached by now.
    await screen.findByText(/^(No chats yet|Chats couldn.t be loaded)$/)
    act(() => {
      store.dispatch(navigated({ tab: 'chat', chatId: 'c1', temporary: true }))
    })

    fireEvent.keyDown(window, { key: 'N', ctrlKey: true, shiftKey: true })

    expect(selectRoute(store.getState())).toEqual({ tab: 'chat', temporary: true })
    await waitFor(() =>
      expect(coreWrites(coreHttp)).toContainEqual(
        expect.objectContaining({ method: 'DELETE', path: '/api/chats/c1' })
      )
    )
  })

  it('ignores the digit without Ctrl, and Ctrl with other modifiers or digits', () => {
    renderWithStore(<Shell />)

    fireEvent.keyDown(window, { key: '2' })
    fireEvent.keyDown(window, { key: '2', ctrlKey: true, shiftKey: true })
    fireEvent.keyDown(window, { key: '2', ctrlKey: true, altKey: true })
    fireEvent.keyDown(window, { key: '5', ctrlKey: true })

    expect(tabButton('Chat')).toHaveAttribute('aria-current', 'page')
  })

  it('announces each shortcut to assistive technology', () => {
    renderWithStore(<Shell />)

    expect(tabButton('Chat')).toHaveAttribute('aria-keyshortcuts', 'Control+1')
    expect(tabButton('Automations')).toHaveAttribute('aria-keyshortcuts', 'Control+3')
  })

  it('remembers the newly opened tab in settings', async () => {
    const { saveSettings } = renderWithStore(<Shell />)

    fireEvent.click(tabButton('Automations'))

    await vi.waitFor(() => expect(saveSettings).toHaveBeenCalledWith({ lastRoute: 'automations' }))
  })

  it('stops listening for shortcuts once it is gone', () => {
    const { store, unmount } = renderWithStore(<Shell />)

    unmount()
    fireEvent.keyDown(window, { key: '3', ctrlKey: true })

    expect(selectActiveTab(store.getState())).toBe('chat')
  })

  it('has a labelled Settings row that opens the Settings dialog', async () => {
    renderWithStore(<Shell />)

    const row = screen.getByRole('button', { name: 'Settings' })
    expect(row).toHaveTextContent('Settings')
    expect(row).not.toHaveAttribute('title')
    expect(await showHint(row)).toHaveTextContent('SettingsCtrl+,')
    expect(row).toHaveAttribute('aria-keyshortcuts', 'Control+Comma')
    expect(row).toHaveAttribute('aria-haspopup', 'dialog')

    fireEvent.click(row)

    expect(await screen.findByRole('dialog', { name: 'Settings' })).toBeInTheDocument()
  })
})
