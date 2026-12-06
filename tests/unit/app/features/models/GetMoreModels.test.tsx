import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Shell } from '@app/shell/Shell'
import { coreWrites, type FakeCoreHttp } from '../../../fakeCoreHttp'
import { exampleConnection, renderWithStore } from '../../../renderWithStore'
import { showHint } from '../../../showHint'
import { settingsOpened } from '@app/store/uiSlice'
import type { Repo } from '@app/core/generated'
import type { DownloadItem } from '@app/core/types'
import type { CatalogEntry, CatalogView } from '@app/features/models/catalogView'

const GB = 1024 ** 3

/** The writes that change something; the GPU card's refresh of the hardware numbers is not about the catalog. */
const writes = (http: FakeCoreHttp): ReturnType<typeof coreWrites> =>
  coreWrites(http).filter((write) => write.path !== '/api/hardware/refresh')
const ready = { status: 'ready', port: 1234, version: '1', connection: exampleConnection } as const

const entry = (patch: Partial<CatalogEntry>): CatalogEntry => ({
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
  diskShortBytes: 0,
  ...patch
})
const qwen = entry({})
const huge = entry({
  id: 'big-70b',
  name: 'Big 70B',
  sizeBytes: 40 * GB,
  fit: 'tooBig',
  tags: ['chat', 'large']
})
const full = entry({ id: 'mid-14b', name: 'Mid 14B', sizeBytes: 9 * GB, diskShortBytes: 2 * GB })
const have = entry({ id: 'small-3b', name: 'Small 3B', sizeBytes: 2 * GB, fit: 'slower', installed: true })

const catalog = (...entries: CatalogEntry[]): CatalogView => ({
  entries,
  diskFreeBytes: 100 * GB,
  recommended: qwen.id
})

/** The tab's own content: the Downloading card above the tabs shows the same controls. */
const panel = (dialog: HTMLElement): Promise<HTMLElement> => within(dialog).findByRole('tabpanel')

/** Settings on Models, with its Get more models tab open; `dialog` is the Settings dialog. */
async function openDialog(
  view: CatalogView,
  downloads: DownloadItem[] = []
): Promise<ReturnType<typeof renderWithStore> & { dialog: HTMLElement }> {
  const rendered = renderWithStore(<Shell />, {}, { coreState: ready, setup: { catalog: view, downloads } })
  act(() => {
    rendered.store.dispatch(settingsOpened({ section: 'models', tab: 'more' }))
  })
  const dialog = await screen.findByRole('dialog', { name: 'Settings' })
  return { ...rendered, dialog }
}

