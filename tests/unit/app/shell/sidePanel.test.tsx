import { act, fireEvent, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { coreApi } from '@app/core/coreApi'
import { coreEvent } from '@app/core/events'
import type { Event, Transcript } from '@app/core/generated'
import type { ModelInfo } from '@app/core/types'
import { Shell } from '@app/shell/Shell'
import { navigated, tabSelected } from '@app/store/uiSlice'
import type { Settings } from '@shared/settings'
import type { OptionalMember } from '../../fakePlatform'
import { renderWithStore } from '../../renderWithStore'

const tiny: ModelInfo = {
  id: 'tiny',
  state: 'stopped',
  busy: false,
  sizeBytes: 1024 ** 3,
  kind: 'chat',
  context: null,
  maxContext: null,
  moe: false,
  name: 'tiny',
  quant: null,
  tags: [],
  memory: null
}
const transcript: Transcript = {
  seq: 0,
  items: [],
  runs: [],
  activeRun: null,
  context: { used: 0, size: 0, parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 } }
}

const usualWidth = window.innerWidth
const setWidth = (width: number): void => {
  window.innerWidth = width
  fireEvent(window, new Event('resize'))
}

/** The app with a chat model, on a new chat unless `saved` names another place. */
async function show(
  saved: Partial<Settings> = {},
  messages = transcript,
  omit: readonly OptionalMember[] = []
): Promise<ReturnType<typeof renderWithStore>> {
  const shown = renderWithStore(<Shell />, saved, { models: [tiny], omit })
  for (const id of ['c1', 'c2']) {
    shown.coreHttp.answer(`/api/chats/${id}`, {
      seq: 0,
      chat: { id, title: id, titleSource: 'auto', model: 'tiny', updatedAt: 0 }
    })
    shown.coreHttp.answer(`/api/chats/${id}/messages`, messages)
  }
  await waitFor(() => expect(shown.store.getState().coreConnection).not.toBeNull())
  return shown
}

const panel = (): HTMLElement | null => screen.queryByRole('region', { name: 'Side panel' })
const button = (name: string): HTMLElement => screen.getByRole('button', { name })
const toggle = (): HTMLElement => button('Side panel')
const press = (key: string, init: object = {}, on: Element | Window = window): void => {
  fireEvent.keyDown(on, { key, ...init })
}
const pressToggle = (): void =>
  press('B', { ctrlKey: true, shiftKey: true }, document.activeElement ?? document.body)
const edge = (): HTMLElement => screen.getByRole('separator', { name: 'Resize side panel' })
const edgeValues = (): (string | null)[] =>
  ['aria-valuenow', 'aria-valuemin', 'aria-valuemax'].map((name) => edge().getAttribute(name))
const focusInPanel = (): boolean => panel()?.contains(document.activeElement) ?? false
const main = (): HTMLElement => document.querySelector('main') as HTMLElement
const sidebar = (): HTMLElement => document.getElementById('sidebar') as HTMLElement

beforeEach(() => {
  window.innerWidth = 1200
})

afterEach(() => {
  window.innerWidth = usualWidth
})

