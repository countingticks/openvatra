import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { Shell } from '@app/shell/Shell'
import { exampleLocations, renderWithStore } from '../../../renderWithStore'
import { showHint } from '../../../showHint'

const gear = (): HTMLElement => screen.getByRole('button', { name: 'Settings' })
const dialog = (): HTMLElement => screen.getByRole('dialog', { name: 'Settings' })
const group = (name: string): HTMLElement => within(dialog()).getByRole('radiogroup', { name })

async function openSettings(): Promise<HTMLElement> {
  fireEvent.click(gear())
  return screen.findByRole('dialog', { name: 'Settings' })
}

describe('Settings dialog', () => {
  describe('opening and closing', () => {
    it('opens from the gear at the bottom of the sidebar, over the current tab', async () => {
      renderWithStore(<Shell />, { lastRoute: 'code' })
      expect(gear()).toHaveAttribute('aria-haspopup', 'dialog')

      await openSettings()

      // The tab stays open underneath, but a modal dialog hides it from screen readers while it's open.
      expect(screen.getByRole('heading', { level: 1, name: 'Code', hidden: true })).toBeInTheDocument()
      expect(screen.queryByRole('heading', { level: 1, name: 'Code' })).not.toBeInTheDocument()
    })

    it('opens with Ctrl+,', async () => {
      renderWithStore(<Shell />)

      fireEvent.keyDown(window, { key: ',', ctrlKey: true })

      expect(await screen.findByRole('dialog', { name: 'Settings' })).toBeInTheDocument()
    })

    it('closes with its ✕, and gives focus back to the gear', async () => {
      renderWithStore(<Shell />)
      gear().focus()
      const open = await openSettings()

      fireEvent.click(within(open).getByRole('button', { name: 'Close settings' }))

      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      await waitFor(() => expect(gear()).toHaveFocus())
    })

    it('hints its ✕ as Close with Esc, without a native title', async () => {
      renderWithStore(<Shell />)
      const open = await openSettings()
      const close = within(open).getByRole('button', { name: 'Close settings' })

      expect(close).not.toHaveAttribute('title')
      expect(await showHint(close)).toHaveTextContent('CloseEsc')
    })

    it('closes with Esc', async () => {
      renderWithStore(<Shell />)
      const open = await openSettings()

      fireEvent.keyDown(open, { key: 'Escape' })

      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    })

    it('opens on General, switches to Models, and shows where later sections will go', async () => {
      renderWithStore(<Shell />)
      const open = await openSettings()
      const sections = within(open).getByRole('navigation', { name: 'Settings sections' })

      expect(within(sections).getByRole('button', { name: 'General' })).toHaveAttribute(
        'aria-current',
        'page'
      )
      expect(within(open).getByRole('heading', { level: 2, name: 'General' })).toBeInTheDocument()
      for (const later of [/Services/, /About/]) {
        const button = within(sections).getByRole('button', { name: later })
        expect(button).toBeDisabled()
        expect(button).toHaveTextContent('Later')
      }

      fireEvent.click(within(sections).getByRole('button', { name: 'Models' }))

      expect(within(sections).getByRole('button', { name: 'Models' })).toHaveAttribute('aria-current', 'page')
      expect(within(open).getByRole('heading', { level: 2, name: 'Models' })).toBeInTheDocument()
      expect(within(open).getByRole('button', { name: 'Close settings' })).toBeInTheDocument()
    })

    it('starts a section at its top when switching from a scrolled one', async () => {
      renderWithStore(<Shell />)
      const open = await openSettings()
      const viewport = within(open).getByRole('region', { name: 'Settings body' })
      viewport.scrollTop = 120
      expect(viewport.scrollTop).toBe(120)

      fireEvent.click(
        within(within(open).getByRole('navigation', { name: 'Settings sections' })).getByRole('button', {
          name: 'Models'
        })
      )

      await waitFor(() => expect(viewport.scrollTop).toBe(0))
    })
  })

  it('lists Chat after Models and opens a section headed Chat', async () => {
    renderWithStore(<Shell />)
    const open = await openSettings()
    const sections = within(open).getByRole('navigation', { name: 'Settings sections' })

    const names = within(sections)
      .getAllByRole('button')
      .map((button) => button.textContent)
    expect(names.indexOf('Chat')).toBe(names.indexOf('Models') + 1)

    fireEvent.click(within(sections).getByRole('button', { name: 'Chat' }))

    expect(within(open).getByRole('heading', { level: 2, name: 'Chat' })).toBeInTheDocument()
  })

  describe('Theme', () => {
    it('offers System, Light and Dark, showing the saved one', async () => {
      renderWithStore(<Shell />, { theme: 'light' })
      await openSettings()

      const names = within(group('Theme'))
        .getAllByRole('radio')
        .map((radio) => radio.textContent)
      expect(names).toEqual(['System', 'Light', 'Dark'])
      expect(within(group('Theme')).getByRole('radio', { name: 'Light' })).toBeChecked()
    })

    it('saves the theme the user picks', async () => {
      const { saveSettings } = renderWithStore(<Shell />)
      await openSettings()

      fireEvent.click(within(group('Theme')).getByRole('radio', { name: 'Dark' }))

      await waitFor(() => expect(within(group('Theme')).getByRole('radio', { name: 'Dark' })).toBeChecked())
      await vi.waitFor(() => expect(saveSettings).toHaveBeenCalledWith({ theme: 'dark' }))
    })
  })

  describe('Animations', () => {
    it('follows Windows by default', async () => {
      renderWithStore(<Shell />)
      await openSettings()

      expect(within(group('Animations')).getByRole('radio', { name: 'System' })).toBeChecked()
    })

    it('Off saves the choice and turns motion off for the whole app at once', async () => {
      const { saveSettings } = renderWithStore(<Shell />)
      await openSettings()
      expect(document.documentElement).toHaveAttribute('data-motion', 'full')

      fireEvent.click(within(group('Animations')).getByRole('radio', { name: 'Off' }))

      await vi.waitFor(() => expect(saveSettings).toHaveBeenCalledWith({ motion: 'off' }))
      await waitFor(() => expect(document.documentElement).toHaveAttribute('data-motion', 'reduce'))
    })
  })

  describe('Start with Windows', () => {
    it('is a switch, off by default, explained by its hint', async () => {
      renderWithStore(<Shell />)
      await openSettings()
      const toggle = within(dialog()).getByRole('switch', { name: 'Start with Windows' })

      expect(toggle).not.toBeChecked()
      expect(toggle).toHaveAccessibleDescription(/starts in the tray/i)
    })

    it('saves the change when switched on', async () => {
      const { saveSettings } = renderWithStore(<Shell />)
      await openSettings()

      fireEvent.click(within(dialog()).getByRole('switch', { name: 'Start with Windows' }))

      await vi.waitFor(() => expect(saveSettings).toHaveBeenCalledWith({ startWithWindows: true }))
    })
  })

  describe('When I close the window', () => {
    it('keeps running in the tray by default, and saves the choice to quit', async () => {
      const { saveSettings } = renderWithStore(<Shell />)
      await openSettings()
      const close = group('When I close the window')

      expect(within(close).getByRole('radio', { name: 'Keep in tray' })).toBeChecked()
      fireEvent.click(within(close).getByRole('radio', { name: 'Quit' }))

      await vi.waitFor(() => expect(saveSettings).toHaveBeenCalledWith({ closeAction: 'quit' }))
    })
  })

  describe('File locations', () => {
    it('are not shown on a host without files', async () => {
      renderWithStore(<Shell />, {}, { omit: ['files'] })
      await openSettings()

      expect(within(dialog()).queryByText('File locations')).toBeNull()
      expect(within(dialog()).queryByText(exampleLocations.settingsFile)).toBeNull()
    })

    it('shows where the settings file and the logs are', async () => {
      renderWithStore(<Shell />)
      await openSettings()

      expect(await within(dialog()).findByText(exampleLocations.settingsFile)).toBeInTheDocument()
      expect(within(dialog()).getByText(exampleLocations.logsFolder)).toBeInTheDocument()
    })

    it('opens each folder by name, never by path', async () => {
      const { openFolder } = renderWithStore(<Shell />)
      await openSettings()

      fireEvent.click(within(dialog()).getByRole('button', { name: 'Open the settings file folder' }))
      fireEvent.click(within(dialog()).getByRole('button', { name: 'Open the logs folder' }))

      await vi.waitFor(() => expect(openFolder.mock.calls).toEqual([['settings'], ['logs']]))
    })

    it('says so when a folder cannot be opened', async () => {
      const { openFolder } = renderWithStore(<Shell />)
      openFolder.mockRejectedValueOnce(new Error('gone'))
      await openSettings()

      fireEvent.click(within(dialog()).getByRole('button', { name: 'Open the logs folder' }))

      expect(await within(dialog()).findByRole('alert')).toHaveTextContent('could not be opened')
    })
  })
})
