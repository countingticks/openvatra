import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Shell } from '@app/shell/Shell'
import { selectRoute } from '@app/store/uiSlice'
import { renderWithStore } from '../../renderWithStore'

const menuButton = (): HTMLElement => screen.getByRole('button', { name: 'Menu' })

async function openMenu(): Promise<HTMLElement> {
  fireEvent.click(menuButton())
  return screen.findByRole('menu', { name: 'Menu' })
}

/** Opens ≡ → `menu` and returns that submenu. */
async function openSubmenu(menu: string): Promise<HTMLElement> {
  const root = await openMenu()
  fireEvent.click(within(root).getByRole('menuitem', { name: menu }))
  return screen.findByRole('menu', { name: menu })
}

const item = (menu: HTMLElement, name: string | RegExp): HTMLElement =>
  within(menu).getByRole('menuitem', { name })

describe('app menu', () => {
  it('sits first in the title bar, before the sidebar toggle', () => {
    renderWithStore(<Shell />)

    const names = within(screen.getByRole('banner'))
      .getAllByRole('button')
      .map((button) => button.getAttribute('aria-label'))
    expect(names.slice(0, 2)).toEqual(['Menu', 'Sidebar'])
  })

  it('opens a list of File, Edit, View, Go and Help', async () => {
    renderWithStore(<Shell />)

    const root = await openMenu()

    const names = within(root)
      .getAllByRole('menuitem')
      .map((row) => row.textContent)
    expect(names).toEqual(['File', 'Edit', 'View', 'Go', 'Help'])
  })

  it('closes with Esc', async () => {
    renderWithStore(<Shell />)
    const root = await openMenu()

    fireEvent.keyDown(root, { key: 'Escape' })

    await waitFor(() => expect(screen.queryByRole('menu', { name: 'Menu' })).not.toBeInTheDocument())
  })

  describe('File', () => {
    it('quits OpenVatra', async () => {
      const { quit } = renderWithStore(<Shell />)

      fireEvent.click(item(await openSubmenu('File'), /Quit OpenVatra/))

      expect(quit).toHaveBeenCalledOnce()
    })

    it('closes the window', async () => {
      const { appWindow } = renderWithStore(<Shell />)

      fireEvent.click(item(await openSubmenu('File'), /Close window/))

      expect(appWindow.close).toHaveBeenCalledOnce()
    })

    it('opens Settings', async () => {
      renderWithStore(<Shell />)

      fireEvent.click(item(await openSubmenu('File'), /Settings/))

      expect(await screen.findByRole('dialog', { name: 'Settings' })).toBeInTheDocument()
    })

    it('New chat opens a new chat', async () => {
      const { store } = renderWithStore(<Shell />, { lastRoute: 'code' })

      fireEvent.click(item(await openSubmenu('File'), /New chat/))

      expect(selectRoute(store.getState())).toEqual({ tab: 'chat' })
    })

    it('New temporary chat, after New chat, opens a temporary one', async () => {
      const { store } = renderWithStore(<Shell />, { lastRoute: 'code' })
      const file = await openSubmenu('File')
      const items = within(file)
        .getAllByRole('menuitem')
        .map((entry) => entry.textContent)
      expect(items.slice(0, 2)).toEqual(['New chat Ctrl+N', 'New temporary chat Ctrl+Shift+N'])

      fireEvent.click(item(file, /New temporary chat/))

      expect(selectRoute(store.getState())).toEqual({ tab: 'chat', temporary: true })
    })
  })

  describe('Edit', () => {
    it('runs the command on the field that had focus before the menu opened', async () => {
      const { appWindow } = renderWithStore(<Shell />)
      const field = document.createElement('input')
      document.body.append(field)
      field.focus()
      // What matters is where focus is when the command reaches Chromium, not when the item is clicked.
      let focusedWhenSent: Element | null = null
      appWindow.edit.mockImplementation(async () => {
        focusedWhenSent = document.activeElement
      })

      fireEvent.click(item(await openSubmenu('Edit'), /Copy/))

      await waitFor(() => expect(appWindow.edit).toHaveBeenCalledWith('copy'))
      expect(focusedWhenSent).toBe(field)
      field.remove()
    })

    it('offers undo, redo, cut, copy, paste and select all', async () => {
      renderWithStore(<Shell />)

      const names = within(await openSubmenu('Edit'))
        .getAllByRole('menuitem')
        .map((row) => row.textContent?.replace(/Ctrl\+.*/, '').trim())
      expect(names).toEqual(['Undo', 'Redo', 'Cut', 'Copy', 'Paste', 'Select all'])
    })
  })

  describe('View', () => {
    it('switches tabs, with the open one marked', async () => {
      renderWithStore(<Shell />)
      const view = await openSubmenu('View')

      expect(within(view).getByRole('menuitemradio', { name: /Chat/ })).toHaveAttribute(
        'aria-checked',
        'true'
      )
      fireEvent.click(within(view).getByRole('menuitemradio', { name: /Code/ }))

      expect(await screen.findByRole('heading', { level: 1, name: 'Code' })).toBeInTheDocument()
    })

    it('toggles the sidebar', async () => {
      renderWithStore(<Shell />)

      fireEvent.click(item(await openSubmenu('View'), /Toggle sidebar/))

      expect(screen.getByRole('button', { name: 'Sidebar' })).toHaveAttribute('aria-expanded', 'false')
    })
  })

  it('Go: Back and Forward are dimmed while there is no history', async () => {
    renderWithStore(<Shell />)
    const go = await openSubmenu('Go')

    expect(item(go, /Back/)).toHaveAttribute('aria-disabled', 'true')
    expect(item(go, /Forward/)).toHaveAttribute('aria-disabled', 'true')
  })

  it('Help: opens the logs folder by name', async () => {
    const { openFolder } = renderWithStore(<Shell />)

    fireEvent.click(item(await openSubmenu('Help'), /Open logs folder/))

    expect(openFolder).toHaveBeenCalledWith('logs')
  })

  describe('Alt', () => {
    it('on its own opens the menu', async () => {
      renderWithStore(<Shell />)

      fireEvent.keyDown(window, { key: 'Alt', altKey: true })
      fireEvent.keyUp(window, { key: 'Alt' })

      expect(await screen.findByRole('menu', { name: 'Menu' })).toBeInTheDocument()
    })

    it('with a letter opens that menu: Alt+F → File', async () => {
      renderWithStore(<Shell />)

      fireEvent.keyDown(window, { key: 'Alt', altKey: true })
      fireEvent.keyDown(window, { key: 'f', altKey: true })

      expect(await screen.findByRole('menu', { name: 'File' })).toBeInTheDocument()
    })

    it('does nothing if another key came in between (Alt+Tab, Alt+←)', () => {
      renderWithStore(<Shell />)

      fireEvent.keyDown(window, { key: 'Alt', altKey: true })
      fireEvent.keyDown(window, { key: 'ArrowLeft', altKey: true })
      fireEvent.keyUp(window, { key: 'Alt' })

      expect(screen.queryByRole('menu', { name: 'Menu' })).not.toBeInTheDocument()
    })
  })

  describe('shortcuts', () => {
    it('Ctrl+Q quits, Ctrl+W closes the window, Ctrl+, opens Settings', async () => {
      const { quit, appWindow } = renderWithStore(<Shell />)

      fireEvent.keyDown(window, { key: 'q', ctrlKey: true })
      fireEvent.keyDown(window, { key: 'w', ctrlKey: true })
      fireEvent.keyDown(window, { key: ',', ctrlKey: true })

      expect(quit).toHaveBeenCalledOnce()
      expect(appWindow.close).toHaveBeenCalledOnce()
      expect(await screen.findByRole('dialog', { name: 'Settings' })).toBeInTheDocument()
    })
  })
})