describe('Get more models', () => {
  it('adds a speed word with its tooltip after the fit word, but not for a model that is too big', async () => {
    const usable = entry({
      id: 'mid-9b',
      name: 'Mid 9B',
      fit: 'slower',
      speed: 'usable',
      tokensPerSecond: 12
    })
    const tooBig = entry({
      id: 'huge-70b',
      name: 'Huge 70B',
      fit: 'tooBig',
      speed: 'slow',
      tokensPerSecond: 2
    })
    const { dialog } = await openDialog(catalog(usable, tooBig))

    await within(dialog).findByText('Mid 9B')
    expect(within(dialog).getByText('Slower')).toBeInTheDocument()
    expect(within(dialog).getByText('usable')).toHaveAttribute(
      'title',
      'About 12 tokens per second (estimate)'
    )
    expect(within(dialog).queryByText('slow')).not.toBeInTheDocument()
  })

  it('lists each model with tags, size, fit and the Recommended mark, and downloads one', async () => {
    const { coreHttp, dialog } = await openDialog(catalog(qwen, huge, full, have))

    await within(dialog).findByText('Qwen3 8B')
    expect(within(dialog).getByText('Recommended')).toBeInTheDocument()
    expect(within(dialog).getByText('Large')).toBeInTheDocument()
    expect(within(dialog).getAllByText('Fits')).toHaveLength(2)
    expect(within(dialog).getByText('5.0 GB')).toBeInTheDocument()
    expect(within(dialog).getByText('Slower')).toBeInTheDocument()
    expect(within(dialog).queryByText(/Good all-round answers/)).not.toBeInTheDocument()

    fireEvent.click(within(dialog).getByRole('button', { name: 'Download Qwen3 8B' }))
    await waitFor(() =>
      expect(writes(coreHttp)).toEqual([
        { method: 'POST', path: '/api/downloads', body: { catalogId: 'qwen3-8b' } }
      ])
    )
  })

  it("shows core's reason when it refuses a download", async () => {
    const { coreHttp, dialog } = await openDialog(catalog(qwen))
    coreHttp.respond('POST', '/api/downloads', () => ({
      status: 409,
      body: { error: 'not_enough_space', message: 'Not enough free space for Qwen3 8B.' }
    }))

    fireEvent.click(await within(dialog).findByRole('button', { name: 'Download Qwen3 8B' }))

    expect(await within(dialog).findByRole('alert')).toHaveTextContent('Not enough free space for Qwen3 8B.')
  })

  it('asks before downloading a model that is too big for the PC', async () => {
    const { coreHttp, dialog } = await openDialog(catalog(qwen, huge))

    fireEvent.click(await within(dialog).findByRole('button', { name: 'Download Big 70B' }))
    expect(writes(coreHttp)).toEqual([])
    expect(within(dialog).getByText(/too big for your PC/)).toBeInTheDocument()

    fireEvent.click(within(dialog).getByRole('button', { name: 'Download anyway' }))
    await waitFor(() =>
      expect(writes(coreHttp)).toEqual([
        { method: 'POST', path: '/api/downloads', body: { catalogId: 'big-70b' } }
      ])
    )
  })

  it("can't download a model the disk has no room for", async () => {
    const { dialog } = await openDialog(catalog(qwen, full))

    expect(await within(dialog).findByRole('button', { name: 'Download Mid 14B' })).toBeDisabled()
    expect(within(dialog).getByText(/about 2\.0 GB more is needed/)).toBeInTheDocument()
  })

  it('reads Suggested and Picked to fit this PC in the header', async () => {
    const { dialog } = await openDialog(catalog(qwen))

    expect(await within(dialog).findByText('Suggested')).toBeInTheDocument()
    expect(within(dialog).getByText('Picked to fit this PC')).toBeInTheDocument()
  })

  it('shows the bar and the speed of a downloading row, and Pause sends the pause', async () => {
    const { coreHttp, dialog } = await openDialog(catalog(qwen), [
      {
        id: qwen.id,
        name: 'qwen3-8b.gguf',
        state: 'downloading',
        bytes: 2.1 * GB,
        total: 5 * GB,
        speed: 38 * 1024 ** 2
      }
    ])

    expect(await within(await panel(dialog)).findByText('2.1 of 5.0 GB · 38 MB/s')).toBeInTheDocument()
    expect(
      within(await panel(dialog)).getByRole('progressbar', { name: 'Download progress' })
    ).toBeInTheDocument()
    fireEvent.click(within(await panel(dialog)).getByRole('button', { name: 'Pause Qwen3 8B' }))
    await waitFor(() =>
      expect(writes(coreHttp)).toEqual([
        { method: 'POST', path: '/api/downloads/qwen3-8b/pause', body: undefined }
      ])
    )
  })

  it('offers Resume and Cancel for a paused row, and neither while verifying', async () => {
    const { setup, dialog } = await openDialog(catalog(qwen), [
      { id: qwen.id, name: 'qwen3-8b.gguf', state: 'downloading', bytes: 1 * GB, total: 5 * GB, speed: 0 }
    ])

    await within(await panel(dialog)).findByText('1.0 of 5.0 GB')
    // A queue that starts paused opens the resume dialog; a download that pauses in this run does not.
    setup.emitDownloads([
      { id: qwen.id, name: 'qwen3-8b.gguf', state: 'paused', bytes: 1 * GB, total: 5 * GB, speed: 0 }
    ])
    expect(await within(await panel(dialog)).findByText('Paused · 1.0 of 5.0 GB')).toBeInTheDocument()
    expect(
      await within(await panel(dialog)).findByRole('button', { name: 'Resume Qwen3 8B' })
    ).toBeInTheDocument()
    expect(within(await panel(dialog)).getByRole('button', { name: 'Cancel Qwen3 8B' })).toBeInTheDocument()

    setup.emitDownloads([
      { id: qwen.id, name: 'qwen3-8b.gguf', state: 'verifying', bytes: 5 * GB, total: 5 * GB, speed: 0 }
    ])
    expect(await within(await panel(dialog)).findByText('Checking the download…')).toBeInTheDocument()
    expect(
      within(await panel(dialog)).queryByRole('button', { name: 'Resume Qwen3 8B' })
    ).not.toBeInTheDocument()
    expect(
      within(await panel(dialog)).queryByRole('button', { name: 'Cancel Qwen3 8B' })
    ).not.toBeInTheDocument()
  })

  it('cancels a model being downloaded', async () => {
    const { coreHttp, dialog } = await openDialog(catalog(qwen), [
      { id: qwen.id, name: 'qwen3-8b.gguf', state: 'downloading', bytes: 1 * GB, total: 5 * GB, speed: 0 }
    ])

    expect(await within(await panel(dialog)).findByText('1.0 of 5.0 GB')).toBeInTheDocument()
    fireEvent.click(within(await panel(dialog)).getByRole('button', { name: 'Cancel Qwen3 8B' }))
    await waitFor(() =>
      expect(writes(coreHttp)).toEqual([
        { method: 'DELETE', path: '/api/downloads/qwen3-8b', body: undefined }
      ])
    )
  })

  it('resumes a download that paused in this run', async () => {
    const { coreHttp, setup, dialog } = await openDialog(catalog(qwen), [
      { id: qwen.id, name: 'qwen3-8b.gguf', state: 'downloading', bytes: 1 * GB, total: 5 * GB, speed: 0 }
    ])
    await within(await panel(dialog)).findByText('1.0 of 5.0 GB')

    setup.emitDownloads([
      { id: qwen.id, name: 'qwen3-8b.gguf', state: 'paused', bytes: 1 * GB, total: 5 * GB, speed: 0 }
    ])
    fireEvent.click(await within(await panel(dialog)).findByRole('button', { name: 'Resume Qwen3 8B' }))

    await waitFor(() =>
      expect(writes(coreHttp)).toEqual([
        { method: 'POST', path: '/api/downloads/qwen3-8b/resume', body: undefined }
      ])
    )
  })

  it("opens Settings on the Get more models tab from the welcome card's See other models", async () => {
    renderWithStore(<Shell />, {}, { coreState: ready, setup: { catalog: catalog(qwen) } })

    fireEvent.click(await screen.findByRole('button', { name: 'See other models' }))

    const dialog = await screen.findByRole('dialog', { name: 'Settings' })
    expect(within(dialog).getByRole('tab', { name: 'Get more models' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    expect(await within(dialog).findByText('Qwen3 8B')).toBeInTheDocument()
  })
})

const repo = (patch: Partial<Repo> = {}): Repo => ({
  id: 'unsloth/Qwen3-Coder-GGUF',
  owner: 'unsloth',
  name: 'Qwen3-Coder-GGUF',
  tags: ['Code'],
  downloads: 1_400_000,
  likes: 230,
  updatedAt: '2026-11-10T12:00:00Z',
  quants: 3,
  ...patch
})

const searchRequests = (http: FakeCoreHttp): URL[] =>
  http.requests.map((request) => new URL(request.url)).filter((url) => url.pathname === '/api/hf/search')

async function search(dialog: HTMLElement, text: string): Promise<HTMLElement> {
  const field = await within(dialog).findByRole('searchbox', { name: 'Search Hugging Face' })
  fireEvent.change(field, { target: { value: text } })
  return field
}

describe('Get more models: searching Hugging Face', () => {
  const asked = (http: FakeCoreHttp): (string | null)[] =>
    searchRequests(http).map((url) => url.searchParams.get('q'))
  const wait = async (ms: number): Promise<void> => {
    await act(() => vi.advanceTimersByTimeAsync(ms))
  }
  /** Types into the field; synchronous, as findBy would wait on the faked timers. */
  function type(dialog: HTMLElement, text: string): HTMLElement {
    const field = within(dialog).getByRole('searchbox', { name: 'Search Hugging Face' })
    fireEvent.change(field, { target: { value: text } })
    return field
  }
  /** The dialog with the field found, and timers faked from here on; each case ends with vi.useRealTimers(). */
  async function typing(): Promise<Awaited<ReturnType<typeof openDialog>>> {
    const opened = await openDialog(catalog(qwen))
    await within(opened.dialog).findByRole('searchbox', { name: 'Search Hugging Face' })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    return opened
  }

  it('sends nothing at 399 ms after the last key, and the query at 400 ms', async () => {
    const { coreHttp, dialog } = await typing()
    try {
      coreHttp.answer('/api/hf/search', { repos: [repo()] })

      type(dialog, 'qwen coder')
      await wait(399)
      expect(searchRequests(coreHttp)).toHaveLength(0)
      await wait(1)
      expect(asked(coreHttp)).toEqual(['qwen coder'])
    } finally {
      vi.useRealTimers()
    }
    await within(dialog).findByText('unsloth /')
  })

  it('sends one request for keys typed 100 ms apart', async () => {
    const { coreHttp, dialog } = await typing()
    try {
      coreHttp.answer('/api/hf/search', { repos: [repo()] })

      for (const text of ['q', 'qw', 'qwe', 'qwen']) {
        type(dialog, text)
        await wait(100)
      }
      await wait(400)
      expect(asked(coreHttp)).toEqual(['qwen'])
    } finally {
      vi.useRealTimers()
    }
  })

  it('searches at once on Enter, and the pending timer then sends nothing more', async () => {
    const { coreHttp, dialog } = await typing()
    try {
      coreHttp.answer('/api/hf/search', { repos: [repo()] })

      fireEvent.submit(type(dialog, 'qwen'))
      await wait(0)
      expect(asked(coreHttp)).toEqual(['qwen'])
      await wait(1000)
      expect(asked(coreHttp)).toEqual(['qwen'])
    } finally {
      vi.useRealTimers()
    }
  })

  it('sends nothing for a single character', async () => {
    const { coreHttp, dialog } = await typing()
    try {
      fireEvent.submit(type(dialog, ' q '))
      await wait(1000)

      expect(searchRequests(coreHttp)).toHaveLength(0)
      expect(within(dialog).getByText('Suggested')).toBeInTheDocument()
    } finally {
      vi.useRealTimers()
    }
  })

  it('sends nothing when the field is cleared before the pause, and shows Suggested', async () => {
    const { coreHttp, dialog } = await typing()
    try {
      const field = type(dialog, 'qwen')
      await wait(200)
      fireEvent.change(field, { target: { value: '' } })
      await wait(1000)

      expect(searchRequests(coreHttp)).toHaveLength(0)
      expect(within(dialog).getByText('Suggested')).toBeInTheDocument()
    } finally {
      vi.useRealTimers()
    }
  })

  it('sends nothing when Escape comes before the pause', async () => {
    const { coreHttp, dialog } = await typing()
    try {
      coreHttp.answer('/api/hf/search', { repos: [repo()] })
      const field = type(dialog, 'qwen')
      await wait(400)
      expect(asked(coreHttp)).toEqual(['qwen'])

      type(dialog, 'llama')
      await wait(200)
      fireEvent.keyDown(field, { key: 'Escape' })
      await wait(1000)

      expect(asked(coreHttp)).toEqual(['qwen'])
      expect(field).toHaveValue('')
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows Searching… and not the old repos for a new query until its answer is read', async () => {
    const { coreHttp, dialog } = await typing()
    try {
      coreHttp.answer('/api/hf/search', { repos: [repo()] })
      type(dialog, 'qwen')
      await wait(400)
    } finally {
      vi.useRealTimers()
    }
    await within(dialog).findByText('unsloth /')

    coreHttp.answer('/api/hf/search', {
      repos: [repo({ id: 'meta/Llama-GGUF', owner: 'meta', name: 'Llama-GGUF' })]
    })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      type(dialog, 'llama')
      // Synchronously: the debounce fires and the search starts, but no promise runs before the checks, so the
      // fake's answer can't arrive first (the async advance let it, on a fast run).
      act(() => {
        vi.advanceTimersByTime(400)
      })
      expect(within(dialog).getByText('Searching…')).toBeInTheDocument()
      expect(within(dialog).queryByText('unsloth /')).not.toBeInTheDocument()
    } finally {
      vi.useRealTimers()
    }
  })

  it('says where the search goes, before and after searching', async () => {
    const { coreHttp, dialog } = await openDialog(catalog(qwen))
    coreHttp.answer('/api/hf/search', { repos: [repo()] })
    const note = 'Your search goes to huggingface.co. Nothing else leaves your PC.'
    expect(await within(dialog).findByText(note)).toBeInTheDocument()

    fireEvent.submit(await search(dialog, 'qwen'))
    await within(dialog).findByText('unsloth /')

    expect(within(dialog).getByText(note)).toBeInTheDocument()
  })

  it('shows each repo with its counts and age, under a header with the number of results', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-11-24T12:00:00Z'))
    try {
      const { coreHttp, dialog } = await openDialog(catalog(qwen))
      coreHttp.answer('/api/hf/search', {
        repos: [
          repo(),
          repo({ id: 'a/b', owner: 'a', name: 'b' }),
          repo({ id: 'c/d', owner: 'c', name: 'd' })
        ]
      })

      fireEvent.submit(await search(dialog, 'qwen'))

      await within(dialog).findByText('Results 1–3')
      expect(within(dialog).getByText('Hugging Face · GGUF only')).toBeInTheDocument()
      expect(within(dialog).getByText('unsloth /')).toBeInTheDocument()
      expect(within(dialog).getByText('Qwen3-Coder-GGUF')).toBeInTheDocument()
      expect(within(dialog).getAllByText('Code')).toHaveLength(3)
      expect(within(dialog).getAllByLabelText('1.4M downloads')).toHaveLength(3)
      expect(within(dialog).getAllByLabelText('230 likes')).toHaveLength(3)
      expect(within(dialog).getAllByText('3 quants')).toHaveLength(3)
      expect(within(dialog).getAllByText('2 weeks ago')).toHaveLength(3)
    } finally {
      vi.useRealTimers()
    }
  })

  it('says when Hugging Face could not be reached, and asks again on Enter', async () => {
    const { coreHttp, dialog } = await openDialog(catalog(qwen))
    coreHttp.answer(
      '/api/hf/search',
      { error: 'hf_unreachable', message: 'Hugging Face did not answer.' },
      { status: 502 }
    )

    const field = await search(dialog, 'qwen')
    fireEvent.submit(field)
    expect(await within(dialog).findByRole('alert')).toHaveTextContent(
      "Hugging Face couldn't be reached. Check your connection and press Enter to try again."
    )
    expect(searchRequests(coreHttp)).toHaveLength(1)

    fireEvent.submit(field)
    await waitFor(() => expect(searchRequests(coreHttp)).toHaveLength(2))
  })

  it('says when nothing matches', async () => {
    const { coreHttp, dialog } = await openDialog(catalog(qwen))
    coreHttp.answer('/api/hf/search', { repos: [] })

    fireEvent.submit(await search(dialog, 'zzz'))

    expect(await within(dialog).findByText('No GGUF models match "zzz".')).toBeInTheDocument()
  })

  it('returns to Suggested on Escape in the field and keeps Settings open', async () => {
    const { coreHttp, dialog } = await openDialog(catalog(qwen))
    coreHttp.answer('/api/hf/search', { repos: [repo()] })
    const field = await search(dialog, 'qwen')
    fireEvent.submit(field)
    await within(dialog).findByText('unsloth /')

    fireEvent.keyDown(field, { key: 'Escape' })

    expect(await within(dialog).findByText('Qwen3 8B')).toBeInTheDocument()
    expect(field).toHaveValue('')
    expect(screen.getByRole('dialog', { name: 'Settings' })).toBeInTheDocument()
  })

  it('returns to Suggested when the field is cleared', async () => {
    const { coreHttp, dialog } = await openDialog(catalog(qwen))
    coreHttp.answer('/api/hf/search', { repos: [repo()] })
    const field = await search(dialog, 'qwen')
    fireEvent.submit(field)
    await within(dialog).findByText('unsloth /')

    fireEvent.change(field, { target: { value: '' } })

    expect(await within(dialog).findByText('Qwen3 8B')).toBeInTheDocument()
  })
})

describe('Get more models: pages of results', () => {
  /** Ten repos o/r<page*10 + i> a page; the third page (2) is the last. */
  function pages(http: FakeCoreHttp): void {
    http.respond('GET', '/api/hf/search', (call) => {
      const page = Number(new URL(call.url).searchParams.get('page') ?? '0')
      const repos = Array.from({ length: 10 }, (_, i) => {
        const n = page * 10 + i + 1
        return repo({ id: `o/r${n}`, owner: 'o', name: `r${n}` })
      })
      return { body: { repos, page, hasMore: page < 2 } }
    })
  }
  beforeEach(() => {
    Element.prototype.scrollIntoView = vi.fn()
  })
  afterEach(() => {
    // @ts-expect-error jsdom has none; the describe added it
    delete Element.prototype.scrollIntoView
    delete document.documentElement.dataset.motion
    vi.restoreAllMocks()
  })
  const pageParams = (http: FakeCoreHttp): (string | null)[] =>
    searchRequests(http).map((url) => url.searchParams.get('page'))
  const next = (dialog: HTMLElement): HTMLElement => within(dialog).getByRole('button', { name: 'Next ›' })
  const previous = (dialog: HTMLElement): HTMLElement =>
    within(dialog).getByRole('button', { name: '‹ Previous' })

  async function firstPage(): Promise<ReturnType<typeof openDialog> extends Promise<infer T> ? T : never> {
    const opened = await openDialog(catalog(qwen))
    pages(opened.coreHttp)
    fireEvent.submit(await search(opened.dialog, 'qwen'))
    await within(opened.dialog).findByText('Results 1–10')
    return opened
  }

  it('reads Results 1–10 on the first page, with Previous disabled and Next enabled', async () => {
    const { dialog } = await firstPage()

    expect(previous(dialog)).toBeDisabled()
    expect(within(dialog).getByText('Page 1')).toBeInTheDocument()
    expect(next(dialog)).toBeEnabled()
  })

  it('asks page 1 on Next, shows Results 11–20 and moves focus to its heading', async () => {
    const { coreHttp, dialog } = await firstPage()

    fireEvent.click(next(dialog))

    const heading = await within(dialog).findByRole('heading', { name: 'Results 11–20' })
    expect(within(dialog).getByText('Page 2')).toBeInTheDocument()
    expect(within(dialog).getByText('r11')).toBeInTheDocument()
    expect(pageParams(coreHttp)).toEqual(['0', '1'])
    await waitFor(() => expect(heading).toHaveFocus())
  })

  it('does not scroll on the first page', async () => {
    await firstPage()

    expect(Element.prototype.scrollIntoView).not.toHaveBeenCalled()
  })

  it('scrolls the heading to the top and focuses it without scrolling on Next', async () => {
    const focus = vi.spyOn(HTMLElement.prototype, 'focus')
    const { dialog } = await firstPage()

    fireEvent.click(next(dialog))

    const heading = await within(dialog).findByRole('heading', { name: 'Results 11–20' })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(Element.prototype.scrollIntoView).toHaveBeenCalledTimes(1)
    expect(vi.mocked(Element.prototype.scrollIntoView).mock.contexts[0]).toBe(heading)
    expect(Element.prototype.scrollIntoView).toHaveBeenCalledWith({ block: 'start', behavior: 'smooth' })
    expect(focus.mock.contexts).toContain(heading)
    expect(focus).toHaveBeenCalledWith({ preventScroll: true })
  })

  it('scrolls instantly with Animations off', async () => {
    const { dialog } = await firstPage()
    // After the shell has made its own decision on <html>.
    await act(async () => {
      document.documentElement.dataset.motion = 'reduce'
    })
    fireEvent.click(next(dialog))
    await within(dialog).findByText('Results 11–20')
    vi.mocked(Element.prototype.scrollIntoView).mockClear()

    fireEvent.click(previous(dialog))
    await within(dialog).findByText('Results 1–10')

    await waitFor(() =>
      expect(Element.prototype.scrollIntoView).toHaveBeenCalledWith({ block: 'start', behavior: 'auto' })
    )
  })

  it('disables Next on the last page', async () => {
    const { dialog } = await firstPage()

    fireEvent.click(next(dialog))
    await within(dialog).findByText('Results 11–20')
    fireEvent.click(next(dialog))
    await within(dialog).findByText('Results 21–30')

    expect(next(dialog)).toBeDisabled()
  })

  it('goes back with Previous without asking again', async () => {
    const { coreHttp, dialog } = await firstPage()
    fireEvent.click(next(dialog))
    await within(dialog).findByText('Results 11–20')

    fireEvent.click(previous(dialog))

    expect(await within(dialog).findByText('Results 1–10')).toBeInTheDocument()
    expect(pageParams(coreHttp)).toEqual(['0', '1'])
  })

  it('hints the Files chevron as Files', async () => {
    const { dialog } = await firstPage()
    const files = within(dialog).getByRole('button', { name: 'Files in o/r1' })

    expect(files).not.toHaveAttribute('title')
    expect(await showHint(files)).toHaveTextContent(/^Files$/)
  })

  it('closes a repo opened on a page after Next and Previous', async () => {
    const { dialog } = await firstPage()
    fireEvent.click(next(dialog))
    await within(dialog).findByText('Results 11–20')
    const files = within(dialog).getByRole('button', { name: 'Files in o/r11' })
    fireEvent.click(files)
    expect(files).toHaveAttribute('aria-expanded', 'true')

    fireEvent.click(previous(dialog))
    await within(dialog).findByText('Results 1–10')
    fireEvent.click(next(dialog))
    await within(dialog).findByText('Results 11–20')

    expect(within(dialog).getByRole('button', { name: 'Files in o/r11' })).toHaveAttribute(
      'aria-expanded',
      'false'
    )
  })

  it('shows no page navigation for a single page', async () => {
    const { coreHttp, dialog } = await openDialog(catalog(qwen))
    coreHttp.answer('/api/hf/search', { repos: [repo()], page: 0, hasMore: false })

    fireEvent.submit(await search(dialog, 'qwen'))
    await within(dialog).findByText('Results 1–1')

    expect(within(dialog).queryByRole('navigation', { name: 'Result pages' })).not.toBeInTheDocument()
  })

  it('starts a new query on page 0', async () => {
    const { coreHttp, dialog } = await firstPage()
    fireEvent.click(next(dialog))
    await within(dialog).findByText('Results 11–20')

    fireEvent.submit(await search(dialog, 'llama'))
    await within(dialog).findByText('Results 1–10')

    const last = searchRequests(coreHttp).at(-1)
    expect([last?.searchParams.get('q'), last?.searchParams.get('page')]).toEqual(['llama', '0'])
  })

  it('sorts by trending first, and a new sort asks again from page 0', async () => {
    const { coreHttp, dialog } = await firstPage()
    fireEvent.click(next(dialog))
    await within(dialog).findByText('Results 11–20')
    const sortBy = within(dialog).getByRole('radiogroup', { name: 'Sort by' })
    expect(within(sortBy).getByRole('radio', { name: 'Trending' })).toBeChecked()

    fireEvent.click(within(sortBy).getByRole('radio', { name: 'Newest' }))
    await within(dialog).findByText('Results 1–10')

    const sent = searchRequests(coreHttp).map((url) => [
      url.searchParams.get('sort'),
      url.searchParams.get('page')
    ])
    expect(sent[0]).toEqual(['trending', '0'])
    expect(sent.at(-1)).toEqual(['newest', '0'])
  })

  it('shows no sort before a search', async () => {
    const { dialog } = await openDialog(catalog(qwen))
    await within(dialog).findByRole('searchbox', { name: 'Search Hugging Face' })
    expect(within(dialog).queryByRole('radiogroup', { name: 'Sort by' })).not.toBeInTheDocument()
  })

  it("shows core's wait when Hugging Face is rate limited", async () => {
    const { coreHttp, dialog } = await openDialog(catalog(qwen))
    coreHttp.answer(
      '/api/hf/search',
      { error: 'hf_rate_limited', message: 'Hugging Face is busy. Try again in 12 seconds.' },
      { status: 429 }
    )

    fireEvent.submit(await search(dialog, 'qwen'))

    expect(await within(dialog).findByRole('alert')).toHaveTextContent(
      'Hugging Face is busy. Try again in 12 seconds.'
    )
  })
})
