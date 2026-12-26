import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { ChatItem, DataBody, Event } from '@app/core/generated'
import type { ModelInfo } from '@app/core/types'
import { SettingsDialog } from '@app/features/settings'
import { Shell } from '@app/shell/Shell'
import { routePath } from '@app/store/route'
import { navigated, selectCanGoBack, selectRoute, settingsOpened } from '@app/store/uiSlice'
import { coreWrites } from '../../../fakeCoreHttp'
import { exampleConnection, renderWithStore } from '../../../renderWithStore'

type Rendered = ReturnType<typeof renderWithStore>
type Job = NonNullable<DataBody['job']>

const gb = 1024 ** 3
const at = (year: number, month: number, date: number): number => new Date(year, month, date, 12).getTime()
const staged = {
  createdAt: at(2026, 11, 24),
  chats: 812,
  projects: 6,
  files: 143,
  prompts: 9,
  bytes: 1
}
const previous = { restoredAt: at(2026, 11, 26), until: at(2027, 0, 2) }
const job = (kind: Job['kind'], state: Job['state'], more: Partial<Job> = {}): Job => ({
  kind,
  state,
  done: 0,
  total: 0,
  ...more
})
const counts = (imported: number, existing = 0, unreadable = 0): Job['import'] => ({
  imported,
  existing,
  unreadable,
  empty: 0
})

const hints = {
  backup:
    "Chats, projects, files, prompts and the chat and model settings in one file, without models and keys. The file isn't encrypted.",
  restore: 'Replaces everything here with a backup',
  import: 'From a ChatGPT or Claude export, without pictures'
}

const group = (): HTMLElement => screen.getByRole('region', { name: 'Data' })
const button = (name: string): HTMLElement => within(group()).getByRole('button', { name })
const buttonNames = (): string[] =>
  within(group())
    .getAllByRole('button')
    .map((element) => element.textContent ?? '')

/** What core answers GET /api/data from now on, and tells the window with data.changed. */
async function emit(rendered: Rendered, body: DataBody): Promise<void> {
  await waitFor(() => expect(rendered.coreHttp.openStreams()).toBeGreaterThan(0))
  rendered.coreHttp.answer('/api/data', body)
  act(() => {
    rendered.coreHttp.push({ data: { type: 'data.changed', v: 1, stream: 'system', time: 0, data: body } })
  })
}

/** Settings open on General, with core's data job as `body`. */
async function show(body: DataBody = {}): Promise<Rendered> {
  const rendered = renderWithStore(<SettingsDialog />)
  rendered.coreHttp.answer('/api/data', body)
  rendered.coreHttp.respond('DELETE', '/api/data/staged', () => ({ status: 204 }))
  rendered.coreHttp.respond('DELETE', '/api/data/job', () => ({ status: 204 }))
  act(() => {
    rendered.store.dispatch(settingsOpened(undefined))
  })
  await screen.findByRole('region', { name: 'Data' })
  return rendered
}

const writes = (rendered: Rendered): string[] =>
  coreWrites(rendered.coreHttp).map((write) => `${write.method} ${write.path}`)