describe('app menu on a host without some members', () => {
  it('has no Quit item and Ctrl+Q does nothing without quit', async () => {
    const { quit } = renderWithStore(<Shell />, {}, { omit: ['quit'] })

    expect(within(await openSubmenu('File')).queryByRole('menuitem', { name: /Quit OpenVatra/ })).toBeNull()
    const prevented = !fireEvent.keyDown(window, { key: 'q', ctrlKey: true, cancelable: true })

    expect(quit).not.toHaveBeenCalled()
    expect(prevented).toBe(false)
  })

  it('has no Edit menu, no Close window and no Ctrl+W without window', async () => {
    const { appWindow } = renderWithStore(<Shell />, {}, { omit: ['window'] })

    const root = await openMenu()
    expect(within(root).queryByRole('menuitem', { name: 'Edit' })).toBeNull()
    fireEvent.click(within(root).getByRole('menuitem', { name: 'File' }))
    const file = await screen.findByRole('menu', { name: 'File' })
    expect(within(file).queryByRole('menuitem', { name: /Close window/ })).toBeNull()
    const prevented = !fireEvent.keyDown(window, { key: 'w', ctrlKey: true, cancelable: true })
    expect(appWindow.close).not.toHaveBeenCalled()
    expect(prevented).toBe(false)
  })

  it('still opens the menu with Alt+E, with no submenu open', async () => {
    renderWithStore(<Shell />, {}, { omit: ['window'] })

    fireEvent.keyDown(window, { key: 'Alt', altKey: true })
    fireEvent.keyDown(window, { key: 'e', altKey: true })

    expect(await screen.findByRole('menu', { name: 'Menu' })).toBeInTheDocument()
    expect(screen.queryByRole('menu', { name: 'Edit' })).toBeNull()
    expect(screen.queryByRole('menu', { name: 'File' })).toBeNull()
  })

  it('has no Open logs folder without files', async () => {
    renderWithStore(<Shell />, {}, { omit: ['files'] })

    const help = await openSubmenu('Help')

    expect(within(help).queryByRole('menuitem', { name: /Open logs folder/ })).toBeNull()
  })
})
