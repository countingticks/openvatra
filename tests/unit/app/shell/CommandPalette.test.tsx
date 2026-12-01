import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { ModelInfo } from '@app/core/types'
import { Shell } from '@app/shell/Shell'
import { selectRoute } from '@app/store/uiSlice'
import { renderWithStore } from '../../renderWithStore'

const model = (id: string): ModelInfo => ({
  id,
  state: 'stopped',
  busy: false,
  sizeBytes: 1024 ** 3,
  kind: 'chat',
  context: null,
  moe: false,
  name: id,
  quant: null,
  tags: [],
  memory: null
})

function show(saved: Parameters<typeof renderWithStore>[1] = {}): ReturnType<typeof renderWithStore> {
  // A chat model, so the Chat tab shows the composer rather than the welcome card.
  return renderWithStore(<Shell />, saved, { models: [model('tiny')] })
}

const press = (key: string, init: KeyboardEventInit = { ctrlKey: true }): boolean =>
  fireEvent.keyDown(document.activeElement ?? window, { key, ...init })
const message = (): HTMLElement => screen.getByRole('textbox', { name: 'Message' })
const palette = (): HTMLElement => screen.getByRole('dialog', { name: 'Command palette' })
const search = (): HTMLElement => screen.getByRole('combobox', { name: 'Search commands' })
const optionNames = (): string[] =>
  within(palette())
    .queryAllByRole('option')
    .map((option) => option.textContent ?? '')
const type = (text: string): void => {
  fireEvent.change(search(), { target: { value: text } })
}

async function openFromComposer(): Promise<void> {
  const field = await screen.findByRole('textbox', { name: 'Message' })
  field.focus()
  press('k')
  await screen.findByRole('dialog', { name: 'Command palette' })
}

describe('CommandPalette', () => {
  it('opens from the message box with Actions and Settings groups, in that order', async () => {
    show()
    await openFromComposer()

    const groups = within(palette())
      .getAllByRole('group')
      .map((group) => group.getAttribute('aria-labelledby'))
      .map((id) => document.getElementById(id ?? '')?.textContent)
    expect(groups).toEqual(['Actions', 'Settings'])
  })

  it('shows each row with its shortcut', async () => {
    show()
    await openFromComposer()

    expect(within(palette()).getByRole('option', { name: /^New chat/ })).toHaveTextContent('Ctrl+N')
    expect(within(palette()).getByRole('option', { name: /^Settings: General/ })).toHaveTextContent('Ctrl+,')
  })

  it('filters by label and says when nothing matches', async () => {
    show()
    await openFromComposer()

    type('dark')
    await waitFor(() => expect(optionNames()).toEqual(['Theme: Dark']))

    type('zzz')
    await waitFor(() => expect(optionNames()).toEqual([]))
    expect(within(palette()).getByText('No results')).toBeInTheDocument()
  })

  it('runs the first match on Enter', async () => {
    const { store } = show({ lastRoute: 'code' })
    await screen.findByRole('button', { name: 'Chat' })
    press('k')
    await screen.findByRole('dialog', { name: 'Command palette' })

    type('new')
    await waitFor(() => expect(optionNames()).toHaveLength(1))
    fireEvent.keyDown(search(), { key: 'Enter' })

    await waitFor(() => expect(selectRoute(store.getState())).toEqual({ tab: 'chat' }))
    expect(screen.queryByRole('dialog', { name: 'Command palette' })).not.toBeInTheDocument()
  })

  it('opens Settings on a section and saves a theme', async () => {
    const { saveSettings } = show()
    await openFromComposer()

    fireEvent.click(within(palette()).getByRole('option', { name: /^Settings: Chat/ }))
    const settings = await screen.findByRole('dialog', { name: 'Settings' })
    expect(within(settings).getByRole('heading', { name: 'Chat' })).toBeInTheDocument()

    fireEvent.keyDown(settings, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Settings' })).not.toBeInTheDocument())
    press('k')
    await screen.findByRole('dialog', { name: 'Command palette' })
    fireEvent.click(within(palette()).getByRole('option', { name: /^Theme: Dark/ }))

    await waitFor(() => expect(saveSettings).toHaveBeenCalledWith({ theme: 'dark' }))
  })

  it('marks the saved theme as current', async () => {
    show({ theme: 'light' })
    await openFromComposer()

    expect(within(palette()).getByRole('option', { name: /^Theme: Light/ })).toHaveTextContent('Current')
    expect(within(palette()).getByRole('option', { name: /^Theme: Dark/ })).not.toHaveTextContent('Current')
  })

  it('closes on Esc with focus back in the message box, and on a second Ctrl+K', async () => {
    show()
    await openFromComposer()

    fireEvent.keyDown(search(), { key: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: 'Command palette' })).not.toBeInTheDocument()
    )
    expect(message()).toHaveFocus()

    press('k')
    await screen.findByRole('dialog', { name: 'Command palette' })
    press('k')
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: 'Command palette' })).not.toBeInTheDocument()
    )
  })

  it('does not open over the Settings dialog', async () => {
    show()
    fireEvent.click(await screen.findByRole('button', { name: 'Settings' }))
    const settings = await screen.findByRole('dialog', { name: 'Settings' })

    fireEvent.keyDown(settings, { key: 'k', ctrlKey: true })

    expect(screen.queryByRole('dialog', { name: 'Command palette' })).not.toBeInTheDocument()
  })
})