describe('Data settings', () => {
  it('has the three rows with their hints and buttons, after Files', async () => {
    await show()

    await waitFor(() => expect(button('Back up…')).toBeEnabled())
    expect(within(group()).getByText(hints.backup)).toBeInTheDocument()
    expect(within(group()).getByText(hints.restore)).toBeInTheDocument()
    expect(within(group()).getByText(hints.import)).toBeInTheDocument()
    expect(buttonNames()).toEqual(['Back up…', 'Restore…', 'Import…'])
    expect(screen.getByRole('region', { name: 'Files' }).compareDocumentPosition(group())).toBe(
      Node.DOCUMENT_POSITION_FOLLOWING
    )
  })

  it.each<[string, DataBody, string, string[]]>([
    [
      'backing up',
      { job: job('backup', 'running', { done: 1.2 * gb, total: 3.4 * gb }) },
      'Backing up… 1.2 of 3.4 GB',
      ['Cancel', 'Restore…', 'Import…']
    ],
    [
      'checking a backup',
      { job: job('restore', 'running', { done: 1.2 * gb, total: 3.4 * gb }) },
      'Checking the backup… 1.2 of 3.4 GB',
      ['Back up…', 'Cancel', 'Import…']
    ],
    [
      'importing',
      { job: job('import', 'running', { done: 40, total: 100 }) },
      'Importing… 40%',
      ['Back up…', 'Restore…', 'Cancel']
    ]
  ])('shows %s with its progress and Cancel, the other buttons off', async (_, body, text, names) => {
    await show(body)

    expect(await within(group()).findByText(text)).toBeInTheDocument()
    expect(buttonNames()).toEqual(names)
    const percent = Math.floor((body.job!.done / body.job!.total) * 100)
    expect(within(group()).getByRole('progressbar')).toHaveAttribute('aria-valuenow', String(percent))
    expect(button('Cancel')).toBeEnabled()
    for (const name of names.filter((n) => n !== 'Cancel')) expect(button(name)).toBeDisabled()
  })

  it.each<[string, DataBody, 'status' | 'alert', string]>([
    ['a saved backup', { job: job('backup', 'done') }, 'status', 'Backup saved.'],
    ['a cancelled backup', { job: job('backup', 'cancelled') }, 'status', 'Cancelled.'],
    ['a cancelled check', { job: job('restore', 'cancelled') }, 'status', 'Cancelled. Nothing was changed.'],
    [
      'a restore',
      { previous, lastRestore: 'done' },
      'status',
      'Restored from a backup. What it replaced is kept until 2 January.'
    ],
    [
      'a restore that failed at the start',
      { lastRestore: 'failed' },
      'alert',
      "The backup couldn't be put in place. Nothing was changed."
    ],
    [
      'an import',
      { job: job('import', 'done', { import: counts(812, 14, 3) }) },
      'status',
      "812 chats imported. 14 were here already. 3 couldn't be read."
    ],
    [
      'an import with nothing new',
      { job: job('import', 'done', { import: counts(0, 812) }) },
      'status',
      'No new chats: 812 were here already.'
    ],
    [
      'an import that found nothing',
      { job: job('import', 'done', { import: counts(0) }) },
      'status',
      'No chats found in this file.'
    ],
    [
      'a cancelled import',
      { job: job('import', 'cancelled', { import: counts(214) }) },
      'status',
      'Cancelled. 214 chats were imported before that.'
    ],
    [
      'a job that failed',
      {
        job: job('backup', 'failed', {
          error: { code: 'not_enough_space', message: 'Not enough space there.' }
        })
      },
      'alert',
      'Not enough space there.'
    ]
  ])('says the end of %s', async (_, body, role, text) => {
    await show(body)

    expect(await within(group()).findByText(text)).toHaveAttribute('role', role)
    expect(within(group()).getAllByRole(role)).toHaveLength(1)
    expect(within(group()).queryByRole('progressbar')).toBeNull()
    expect(button('Back up…')).toBeEnabled()
    expect(button('Restore…')).toBeEnabled()
    expect(button('Import…')).toBeEnabled()
  })

  it('offers Undo beside Restore while the replaced data is kept', async () => {
    await show({ previous })

    await waitFor(() => expect(buttonNames()).toEqual(['Back up…', 'Undo', 'Restore…', 'Import…']))
  })

  it.each([
    ['Back up…', 'backup'],
    ['Restore…', 'chooseRestore'],
    ['Import…', 'importChats']
  ] as const)('asks the host on %s', async (name, call) => {
    const rendered = await show()
    await waitFor(() => expect(button(name)).toBeEnabled())

    fireEvent.click(button(name))

    expect(rendered.platform.platform.data![call]).toHaveBeenCalledOnce()
  })

  it("says the host's sentence in the row that asked, and forgets it at the next press", async () => {
    const rendered = await show()
    await waitFor(() => expect(button('Back up…')).toBeEnabled())
    rendered.platform.data.backup.mockRejectedValueOnce(
      new Error("Error invoking remote method 'data:backup': Error: Another data job is running.")
    )

    fireEvent.click(button('Back up…'))

    expect(await within(group()).findByRole('alert')).toHaveTextContent('Another data job is running.')
    expect(within(group()).queryByText(/remote method/)).toBeNull()
    fireEvent.click(button('Back up…'))
    await waitFor(() => expect(within(group()).queryByRole('alert')).toBeNull())
  })

  it('cancels the running job, with the focus on the same button throughout', async () => {
    const rendered = await show()
    await waitFor(() => expect(button('Back up…')).toBeEnabled())
    const first = button('Back up…')
    first.focus()

    await emit(rendered, { job: job('backup', 'running') })
    await waitFor(() => expect(first).toHaveTextContent('Cancel'))
    expect(first).toHaveFocus()
    fireEvent.click(first)

    await waitFor(() => expect(writes(rendered)).toContain('DELETE /api/data/job'))
    await emit(rendered, { job: job('backup', 'cancelled') })
    await waitFor(() => expect(first).toHaveTextContent('Back up…'))
    expect(first).toHaveFocus()
  })

  it('is right after Settings was closed and opened again', async () => {
    const rendered = await show()
    await waitFor(() => expect(button('Back up…')).toBeEnabled())
    act(() => {
      rendered.store.dispatch({ type: 'ui/settingsClosed' })
    })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    await emit(rendered, { job: job('backup', 'done') })
    act(() => {
      rendered.store.dispatch(settingsOpened(undefined))
    })

    expect(await screen.findByText('Backup saved.')).toBeInTheDocument()
  })

  it('is not there on a host without backup', async () => {
    const rendered = renderWithStore(<SettingsDialog />, {}, { omit: ['data'] })
    act(() => {
      rendered.store.dispatch(settingsOpened(undefined))
    })

    await screen.findByRole('region', { name: 'Files' })
    expect(screen.queryByRole('region', { name: 'Data' })).toBeNull()
  })

  it('is switched off when core has no database it can write', async () => {
    const rendered = renderWithStore(<SettingsDialog />)
    rendered.coreHttp.answer('/api/data', {})
    rendered.coreHttp.answer(
      '/api/chats',
      { error: 'chat_unavailable', message: 'chat storage is not available' },
      { status: 503 }
    )
    act(() => {
      rendered.store.dispatch(settingsOpened(undefined))
    })

    await waitFor(() => expect(within(group()).getAllByText("Chat storage isn't available.")).toHaveLength(3))
    for (const name of ['Back up…', 'Restore…', 'Import…']) expect(button(name)).toBeDisabled()
  })
})