describe('side panel', () => {
  it('opens and closes with its button; the focus goes in and back', async () => {
    await show()
    expect(panel()).toBeNull()
    expect(toggle()).toHaveAttribute('aria-expanded', 'false')

    fireEvent.click(toggle())
    expect(panel()).toBeInTheDocument()
    expect(toggle()).toHaveAttribute('aria-expanded', 'true')
    expect(focusInPanel()).toBe(true)

    fireEvent.click(toggle())
    expect(panel()).toBeNull()
    expect(toggle()).toHaveFocus()
  })

  it('opens and closes with Ctrl+Shift+B; the focus goes in and back', async () => {
    await show()
    const message = screen.getByRole('textbox', { name: 'Message' })
    act(() => message.focus())

    pressToggle()
    expect(panel()).toBeInTheDocument()
    expect(focusInPanel()).toBe(true)

    pressToggle()
    expect(panel()).toBeNull()
    expect(message).toHaveFocus()
  })

  it('leaves the focus where it is when it closes and the focus was elsewhere', async () => {
    await show()
    fireEvent.click(toggle())
    const message = screen.getByRole('textbox', { name: 'Message' })
    act(() => message.focus())

    pressToggle()

    expect(message).toHaveFocus()
  })

  it('expanded, takes the chat out of use; Esc shrinks it, a second Esc closes it', async () => {
    await show()
    fireEvent.click(toggle())

    fireEvent.click(button('Expand side panel'))
    expect(main()).toHaveAttribute('inert')
    expect(screen.queryByRole('separator', { name: 'Resize side panel' })).toBeNull()

    act(() =>
      screen.getByRole('region', { name: 'Side panel' }).querySelector<HTMLElement>('[tabindex="0"]')?.focus()
    )
    press('Escape', {}, document.activeElement!)
    expect(main()).not.toHaveAttribute('inert')
    expect(panel()).toBeInTheDocument()
    expect(button('Expand side panel')).toHaveFocus()

    act(() => edge().focus())
    press('Escape', {}, edge())
    expect(panel()).toBeNull()
    expect(toggle()).toHaveFocus()
  })

  it('Esc outside the panel leaves it open', async () => {
    await show()
    fireEvent.click(toggle())

    press('Escape', {}, screen.getByRole('textbox', { name: 'Message' }))

    expect(panel()).toBeInTheDocument()
  })

  it('in a window of 900px hides the sidebar without saving that, and closing brings it back', async () => {
    window.innerWidth = 900
    const { store, saveSettings } = await show()
    expect(sidebar()).toHaveAttribute('data-state', 'open')

    fireEvent.click(toggle())
    expect(sidebar()).toHaveAttribute('data-state', 'closed')
    expect(button('Sidebar')).toHaveAttribute('aria-expanded', 'false')
    expect(store.getState().ui.sidebarOpen).toBe(true)

    fireEvent.click(toggle())
    expect(sidebar()).toHaveAttribute('data-state', 'open')
    expect(saveSettings).not.toHaveBeenCalled()
  })

  it('follows the window: narrower hides the sidebar, wider brings it back', async () => {
    await show()
    fireEvent.click(toggle())
    expect(sidebar()).toHaveAttribute('data-state', 'open')

    setWidth(983)
    expect(sidebar()).toHaveAttribute('data-state', 'closed')
    setWidth(984)
    expect(sidebar()).toHaveAttribute('data-state', 'open')
  })

  it('in a window of 900px Ctrl+B closes it and shows the sidebar; its tabs stay (decision 206)', async () => {
    window.innerWidth = 900
    const { store } = await show()
    fireEvent.click(toggle())
    const tabs = store.getState().panel?.chats.new.tabs
    expect(tabs).toHaveLength(1)

    press('b', { ctrlKey: true })
    expect(panel()).toBeNull()
    expect(sidebar()).toHaveAttribute('data-state', 'open')
    expect(toggle()).toHaveFocus()

    fireEvent.click(toggle())
    expect(panel()).toBeInTheDocument()
    expect(store.getState().panel?.chats.new.tabs).toEqual(tabs)
  })

  it('expanded, its tabs make room for the buttons on the left whenever the sidebar is not there', async () => {
    await show()
    const makesRoom = (): boolean => panel()?.querySelector('[data-beside-buttons]') != null
    fireEvent.click(toggle())
    fireEvent.click(button('Expand side panel'))
    expect(makesRoom()).toBe(false)

    // Too narrow for the sidebar.
    setWidth(900)
    expect(makesRoom()).toBe(true)
    setWidth(1200)
    expect(makesRoom()).toBe(false)

    // Closed by the user.
    press('b', { ctrlKey: true })
    expect(makesRoom()).toBe(true)
    fireEvent.click(button('Shrink side panel'))
    expect(makesRoom()).toBe(false)
  })

  describe('sliding away', () => {
    // It is still drawn, but is no region any more.
    const leaving = (): HTMLElement | null => document.getElementById('side-panel')

    it('is out of use and shows what it showed, then rests until it is opened again', async () => {
      await show()
      fireEvent.click(toggle())
      const text = panel()!.textContent

      vi.useFakeTimers()
      try {
        fireEvent.click(toggle())
        expect(panel()).toBeNull()
        expect(leaving()).toHaveAttribute('inert')
        expect(leaving()).toHaveAttribute('aria-hidden', 'true')
        expect(leaving()!.textContent).toBe(text)
        expect(toggle()).toHaveFocus()

        act(() => void vi.advanceTimersByTime(199))
        expect(leaving()).not.toHaveAttribute('data-rest')
        act(() => void vi.advanceTimersByTime(100))
        expect(leaving()).toHaveAttribute('data-rest')
        expect(leaving()).toHaveAttribute('inert')

        const same = leaving()
        fireEvent.click(toggle())
        expect(panel()).toBe(same)
        expect(panel()).not.toHaveAttribute('data-rest')
        expect(panel()).not.toHaveAttribute('inert')
      } finally {
        vi.useRealTimers()
      }
    })

    it('shows its last tab also when that was closed, then is gone', async () => {
      await show()
      fireEvent.click(toggle())
      const text = panel()!.textContent

      fireEvent.click(button('Close New tab'))

      expect(leaving()).toHaveAttribute('inert')
      expect(leaving()!.textContent).toBe(text)
      expect(toggle()).toHaveFocus()
      await waitFor(() => expect(leaving()).toBeNull())
    })

    it('keeps its width while the sidebar comes back beside it', async () => {
      window.innerWidth = 900
      await show()
      fireEvent.click(toggle())

      fireEvent.click(toggle())

      expect(sidebar()).toHaveAttribute('data-state', 'open')
      expect(leaving()).toHaveStyle({ '--panel-width': '450px' })
    })

    it('opened again halfway it is of use and stays', async () => {
      await show()
      fireEvent.click(toggle())
      vi.useFakeTimers()
      try {
        fireEvent.click(toggle())
        const same = leaving()
        act(() => void vi.advanceTimersByTime(100))
        fireEvent.click(toggle())
        expect(panel()).toBe(same)
        expect(panel()).not.toHaveAttribute('inert')
        expect(focusInPanel()).toBe(true)

        act(() => void vi.advanceTimersByTime(1000))
        expect(panel()).toBe(same)
      } finally {
        vi.useRealTimers()
      }
    })

    it('goes at once with another chat', async () => {
      const { store } = await show({ lastRoute: 'chat/c1' })
      fireEvent.click(toggle())
      act(() => void store.dispatch(navigated({ tab: 'chat', chatId: 'c2' })))
      expect(leaving()).toBeNull()

      // Also when it was sliding away already.
      act(() => void store.dispatch(navigated({ tab: 'chat', chatId: 'c1' })))
      fireEvent.click(toggle())
      expect(leaving()).not.toBeNull()
      act(() => void store.dispatch(navigated({ tab: 'chat', chatId: 'c2' })))
      expect(leaving()).toBeNull()
    })

    it('goes at once when its chat is deleted', async () => {
      const { store } = await show({ lastRoute: 'chat/c1' })
      fireEvent.click(toggle())

      act(
        () =>
          void store.dispatch(
            coreEvent({
              type: 'chat.deleted',
              stream: 'chat:c1',
              v: 1,
              time: 0,
              data: { chatId: 'c1' }
            } as Event)
          )
      )

      expect(leaving()).toBeNull()
    })

    it('goes at once with reduced motion', async () => {
      await show({ motion: 'off' })
      fireEvent.click(toggle())

      fireEvent.click(toggle())

      expect(leaving()).toBeNull()
    })
  })

  it('has the expand button in its own row of tabs', async () => {
    await show()
    fireEvent.click(toggle())

    expect(panel()).toContainElement(button('Expand side panel'))
  })

  it('in a window of 1200px shows beside the sidebar', async () => {
    await show()

    fireEvent.click(toggle())

    expect(panel()).toBeInTheDocument()
    expect(sidebar()).toHaveAttribute('data-state', 'open')
  })

  it('the arrows on its edge change the width by 16 and stop at the limits', async () => {
    await show()
    fireEvent.click(toggle())
    expect(edge()).toHaveAttribute('aria-orientation', 'vertical')
    expect(edgeValues()).toEqual(['488', '360', '576'])

    press('ArrowLeft', {}, edge())
    expect(edgeValues()[0]).toBe('504')
    press('ArrowRight', {}, edge())
    press('ArrowRight', {}, edge())
    expect(edgeValues()[0]).toBe('472')
    expect(panel()).toHaveStyle({ '--panel-width': '472px' })

    for (let i = 0; i < 20; i++) press('ArrowLeft', {}, edge())
    expect(edgeValues()[0]).toBe('576')
    press('ArrowRight', {}, edge())
    expect(edgeValues()[0]).toBe('560')
    for (let i = 0; i < 20; i++) press('ArrowRight', {}, edge())
    expect(edgeValues()[0]).toBe('360')
  })

  it('hides with its buttons in another tab, and is open again back in Chat', async () => {
    const { store } = await show()
    fireEvent.click(toggle())

    act(() => void store.dispatch(tabSelected('code')))
    expect(panel()).toBeNull()
    expect(screen.queryByRole('button', { name: /side panel/i })).toBeNull()

    act(() => void store.dispatch(tabSelected('chat')))
    expect(panel()).toBeInTheDocument()
    expect(button('Expand side panel')).toBeInTheDocument()
  })

  it('opens an empty web page from its start page, with the focus in the address', async () => {
    await show()
    fireEvent.click(toggle())

    fireEvent.click(button('Open a web page'))

    expect(screen.getByRole('textbox', { name: 'Address' })).toHaveFocus()
    expect(screen.getByText('Type an address to open a page.')).toBeInTheDocument()
    expect(screen.getAllByRole('tab', { name: 'New tab' })).toHaveLength(1)
    expect(screen.queryByRole('button', { name: 'Open a web page' })).toBeNull()
  })

  it('offers no web page on a host without them', async () => {
    await show({}, transcript, ['browser'])
    fireEvent.click(toggle())

    expect(button('Open a file…')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Open a web page' })).toBeNull()
  })

  it('belongs to the chat: each keeps its own', async () => {
    const { store } = await show({ lastRoute: 'chat/c1' })
    fireEvent.click(toggle())

    act(() => void store.dispatch(navigated({ tab: 'chat', chatId: 'c2' })))
    expect(panel()).toBeNull()

    act(() => void store.dispatch(navigated({ tab: 'chat', chatId: 'c1' })))
    expect(panel()).toBeInTheDocument()
  })

  describe('with a file of the chat', () => {
    const passage = 'The tower opened in 1889.'
    const body = `Start\n${passage}\nThe end.`
    const answer = 'It opened in 1889.'
    const withFile: Transcript = {
      ...transcript,
      seq: 2,
      items: [
        {
          kind: 'input',
          seq: 1,
          runId: 'r1',
          time: 0,
          text: 'When?',
          attachments: [
            { id: 'a1', kind: 'text', mime: 'text/plain', name: 'tower.txt', size: 2048, tokens: 500 }
          ]
        },
        {
          kind: 'answer',
          seq: 2,
          runId: 'r1',
          time: 0,
          parts: [{ kind: 'text', text: answer }],
          links: [
            {
              from: 0,
              to: answer.length,
              attachmentId: 'a1',
              at: body.indexOf(passage),
              len: passage.length,
              text: passage
            }
          ]
        }
      ],
      runs: [{ id: 'r1', chatId: 'c1', state: 'done', profile: 'chat', model: 'tiny', seq: 1, error: null }]
    }
    const showChat = async (response: { status?: number; body: unknown }): Promise<void> => {
      const { coreHttp } = await show({ lastRoute: 'chat/c1' }, withFile)
      coreHttp.respond('GET', '/api/attachments/a1/content', () => response)
      await screen.findByRole('button', { name: 'Preview tower.txt' })
    }
    const sentence = (): HTMLElement =>
      document.querySelector<HTMLElement>('[aria-description="Closest passage: tower.txt"]')!
    const popUp = (): HTMLElement | null => screen.queryByRole('button', { name: /The tower opened/ })
    const content = (): HTMLElement => screen.getByRole('tabpanel', { name: 'tower.txt' })

    it('a sentence opens it at the passage; Esc gives the focus back, without the pop-up', async () => {
      await showChat({ body })
      press('Tab', {}, document.body)
      act(() => sentence().focus())
      expect(popUp()).toBeInTheDocument()

      press('Enter', {}, sentence())
      expect(content()).toHaveFocus()
      await waitFor(() => expect(content().querySelector('[data-place]')?.textContent).toBe(passage))
      expect(content().textContent).toBe(body)

      press('Escape', {}, content())
      expect(panel()).toBeNull()
      expect(sentence()).toHaveFocus()
      await waitFor(() => expect(popUp()).toBeNull())
    })

    it('its chip opens it without a passage, and takes the focus back', async () => {
      await showChat({ body })
      const chip = button('Preview tower.txt')

      fireEvent.click(chip)
      await waitFor(() => expect(content().textContent).toBe(body))
      expect(content().querySelector('[data-place]')).toBeNull()

      const focus = vi.spyOn(chip, 'focus')
      press('Escape', {}, content())
      expect(chip).toHaveFocus()
      // The chat stays where it was read, also far from the chip.
      expect(focus).toHaveBeenCalledWith({ preventScroll: true })
    })

    it('a text that comes while the panel slides in is drawn when it is there', async () => {
      await showChat({ body })
      const away = (): boolean => document.getElementById('side-panel')!.hasAttribute('data-away')

      fireEvent.click(button('Preview tower.txt'))
      // First drawn where it starts, out of sight.
      expect(away()).toBe(true)
      expect(content()).toHaveTextContent('Loading…')
      await waitFor(() => expect(away()).toBe(false))
      const started = performance.now()

      await waitFor(() => expect(content().textContent).toBe(body))
      expect(performance.now() - started).toBeGreaterThan(150)

      // Closed, it keeps the file as it was drawn.
      const drawn = content().firstElementChild
      await waitFor(() => expect(content().style.overflowAnchor).toBe(''))
      fireEvent.click(toggle())
      // Its text must not shift while it slides.
      expect(document.getElementById('side-panel-content')!.style.overflowAnchor).toBe('none')
      await waitFor(() => expect(document.getElementById('side-panel')).toHaveAttribute('data-rest'))
      fireEvent.click(toggle())
      expect(content().textContent).toBe(body)
      expect(content().firstElementChild).toBe(drawn)
    })

    it('has its text at once with reduced motion', async () => {
      const { coreHttp } = await show({ lastRoute: 'chat/c1', motion: 'off' }, withFile)
      coreHttp.respond('GET', '/api/attachments/a1/content', () => ({ body }))
      fireEvent.click(await screen.findByRole('button', { name: 'Preview tower.txt' }))

      expect(document.getElementById('side-panel')).not.toHaveAttribute('data-away')
      await waitFor(() => expect(content().textContent).toBe(body))
    })

    it("says so when it can't be loaded", async () => {
      await showChat({ status: 404, body: { error: 'not_found', message: 'gone' } })

      fireEvent.click(button('Preview tower.txt'))

      expect(await screen.findByText("Couldn't load this file.")).toBeInTheDocument()
    })
  })

  it('is there for a saved chat that is read without a model', async () => {
    const { coreHttp, store } = renderWithStore(<Shell />, { lastRoute: 'chat/c1' }, { models: [] })
    coreHttp.answer('/api/chats/c1', {
      seq: 0,
      chat: { id: 'c1', title: 'c1', titleSource: 'auto', model: 'tiny', updatedAt: 0 }
    })
    coreHttp.answer('/api/chats/c1/messages', transcript)
    // Until then it isn't known that there is no model.
    await waitFor(() =>
      expect(coreApi.endpoints.listModels.select(undefined)(store.getState()).isSuccess).toBe(true)
    )
    expect(await screen.findByRole('button', { name: /^Model: no model/ })).toBeInTheDocument()

    fireEvent.click(toggle())

    expect(panel()).toBeInTheDocument()
  })

  it('is not there on the welcome page: no button, and the shortcut does nothing', async () => {
    const { store } = renderWithStore(<Shell />)
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Side panel' })).toBeNull())

    pressToggle()

    expect(panel()).toBeNull()
    expect(store.getState().panel?.chats).toEqual({})
  })
})
