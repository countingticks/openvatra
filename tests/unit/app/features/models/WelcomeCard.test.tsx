import { fireEvent, screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { coreApi } from '@app/core/coreApi'
import { Shell } from '@app/shell/Shell'
import { coreWrites } from '../../../fakeCoreHttp'
import { exampleConnection, exampleHardware, renderWithStore } from '../../../renderWithStore'
import type { ModelInfo } from '@app/core/types'
import type { DownloadItem } from '@app/core/types'
import type { CatalogEntry, CatalogView } from '@app/features/models/catalogView'

const GB = 1024 ** 3
const ready = { status: 'ready', port: 1234, version: '1', connection: exampleConnection } as const

const qwen: CatalogEntry = {
  id: 'qwen3-8b',
  name: 'Qwen3 8B',
  summary: 'Good all-round answers.',
  tags: ['chat'],
  licence: 'Apache-2.0',
  sizeBytes: 5 * GB,
  needsGB: 7,
  rank: 1,
  fit: 'fits',
  speed: 'unknown',
  tokensPerSecond: 0,
  installed: false,
  diskShortBytes: 0
}
const catalog: CatalogView = { entries: [qwen], diskFreeBytes: 100 * GB, recommended: qwen.id }

const item = (patch: Partial<DownloadItem> = {}): DownloadItem => ({
  id: qwen.id,
  name: `${qwen.id}.gguf`,
  state: 'downloading',
  bytes: 4.1 * GB,
  total: 5 * GB,
  speed: 0.5 * GB,
  ...patch
})

const engineItem = (patch: Partial<DownloadItem> = {}): DownloadItem => ({
  id: 'engine-cuda',
  name: 'cuda.zip',
  state: 'downloading',
  bytes: 0.3 * GB,
  total: 0.7 * GB,
  speed: 0.5 * GB,
  ...patch
})

const chatModel: ModelInfo = {
  id: 'Qwen3-8B',
  state: 'stopped',
  busy: false,
  sizeBytes: 5 * GB,
  kind: 'chat',
  context: null,
  moe: false,
  name: 'Qwen3-8B',
  quant: null,
  tags: [],
  memory: null
}

describe('welcome card', () => {
  it.each<[string, Partial<CatalogEntry>, string]>([
    ['fast', { speed: 'fast', tokensPerSecond: 40 }, '5.0 GB · Runs fast on your PC'],
    ['usable', { speed: 'usable', tokensPerSecond: 12 }, '5.0 GB · Runs at a usable speed on your PC'],
    [
      'slow and slower',
      { fit: 'slower', speed: 'slow', tokensPerSecond: 3 },
      '5.0 GB · Runs slowly on your PC'
    ]
  ])('says how fast the model runs when it is %s', async (_name, patch, line) => {
    const entry: CatalogEntry = { ...qwen, ...patch }
    renderWithStore(<Shell />, {}, { coreState: ready, setup: { catalog: { ...catalog, entries: [entry] } } })

    expect(await screen.findByText(line)).toBeInTheDocument()
  })

  it('recommends a model with its size and fit, and downloads it on click', async () => {
    const { coreHttp } = renderWithStore(<Shell />, {}, { coreState: ready, setup: { catalog } })

    expect(await screen.findByRole('heading', { name: "Let's get you a model" })).toBeInTheDocument()
    expect(screen.getByText(/RTX 4070 · 12 GB graphics memory · 32 GB memory/)).toBeInTheDocument()
    expect(screen.getByText('Qwen3 8B')).toBeInTheDocument()
    expect(screen.getByText('5.0 GB · Fits your PC')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Download' }))
    await waitFor(() =>
      expect(coreWrites(coreHttp)).toEqual([
        { method: 'POST', path: '/api/downloads', body: { catalogId: 'qwen3-8b' } }
      ])
    )
  })

  it('shows progress with time left while downloading, and cancels', async () => {
    const { coreHttp } = renderWithStore(
      <Shell />,
      {},
      { coreState: ready, setup: { catalog, downloads: [item()] } }
    )

    // Before core answers, the Chat tab (with its own, empty status region) shows; wait for the card's.
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent('4.1 of 5.0 GB · less than a minute left')
    )
    expect(screen.getByRole('progressbar', { name: 'Download progress' })).toHaveValue(82)

    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() =>
      expect(coreWrites(coreHttp)).toEqual([
        { method: 'DELETE', path: '/api/downloads/qwen3-8b', body: undefined }
      ])
    )
  })

  it('offers Resume when paused and Try again after an error', async () => {
    const { coreHttp, setup } = renderWithStore(
      <Shell />,
      {},
      { coreState: ready, setup: { catalog, downloads: [item({ state: 'paused' })] } }
    )
    // Paused at start, so the resume offer opens once the catalog is in; its button is the one to press.
    await screen.findByRole('dialog')
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    await waitFor(() =>
      expect(coreWrites(coreHttp)).toEqual([
        { method: 'POST', path: '/api/downloads/qwen3-8b/resume', body: undefined }
      ])
    )

    setup.emitDownloads([item({ state: 'error', error: 'the connection dropped' })])
    expect(await screen.findByText('The download stopped: the connection dropped')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(coreWrites(coreHttp)).toHaveLength(2))
    expect(coreWrites(coreHttp)[1]).toEqual({
      method: 'POST',
      path: '/api/downloads/qwen3-8b/resume',
      body: undefined
    })
  })

  it('says so when no model fits, without a Download button', async () => {
    renderWithStore(
      <Shell />,
      {},
      {
        coreState: ready,
        setup: { catalog: { entries: [{ ...qwen, fit: 'tooBig' }], diskFreeBytes: null, recommended: null } }
      }
    )

    expect(await screen.findByText(/None of the models we offer will run well/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Download' })).not.toBeInTheDocument()
  })

  it('disables Download and explains when the disk is too full', async () => {
    renderWithStore(
      <Shell />,
      {},
      {
        coreState: ready,
        setup: { catalog: { ...catalog, entries: [{ ...qwen, diskShortBytes: 2 * GB }] } }
      }
    )

    expect(await screen.findByRole('alert')).toHaveTextContent('about 2.0 GB more is needed')
    expect(screen.getByRole('button', { name: 'Download' })).toBeDisabled()
  })

  it('shows the reason when core refuses the download', async () => {
    const { coreHttp } = renderWithStore(<Shell />, {}, { coreState: ready, setup: { catalog } })
    coreHttp.respond('POST', '/api/downloads', () => ({
      status: 409,
      body: { error: 'not_enough_space', message: 'no space' }
    }))

    fireEvent.click(await screen.findByRole('button', { name: 'Download' }))

    expect(await screen.findByRole('alert')).toHaveTextContent('no space')
  })

  it("shows core's models folder", async () => {
    renderWithStore(
      <Shell />,
      {},
      { coreState: ready, setup: { catalog }, llamacppSettings: { modelsDir: 'D:\\AI' } }
    )

    expect(await screen.findByText(/saved in D:\\AI\./)).toBeInTheDocument()
  })

  it('changes the folder through the system dialog', async () => {
    const { pick } = renderWithStore(<Shell />, {}, { coreState: ready, setup: { catalog } })
    expect(await screen.findByText(/OpenVatra\\Models folder/)).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Change…' }))

    await waitFor(() => expect(pick).toHaveBeenCalledWith('modelsDir'))
  })

  it('shows no alert when the folder was saved, and the reason when it was not', async () => {
    const { pick } = renderWithStore(<Shell />, {}, { coreState: ready, setup: { catalog } })
    expect(await screen.findByText(/OpenVatra\\Models folder/)).toBeInTheDocument()
    pick.mockResolvedValueOnce(true)

    fireEvent.click(screen.getByRole('button', { name: 'Change…' }))
    await waitFor(() => expect(pick).toHaveBeenCalledTimes(1))
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()

    pick.mockRejectedValueOnce(new Error("Error invoking remote method 'files:pick': Error: disk full"))
    fireEvent.click(screen.getByRole('button', { name: 'Change…' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('disk full')
  })

  it('is not shown once there is a chat model, or while the service is starting', async () => {
    const { store } = renderWithStore(
      <Shell />,
      {},
      { coreState: ready, models: [chatModel], setup: { catalog } }
    )
    // The welcome card may show until the models arrive; only then does the page say anything about them.
    await waitFor(() =>
      expect(coreApi.endpoints.listModels.select()(store.getState()).data?.models).toHaveLength(1)
    )
    // Then the page settles on Chat, the welcome card gone.
    await waitFor(() => expect(screen.getByRole('heading', { name: 'New chat' })).toBeInTheDocument())
    expect(screen.queryByRole('heading', { name: "Let's get you a model" })).not.toBeInTheDocument()
  })
})

describe('welcome card with the faster engine', () => {
  const cudaBytes = 767_031_811
  const posts = (http: Parameters<typeof coreWrites>[0]): unknown[] =>
    coreWrites(http)
      .filter((write) => write.method === 'POST' && write.path === '/api/downloads')
      .map((write) => write.body)
  const amd = {
    ...exampleHardware,
    gpu: { ...exampleHardware.gpu!, name: 'AMD Radeon RX 7800 XT', vendor: 'amd' }
  }

  it('offers the engine with the first model on an NVIDIA card, engine first', async () => {
    const { coreHttp } = renderWithStore(
      <Shell />,
      {},
      { coreState: ready, setup: { catalog }, engines: { cudaBytes } }
    )

    expect(
      await screen.findByText('Includes the faster engine for your NVIDIA card (731 MB)')
    ).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Download' }))

    await waitFor(() => expect(posts(coreHttp)).toHaveLength(2))
    expect(posts(coreHttp)).toEqual([{ engine: 'cuda' }, { catalogId: 'qwen3-8b' }])
  })

  it('leaves the engine out on an AMD card', async () => {
    const { coreHttp } = renderWithStore(
      <Shell />,
      {},
      { coreState: ready, setup: { catalog, hardware: amd }, engines: { cudaBytes } }
    )

    fireEvent.click(await screen.findByRole('button', { name: 'Download' }))

    await waitFor(() => expect(posts(coreHttp)).toEqual([{ catalogId: 'qwen3-8b' }]))
    expect(screen.queryByText(/Includes the faster engine/)).not.toBeInTheDocument()
  })

  it.each([
    ['CUDA is stale', { engines: { cudaBytes, cuda: 'stale' as const } }],
    ['the build is bundled', { engines: { cudaBytes }, engineSettings: { build: 'bundled' as const } }],
    ['there is no CUDA pin', { engines: { cudaBytes: 0 } }]
  ])('leaves the engine out when %s', async (_name, options) => {
    const { coreHttp } = renderWithStore(<Shell />, {}, { coreState: ready, setup: { catalog }, ...options })

    fireEvent.click(await screen.findByRole('button', { name: 'Download' }))

    await waitFor(() => expect(posts(coreHttp)).toEqual([{ catalogId: 'qwen3-8b' }]))
    expect(screen.queryByText(/Includes the faster engine/)).not.toBeInTheDocument()
  })

  it('still downloads the model when the engine is refused, without an alert', async () => {
    const { coreHttp } = renderWithStore(
      <Shell />,
      {},
      { coreState: ready, setup: { catalog }, engines: { cudaBytes } }
    )
    coreHttp.respond('POST', '/api/downloads', (request) =>
      (request.body as { engine?: string }).engine
        ? { status: 409, body: { error: 'busy', message: 'already downloading' } }
        : { status: 202, body: {} }
    )

    fireEvent.click(await screen.findByRole('button', { name: 'Download' }))

    await waitFor(() => expect(posts(coreHttp)).toEqual([{ engine: 'cuda' }, { catalogId: 'qwen3-8b' }]))
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('adds the downloading engine to the one progress', async () => {
    renderWithStore(
      <Shell />,
      {},
      {
        coreState: ready,
        setup: { catalog, downloads: [item({ state: 'queued', bytes: 0 }), engineItem()] },
        engines: { cudaBytes }
      }
    )

    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('0.3 of 5.7 GB · '))
    expect(screen.getByRole('progressbar', { name: 'Download progress' })).toHaveValue(5)
  })

  it('counts a finished engine in full', async () => {
    renderWithStore(
      <Shell />,
      {},
      {
        coreState: ready,
        setup: {
          catalog,
          downloads: [item({ bytes: 2 * GB }), engineItem({ state: 'done', bytes: 0.7 * GB })]
        }
      }
    )

    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('2.7 of 5.7 GB'))
  })

  it('leaves a failed engine out', async () => {
    renderWithStore(
      <Shell />,
      {},
      {
        coreState: ready,
        setup: {
          catalog,
          downloads: [item({ bytes: 1 * GB }), engineItem({ state: 'error', error: 'dropped' })]
        }
      }
    )

    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('1.0 of 5.0 GB'))
  })

  it('cancels both downloads', async () => {
    const { coreHttp } = renderWithStore(
      <Shell />,
      {},
      { coreState: ready, setup: { catalog, downloads: [item(), engineItem()] } }
    )

    fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }))

    await waitFor(() => expect(coreWrites(coreHttp)).toHaveLength(2))
    expect(
      coreWrites(coreHttp)
        .map((write) => `${write.method} ${write.path}`)
        .sort()
    ).toEqual(['DELETE /api/downloads/engine-cuda', 'DELETE /api/downloads/qwen3-8b'])
  })

  it('resumes both downloads', async () => {
    const { coreHttp, setup } = renderWithStore(
      <Shell />,
      {},
      { coreState: ready, setup: { catalog, downloads: [item(), engineItem()] } }
    )
    await screen.findByRole('button', { name: 'Cancel' })
    setup.emitDownloads([item({ state: 'paused' }), engineItem({ state: 'paused' })])

    fireEvent.click(await screen.findByRole('button', { name: 'Resume', hidden: true }))

    await waitFor(() => expect(coreWrites(coreHttp)).toHaveLength(2))
    expect(
      coreWrites(coreHttp)
        .map((write) => write.path)
        .sort()
    ).toEqual(['/api/downloads/engine-cuda/resume', '/api/downloads/qwen3-8b/resume'])
  })
})

describe('welcome card on a host without files', () => {
  it('has no Change… link but still says where models are saved', async () => {
    renderWithStore(<Shell />, {}, { coreState: ready, setup: { catalog }, omit: ['files'] })

    expect(await screen.findByText(/Models are saved in/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Change…' })).toBeNull()
  })
})