describe('the restore dialog', () => {
  const restoreDialog = (): HTMLElement => screen.getByRole('dialog', { name: 'Restore this backup?' })
  const gone = async (name: string): Promise<void> =>
    waitFor(() => expect(screen.queryByRole('dialog', { name })).toBeNull())

  it('asks with what the backup holds, with the focus on Cancel', async () => {
    await show({ staged })

    const dialog = await screen.findByRole('dialog', { name: 'Restore this backup?' })
    expect(
      within(dialog).getByText('From 24 December 2026: 812 chats, 6 projects, 143 files, 9 prompts.')
    ).toBeInTheDocument()
    expect(
      within(dialog).getByText(
        'It replaces what is here now, which is kept for 7 days so that you can undo this. Models and keys stay as they are. An answer being written stops.'
      )
    ).toBeInTheDocument()
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Cancel' })).toHaveFocus())
  })

  it.each<[string, () => void]>([
    ['Cancel', () => fireEvent.click(within(restoreDialog()).getByRole('button', { name: 'Cancel' }))],
    ['Esc', () => fireEvent.keyDown(restoreDialog(), { key: 'Escape' })],
    [
      'a click outside',
      () => {
        fireEvent.pointerDown(document.body)
        fireEvent.mouseDown(document.body)
        fireEvent.pointerUp(document.body)
        fireEvent.mouseUp(document.body)
        fireEvent.click(document.body)
      }
    ]
  ])('drops the backup on %s', async (_, leave) => {
    const rendered = await show({ staged })
    await screen.findByRole('dialog', { name: 'Restore this backup?' })
    rendered.coreHttp.respond('DELETE', '/api/data/staged', () => {
      rendered.coreHttp.answer('/api/data', {})
      return { status: 204 }
    })

    leave()

    await gone('Restore this backup?')
    await waitFor(() => expect(writes(rendered)).toContain('DELETE /api/data/staged'))
    expect(rendered.platform.data.confirmRestore).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog', { name: 'Settings' })).toBeInTheDocument()
  })

  it('says Restoring… with both buttons off until core is back', async () => {
    const rendered = await show({ staged })
    await screen.findByRole('dialog', { name: 'Restore this backup?' })
    let back = (): void => {}
    rendered.platform.data.confirmRestore.mockReturnValue(new Promise<void>((done) => (back = done)))

    fireEvent.click(within(restoreDialog()).getByRole('button', { name: 'Restore' }))
    // Core's new start has no checked backup: the dialog stays all the same.
    await emit(rendered, {})

    const busy = within(restoreDialog()).getByRole('button', { name: 'Restoring…' })
    expect(busy).toBeDisabled()
    expect(within(restoreDialog()).getByRole('button', { name: 'Cancel' })).toBeDisabled()
    fireEvent.keyDown(restoreDialog(), { key: 'Escape' })
    expect(restoreDialog()).toBeInTheDocument()
    expect(writes(rendered)).not.toContain('DELETE /api/data/staged')

    await act(async () => back())
    await gone('Restore this backup?')
  })

  it("closes and says core's sentence when the restore is refused, dropping the backup", async () => {
    const rendered = await show({ staged })
    await screen.findByRole('dialog', { name: 'Restore this backup?' })
    rendered.coreHttp.respond('DELETE', '/api/data/staged', () => {
      rendered.coreHttp.answer('/api/data', {})
      return { status: 204 }
    })
    rendered.platform.data.confirmRestore.mockRejectedValue(new Error('There is no checked backup.'))

    fireEvent.click(within(restoreDialog()).getByRole('button', { name: 'Restore' }))

    await gone('Restore this backup?')
    expect(await within(group()).findByRole('alert')).toHaveTextContent('There is no checked backup.')
    expect(writes(rendered)).toContain('DELETE /api/data/staged')
  })

  it('opens when Settings › General is opened, if the check ended while it was closed', async () => {
    const rendered = renderWithStore(<SettingsDialog />)
    rendered.coreHttp.answer('/api/data', {})

    await emit(rendered, { staged })
    expect(screen.queryByRole('dialog')).toBeNull()
    act(() => {
      rendered.store.dispatch(settingsOpened({ section: 'chat' }))
    })
    expect(screen.queryByRole('dialog', { name: 'Restore this backup?' })).toBeNull()
    act(() => {
      rendered.store.dispatch(settingsOpened(undefined))
    })

    expect(await screen.findByRole('dialog', { name: 'Restore this backup?' })).toBeInTheDocument()
  })

  it('asks the same way before an undo, and goes back only on Undo', async () => {
    const rendered = await show({ previous })
    await waitFor(() => expect(button('Restore…')).toBeEnabled())
    const ask = async (): Promise<HTMLElement> => {
      fireEvent.click(button('Undo'))
      return screen.findByRole('dialog', { name: 'Undo the restore?' })
    }

    let dialog = await ask()
    expect(
      within(dialog).getByText(
        'The data from before 26 December comes back. What you have now is kept for 7 days.'
      )
    ).toBeInTheDocument()
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Cancel' })).toHaveFocus())
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await gone('Undo the restore?')
    expect(rendered.platform.data.undoRestore).not.toHaveBeenCalled()

    let back = (): void => {}
    rendered.platform.data.undoRestore.mockReturnValue(new Promise<void>((done) => (back = done)))
    dialog = await ask()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Undo' }))

    expect(within(dialog).getByRole('button', { name: 'Restoring…' })).toBeDisabled()
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeDisabled()
    await act(async () => back())
    await gone('Undo the restore?')
    expect(rendered.platform.data.undoRestore).toHaveBeenCalledOnce()
    expect(writes(rendered)).not.toContain('DELETE /api/data/staged')
  })
})

