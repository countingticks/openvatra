import { fireEvent, screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { WebSearchSettings } from '@app/features/settings/WebSearchSettings'
import { coreWrites } from '../../../fakeCoreHttp'
import { exampleConnection, renderWithStore } from '../../../renderWithStore'

const ready = { status: 'ready', port: 53121, version: '1', connection: exampleConnection } as const
const path = '/api/config/search'

type Value = {
  provider: 'none' | 'duckduckgo' | 'brave' | 'google' | 'tavily' | 'searxng'
  searxngUrl: string | null
}

function show(value: Value = { provider: 'none', searxngUrl: null }): ReturnType<typeof renderWithStore> {
  const rendered = renderWithStore(<WebSearchSettings />, {}, { coreState: ready })
  rendered.coreHttp.setConfig('search', { rev: 4, value })
  return rendered
}

const puts = (http: ReturnType<typeof renderWithStore>['coreHttp']): unknown[] =>
  coreWrites(http)
    .filter((write) => write.method === 'PUT' && write.path === path)
    .map((write) => write.body)

const picker = (): Promise<HTMLElement> => screen.findByRole('combobox', { name: 'Provider' })

async function choose(name: string): Promise<void> {
  fireEvent.click(await picker())
  // Base UI's Select picks on the whole pointer sequence, not on click alone.
  const option = await screen.findByRole('option', { name })
  fireEvent.pointerDown(option)
  fireEvent.mouseDown(option)
  fireEvent.pointerUp(option)
  fireEvent.mouseUp(option)
  fireEvent.click(option)
}
const address = (): HTMLElement => screen.getByRole('textbox', { name: 'SearXNG address' })

describe('WebSearchSettings', () => {
  it('shows the saved provider, and no address field with None', async () => {
    show()

    expect(await screen.findByRole('heading', { name: 'Web search' })).toBeInTheDocument()
    await waitFor(async () => expect(await picker()).toHaveTextContent('None'))
    expect(screen.queryByRole('textbox', { name: 'SearXNG address' })).not.toBeInTheDocument()
  })

  it('lists every provider with what it needs', async () => {
    show()

    fireEvent.click(await picker())

    const names = (await screen.findAllByRole('option')).map((option) =>
      option.getAttribute('aria-labelledby')
    )
    expect(names).toHaveLength(6)
    for (const [name, hint] of [
      ['DuckDuckGo', 'No key needed; it may turn searches away at times'],
      ['Brave Search', 'Needs a key from brave.com/search/api'],
      ['Google (Serper)', "Google's results; needs a key from serper.dev"],
      ['Tavily', 'Search made for AI; needs a key from tavily.com'],
      ['SearXNG', 'Your own SearXNG server']
    ]) {
      expect(screen.getByRole('option', { name })).toHaveAccessibleDescription(hint)
    }
  })

  it('saves Brave at once with the last rev', async () => {
    const { coreHttp } = show()

    await choose('Brave Search')

    await waitFor(() =>
      expect(puts(coreHttp)).toEqual([{ rev: 4, value: { provider: 'brave', searxngUrl: null } }])
    )
    await waitFor(async () => expect(await picker()).toHaveTextContent('Brave Search'))
  })

  it('needs no key and offers Test with DuckDuckGo', async () => {
    show({ provider: 'duckduckgo', searxngUrl: null })

    expect(await screen.findByRole('button', { name: 'Test' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument()
  })

  it('writes nothing for SearXNG with no address and says what is missing', async () => {
    const { coreHttp } = show()

    await choose('SearXNG')

    expect(await screen.findByText('Enter your SearXNG address to turn it on.')).toBeInTheDocument()
    expect(await picker()).toHaveTextContent('SearXNG')
    expect(puts(coreHttp)).toEqual([])
  })

  it('saves provider and address in one PUT when a valid address is left', async () => {
    const { coreHttp } = show()
    await choose('SearXNG')

    fireEvent.change(await screen.findByRole('textbox', { name: 'SearXNG address' }), {
      target: { value: ' http://localhost:8888 ' }
    })
    fireEvent.blur(address())

    await waitFor(() =>
      expect(puts(coreHttp)).toEqual([
        { rev: 4, value: { provider: 'searxng', searxngUrl: 'http://localhost:8888' } }
      ])
    )
  })

  it.each(['ftp://x', 'not a url'])('shows an alert and writes nothing for %s', async (text) => {
    const { coreHttp } = show()
    await choose('SearXNG')

    fireEvent.change(await screen.findByRole('textbox', { name: 'SearXNG address' }), {
      target: { value: text }
    })
    fireEvent.blur(address())

    expect(await screen.findByRole('alert')).toHaveTextContent('Enter an http:// or https:// address.')
    expect(puts(coreHttp)).toEqual([])
  })

  it('saves SearXNG at once when an address is saved, and shows it', async () => {
    const { coreHttp } = show({ provider: 'none', searxngUrl: 'http://localhost:8888' })

    await choose('SearXNG')

    await waitFor(() =>
      expect(puts(coreHttp)).toEqual([
        { rev: 4, value: { provider: 'searxng', searxngUrl: 'http://localhost:8888' } }
      ])
    )
    expect(await screen.findByRole('textbox', { name: 'SearXNG address' })).toHaveValue(
      'http://localhost:8888'
    )
  })

  it("shows a message when the write fails and goes back to core's provider", async () => {
    const { coreHttp } = show()
    coreHttp.respond('PUT', path, () => ({ status: 500, body: { error: 'internal', message: 'boom' } }))

    await choose('Brave Search')

    expect(await screen.findByRole('alert')).toHaveTextContent("Couldn't save. Try again.")
    expect(await picker()).toHaveTextContent('None')
  })

  describe('Brave key and test', () => {
    const brave: Value = { provider: 'brave', searxngUrl: null }
    const keyBox = (): Promise<HTMLElement> => screen.findByLabelText('Brave Search key')
    const keyWrites = (http: ReturnType<typeof renderWithStore>['coreHttp']): unknown[] =>
      coreWrites(http).filter((write) => write.path.startsWith('/api/search/keys/'))

    it('saves a key once something is typed and then shows Key saved', async () => {
      const { coreHttp } = show(brave)
      const box = await keyBox()
      const save = screen.getByRole('button', { name: 'Save' })
      expect(save).toBeDisabled()

      fireEvent.change(box, { target: { value: 'BSA-secret' } })
      fireEvent.click(save)

      expect(await screen.findByText('Key saved')).toBeInTheDocument()
      expect(keyWrites(coreHttp)).toEqual([
        { method: 'PUT', path: '/api/search/keys/brave', body: { key: 'BSA-secret' } }
      ])
      expect(screen.queryByLabelText('Brave Search key')).not.toBeInTheDocument()
    })

    it("shows core's message for a refused key and keeps what was typed", async () => {
      const { coreHttp } = show(brave)
      coreHttp.respond('PUT', '/api/search/keys/brave', () => ({
        status: 400,
        body: { error: 'invalid_key', message: 'The key must be 1 to 200 printable characters.' }
      }))
      const box = await keyBox()

      fireEvent.change(box, { target: { value: 'bad key' } })
      fireEvent.click(screen.getByRole('button', { name: 'Save' }))

      expect(await screen.findByRole('alert')).toHaveTextContent(
        'The key must be 1 to 200 printable characters.'
      )
      expect(box).toHaveValue('bad key')
    })

    it('shows the input on Replace and goes back to Key saved on Cancel without a request', async () => {
      const { coreHttp } = show(brave)
      coreHttp.searchKeySet = true

      fireEvent.click(await screen.findByRole('button', { name: 'Replace' }))
      expect(await keyBox()).toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))

      expect(await screen.findByText('Key saved')).toBeInTheDocument()
      expect(keyWrites(coreHttp)).toEqual([])
    })

    it('removes the key and shows the input again', async () => {
      const { coreHttp } = show(brave)
      coreHttp.searchKeySet = true

      fireEvent.click(await screen.findByRole('button', { name: 'Remove' }))

      expect(await keyBox()).toBeInTheDocument()
      expect(keyWrites(coreHttp)).toEqual([
        { method: 'DELETE', path: '/api/search/keys/brave', body: undefined }
      ])
    })

    it('shows the answer of Test, as an error when it is not ok', async () => {
      const { coreHttp } = show(brave)

      fireEvent.click(await screen.findByRole('button', { name: 'Test' }))
      const status = await screen.findByRole('status')
      expect(status).toHaveTextContent('Search works.')
      expect(status).not.toHaveClass('text-destructive')

      coreHttp.respond('POST', '/api/search/test', () => ({
        body: { ok: false, message: 'Brave refused the key.' }
      }))
      fireEvent.click(screen.getByRole('button', { name: 'Test' }))

      await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('Brave refused the key.'))
      expect(screen.getByRole('status')).toHaveClass('text-destructive')
    })

    it('does not offer Test with None', async () => {
      show()

      await picker()

      expect(screen.queryByRole('button', { name: 'Test' })).not.toBeInTheDocument()
    })

    it.each([
      ['google', 'Serper key'],
      ['tavily', 'Tavily key']
    ] as const)('saves the %s key under its own provider', async (provider, label) => {
      const { coreHttp } = show({ provider, searxngUrl: null })

      fireEvent.change(await screen.findByLabelText(label), { target: { value: 'k-1' } })
      fireEvent.click(screen.getByRole('button', { name: 'Save' }))

      expect(await screen.findByText('Key saved')).toBeInTheDocument()
      expect(keyWrites(coreHttp)).toEqual([
        { method: 'PUT', path: `/api/search/keys/${provider}`, body: { key: 'k-1' } }
      ])
    })

    it('drops a half-typed key when the provider changes', async () => {
      show(brave)
      fireEvent.change(await keyBox(), { target: { value: 'typed-for-brave' } })

      await choose('Tavily')

      expect(await screen.findByLabelText('Tavily key')).toHaveValue('')
    })
  })
})
