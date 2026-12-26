import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { Settings } from '@shared/settings'
import { Shell } from '@app/shell/Shell'
import { coreWrites } from '../../../fakeCoreHttp'
import { exampleConnection, renderWithStore } from '../../../renderWithStore'
import type { DownloadItem, ModelInfo } from '@app/core/types'
import type { CatalogEntry } from '@app/features/models/catalogView'

const GB = 1024 ** 3
const ready = { status: 'ready', port: 1234, version: '1', connection: exampleConnection } as const

const entry = (id: string, name: string): CatalogEntry => ({
  id,
  name,
  summary: 's',
  tags: ['chat'],
  licence: 'Apache-2.0',
  sizeBytes: 5 * GB,
  needsGB: 7,
  rank: 1,
  fit: 'fits',
  installed: false,
  diskShortBytes: 0
})
const catalog = {
  entries: [entry('qwen3-8b', 'Qwen3 8B'), entry('small-3b', 'Small 3B')],
  diskFreeBytes: null,
  recommended: null
}
const paused = (id: string): DownloadItem => ({
  id,
  name: `${id}.gguf`,
  state: 'paused',
  bytes: 2.1 * GB,
  total: 5 * GB,
  speed: 0
})

const chatModel: ModelInfo = {
  id: 'Qwen3-8B',
  state: 'stopped',
  busy: false,
  sizeBytes: 5 * GB,
  kind: 'chat',
  context: null,
  maxContext: null,
  moe: false,
  name: 'Qwen3-8B',
  quant: null,
  tags: [],
  memory: null
}

function start(
  downloads: DownloadItem[],
  { models = [chatModel], saved = {} }: { models?: ModelInfo[]; saved?: Partial<Settings> } = {}
): ReturnType<typeof renderWithStore> {
  return renderWithStore(<Shell />, saved, { coreState: ready, models, setup: { catalog, downloads } })
}

const dialog = (): Promise<HTMLElement> => screen.findByRole('dialog', { name: 'Finish downloading?' })
const noDialog = (): void => {
  expect(screen.queryByRole('dialog', { name: 'Finish downloading?' })).not.toBeInTheDocument()
}
const settled = async (): Promise<void> => {
  await waitFor(() => expect(screen.getByRole('main')).toBeInTheDocument())
  await act(async () => {})
}

describe('offer to resume unfinished downloads', () => {
  it('asks once about a single paused download, and resumes it', async () => {
    const { coreHttp } = start([paused('qwen3-8b')])

    const box = await dialog()
    expect(within(box).getByText('Qwen3 8B')).toBeVisible()
    expect(within(box).getByText('2.1 of 5.0 GB')).toBeVisible()
    expect(within(box).getByRole('progressbar')).toHaveAttribute('aria-valuenow', '42')
    const resume = within(box).getByRole('button', { name: 'Resume' })
    await waitFor(() => expect(resume).toHaveFocus())
    fireEvent.click(resume)

    await waitFor(() =>
      expect(coreWrites(coreHttp)).toEqual([
        { method: 'POST', path: '/api/downloads/qwen3-8b/resume', body: undefined }
      ])
    )
    noDialog()
  })

  it('lists several in one dialog, with Resume all', async () => {
    const { coreHttp } = start([paused('qwen3-8b'), paused('small-3b')])

    const box = await dialog()
    expect(within(box).getByText('Qwen3 8B')).toBeVisible()
    expect(within(box).getByText('Small 3B')).toBeVisible()
    fireEvent.click(within(box).getByRole('button', { name: 'Resume all' }))

    await waitFor(() =>
      expect(coreWrites(coreHttp)).toEqual([
        { method: 'POST', path: '/api/downloads/qwen3-8b/resume', body: undefined },
        { method: 'POST', path: '/api/downloads/small-3b/resume', body: undefined }
      ])
    )
  })

  it('"Not now" posts nothing and closes it', async () => {
    const { coreHttp } = start([paused('qwen3-8b')])

    fireEvent.click(await screen.findByRole('button', { name: 'Not now' }))

    await waitFor(noDialog)
    expect(coreWrites(coreHttp)).toEqual([])
  })

  it('Escape posts nothing and closes it', async () => {
    const { coreHttp } = start([paused('qwen3-8b')])
    await dialog()

    fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })

    await waitFor(noDialog)
    expect(coreWrites(coreHttp)).toEqual([])
  })

  it('stays quiet when nothing is paused', async () => {
    start([{ ...paused('qwen3-8b'), state: 'downloading', speed: 1 }])

    await settled()
    noDialog()
  })

  it('does not ask about a download that pauses later in this run', async () => {
    const { setup } = start([{ ...paused('qwen3-8b'), state: 'downloading', speed: 1 }])
    await settled()

    setup.emitDownloads([paused('qwen3-8b')])

    noDialog()
  })

  it('waits for core to be ready', async () => {
    renderWithStore(
      <Shell />,
      {},
      { coreState: { status: 'starting' }, setup: { catalog, downloads: [paused('qwen3-8b')] } }
    )

    await act(async () => {})
    noDialog()
  })
})

describe('offer to resume a Hugging Face download', () => {
  it('names it by repo and quant and resumes it by its encoded id', async () => {
    const { coreHttp } = start([{ ...paused('hf:o/r:Q4_K_M'), name: 'r-Q4_K_M.gguf' }])

    expect(await within(await dialog()).findByText('o/r · Q4_K_M')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))

    await waitFor(() =>
      expect(coreWrites(coreHttp)).toEqual([
        { method: 'POST', path: '/api/downloads/hf%3Ao%2Fr%3AQ4_K_M/resume', body: undefined }
      ])
    )
  })
})

describe('offer to resume the engine', () => {
  it('calls it the faster engine', async () => {
    start([paused('engine-cuda')])

    expect(await within(await dialog()).findByText('Faster engine')).toBeVisible()
  })
})

describe('offer to resume with the welcome page', () => {
  it("leaves out the page's download and the engine", async () => {
    start([paused('qwen3-8b'), paused('engine-cuda')], { models: [] })

    expect(await screen.findByRole('button', { name: 'Resume Qwen3 8B' })).toBeVisible()
    await settled()
    noDialog()
  })

  it('still offers the other paused downloads', async () => {
    start([paused('qwen3-8b'), paused('small-3b')], { models: [] })

    const box = await dialog()
    expect(within(box).getByText('Small 3B')).toBeVisible()
    expect(within(box).queryByText('Qwen3 8B')).not.toBeInTheDocument()
    expect(within(box).getByRole('button', { name: 'Resume' })).toBeVisible()
  })

  it('offers the engine when it is the only download', async () => {
    start([paused('engine-cuda')], { models: [] })

    expect(await within(await dialog()).findByText('Faster engine')).toBeVisible()
  })

  it('offers it when the Chat tab is not open', async () => {
    start([paused('qwen3-8b')], { models: [], saved: { lastRoute: 'code' } })

    expect(await within(await dialog()).findByText('Qwen3 8B')).toBeVisible()
  })
})

describe('offer to resume, over a saved chat without a model', () => {
  it('asks about the download of the welcome page, which is not on screen', async () => {
    start([paused('qwen3-8b')], { models: [], saved: { lastRoute: 'chat/c1' } })

    expect(within(await dialog()).getByText('Qwen3 8B')).toBeVisible()
  })
})