describe('after the data changed under the window', () => {
  const chat = (id: string, title: string): ChatItem => ({
    id,
    title,
    titleSource: 'auto',
    model: 'tiny',
    updatedAt: 0,
    activeRun: null
  })
  const tiny: ModelInfo = {
    id: 'tiny',
    state: 'stopped',
    busy: false,
    sizeBytes: gb,
    kind: 'chat',
    context: null,
    maxContext: null,
    moe: false,
    name: 'tiny',
    quant: null,
    tags: [],
    memory: null
  }
  const transcript = {
    seq: 1,
    items: [],
    runs: [],
    activeRun: null,
    context: { used: 0, size: 0, parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 } }
  }

  function serve(rendered: Rendered, chats: ChatItem[]): void {
    rendered.coreHttp.answer('/api/chats', { seq: 1, chats })
    for (const id of ['c1', 'c2']) {
      const found = chats.find((item) => item.id === id)
      const missing = { error: 'chat_not_found', message: 'no such chat' }
      rendered.coreHttp.answer(`/api/chats/${id}`, found ? { seq: 1, chat: found } : missing, {
        status: found ? 200 : 404
      })
      rendered.coreHttp.answer(`/api/chats/${id}/messages`, found ? transcript : missing, {
        status: found ? 200 : 404
      })
    }
  }

  async function open(): Promise<Rendered> {
    const rendered = renderWithStore(<Shell />, { lastRoute: 'chat/c1' }, { models: [tiny] })
    serve(rendered, [chat('c1', 'Trip to Cluj'), chat('c2', 'Old notes')])
    await screen.findByRole('heading', { level: 1, name: 'Trip to Cluj' })
    act(() => {
      rendered.store.dispatch(navigated({ tab: 'chat', chatId: 'c2' }))
      rendered.store.dispatch(navigated({ tab: 'chat', chatId: 'c1' }))
    })
    await screen.findByRole('heading', { level: 1, name: 'Trip to Cluj' })
    await waitFor(() => expect(rendered.coreHttp.openStreams()).toBeGreaterThan(0))
    return rendered
  }

  /** Core starts again with another log, as after a restore. */
  function restart(rendered: Rendered): void {
    rendered.coreHttp.hello = { log: 'log-2', head: 0, reset: true }
    rendered.core.emitState({ status: 'starting' })
    rendered.core.emitState({
      status: 'ready',
      port: 53121,
      version: '0.4.0',
      connection: { ...exampleConnection, token: 'b'.repeat(64) }
    })
  }

  const route = (rendered: Rendered): string => routePath(selectRoute(rendered.store.getState()))

  it('opens a new chat when the open one is not in the restored data, with no history', async () => {
    const rendered = await open()
    expect(selectCanGoBack(rendered.store.getState())).toBe(true)
    rendered.platform.storage.values.set('chat.draft:new', 'half a question')

    serve(rendered, [chat('c2', 'Old notes')])
    restart(rendered)

    await waitFor(() => expect(route(rendered)).toBe('chat'))
    expect(selectCanGoBack(rendered.store.getState())).toBe(false)
    expect(await screen.findByRole('textbox', { name: 'Message' })).toHaveValue('half a question')
    await waitFor(() => expect(screen.queryByRole('button', { name: /^Trip to Cluj/ })).toBeNull())
  })

  it('stays on the open chat when the restored data has it, with no history', async () => {
    const rendered = await open()

    serve(rendered, [chat('c1', 'Trip to Cluj')])
    restart(rendered)

    await waitFor(() => expect(selectCanGoBack(rendered.store.getState())).toBe(false))
    await waitFor(() => expect(screen.queryByRole('button', { name: /^Old notes/ })).toBeNull())
    expect(route(rendered)).toBe('chat/c1')
  })

  it('reads the chats and the projects again after an import', async () => {
    const rendered = await open()
    const asked = (path: string): number =>
      rendered.coreHttp.requests.filter((request) => new URL(request.url).pathname === path).length
    const before = { chats: asked('/api/chats'), projects: asked('/api/projects') }
    rendered.coreHttp.answer('/api/chats', {
      seq: 2,
      chats: [chat('c9', 'From elsewhere'), chat('c1', 'Trip to Cluj')]
    })

    const imported = { type: 'chats.imported', v: 1, stream: 'system', time: 0, seq: 2, data: { count: 1 } }
    act(() => rendered.coreHttp.push({ data: imported as Event }))

    expect(await screen.findByRole('button', { name: /^From elsewhere/ })).toBeInTheDocument()
    expect(asked('/api/chats')).toBe(before.chats + 1)
    await waitFor(() => expect(asked('/api/projects')).toBe(before.projects + 1))
  })
})
