import { fireEvent, screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { WebSearchSettings } from '@app/features/settings/WebSearchSettings'
import { coreWrites } from '../../../fakeCoreHttp'
import { exampleConnection, renderWithStore } from '../../../renderWithStore'

const ready = { status: 'ready', port: 53121, version: '1', connection: exampleConnection } as const
const path = '/api/config/search'

type Value = { provider: 'none' | 'brave' | 'searxng'; searxngUrl: string | null }

function show(value: Value = { provider: 'none', searxngUrl: null }): ReturnType<typeof renderWithStore> {
  const rendered = renderWithStore(<WebSearchSettings />, {}, { coreState: ready })
  rendered.coreHttp.setConfig('search', { rev: 4, value })
  return rendered
}

const puts = (http: ReturnType<typeof renderWithStore>['coreHttp']): unknown[] =>
  coreWrites(http)
    .filter((write) => write.method === 'PUT' && write.path === path)
    .map((write) => write.body)

const radio = (name: string): Promise<HTMLElement> => screen.findByRole('radio', { name })
const address = (): HTMLElement => screen.getByRole('textbox', { name: 'SearXNG address' })

describe('WebSearchSettings', () => {
  it('shows the saved provider, and no address field with None', async () => {
    show()

    expect(await screen.findByRole('heading', { name: 'Web search' })).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('radio', { name: 'None' })).toBeChecked())
    expect(screen.queryByRole('textbox', { name: 'SearXNG address' })).not.toBeInTheDocument()
  })

  it('saves Brave at once with the last rev', async () => {
    const { coreHttp } = show()

    fireEvent.click(await radio('Brave'))

    await waitFor(() =>
      expect(puts(coreHttp)).toEqual([{ rev: 4, value: { provider: 'brave', searxngUrl: null } }])
    )
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Brave' })).toBeChecked())
  })

  it('writes nothing for SearXNG with no address and says what is missing', async () => {
    const { coreHttp } = show()

    fireEvent.click(await radio('SearXNG'))

    expect(await screen.findByText('Enter your SearXNG address to turn it on.')).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'SearXNG' })).toBeChecked()
    expect(puts(coreHttp)).toEqual([])
  })

  it('saves provider and address in one PUT when a valid address is left', async () => {
    const { coreHttp } = show()
    fireEvent.click(await radio('SearXNG'))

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
    fireEvent.click(await radio('SearXNG'))

    fireEvent.change(await screen.findByRole('textbox', { name: 'SearXNG address' }), {
      target: { value: text }
    })
    fireEvent.blur(address())

    expect(await screen.findByRole('alert')).toHaveTextContent('Enter an http:// or https:// address.')
    expect(puts(coreHttp)).toEqual([])
  })

  it('saves SearXNG at once when an address is saved, and shows it', async () => {
    const { coreHttp } = show({ provider: 'none', searxngUrl: 'http://localhost:8888' })

    fireEvent.click(await radio('SearXNG'))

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

    fireEvent.click(await radio('Brave'))

    expect(await screen.findByRole('alert')).toHaveTextContent("Couldn't save. Try again.")
    expect(screen.getByRole('radio', { name: 'None' })).toBeChecked()
  })

  describe('Brave key and test', () => {
    const brave: Value = { provider: 'brave', searxngUrl: null }
    const keyBox = (): Promise<HTMLElement> => screen.findByLabelText('Brave Search key')
    const keyWrites = (http: ReturnType<typeof renderWithStore>['coreHttp']): unknown[] =>
      coreWrites(http).filter((write) => write.path === '/api/search/key')

    it('saves a key once something is typed and then shows Key saved', async () => {
      const { coreHttp } = show(brave)
      const box = await keyBox()
      const save = screen.getByRole('button', { name: 'Save' })
      expect(save).toBeDisabled()

      fireEvent.change(box, { target: { value: 'BSA-secret' } })
      fireEvent.click(save)

      expect(await screen.findByText('Key saved')).toBeInTheDocument()
      expect(keyWrites(coreHttp)).toEqual([
        { method: 'PUT', path: '/api/search/key', body: { key: 'BSA-secret' } }
      ])
      expect(screen.queryByLabelText('Brave Search key')).not.toBeInTheDocument()
    })

    it("shows core's message for a refused key and keeps what was typed", async () => {
      const { coreHttp } = show(brave)
      coreHttp.respond('PUT', '/api/search/key', () => ({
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
      expect(keyWrites(coreHttp)).toEqual([{ method: 'DELETE', path: '/api/search/key', body: undefined }])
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

      await screen.findByRole('radio', { name: 'None' })

      expect(screen.queryByRole('button', { name: 'Test' })).not.toBeInTheDocument()
    })
  })
})
