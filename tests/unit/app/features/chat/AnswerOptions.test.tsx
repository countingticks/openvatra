import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { coreApi } from '@app/core/coreApi'
import type { ChatOptions, PromptItem, Thinking } from '@app/core/generated'
import type { ModelInfo } from '@app/core/types'
import { ChatScreen } from '@app/features/chat'
import { AnswerOptions } from '@app/features/chat/AnswerOptions'
import { CustomStyleDialog } from '@app/features/chat/CustomStyleDialog'
import { useChatOptions } from '@app/features/chat/useChatOptions'
import { WebSearchItem } from '@app/features/chat/WebSearchItem'
import { ModelButton } from '@app/features/models'
import { SettingsDialog } from '@app/features/settings'
import { navigated } from '@app/store/uiSlice'
import { DropdownMenu, DropdownMenuContent } from '@app/ui/dropdown-menu'
import { coreWrites } from '../../../fakeCoreHttp'
import { renderWithStore } from '../../../renderWithStore'

const model = (id: string, thinking?: Thinking): ModelInfo => ({
  id,
  state: 'stopped',
  busy: false,
  sizeBytes: 1024 ** 3,
  kind: 'chat',
  context: null,
  maxContext: null,
  moe: false,
  name: id,
  quant: null,
  tags: [],
  memory: null,
  thinking
})

const defaults: ChatOptions = { thinking: true, effort: 'medium', preset: 'default', instructions: '' }

interface Setup {
  thinking?: Thinking
  options?: ChatOptions
  chatId?: string | undefined
  model?: string | null
  storage?: Record<string, string>
  onCustom?: () => void
  onPersonas?: (create: boolean) => void
}

function Harness({
  chatId,
  model,
  onCustom = () => {},
  onPersonas = () => {}
}: {
  chatId: string | undefined
  model: string
  onCustom?: () => void
  onPersonas?: (create: boolean) => void
}): React.JSX.Element {
  return (
    <ModelButton
      model={model}
      onPick={async () => {}}
      options={<AnswerOptions chatId={chatId} model={model} onCustom={onCustom} onPersonas={onPersonas} />}
    />
  )
}

function show(setup: Setup = {}): ReturnType<typeof renderWithStore> {
  const chatId = 'chatId' in setup ? setup.chatId : 'c1'
  const rendered = renderWithStore(
    <Harness
      chatId={chatId}
      model={setup.model ?? 'm'}
      onCustom={setup.onCustom}
      onPersonas={setup.onPersonas}
    />,
    {},
    { models: [model('m', setup.thinking)], storage: setup.storage }
  )
  rendered.coreHttp.answer('/api/chats/c1', {
    seq: 0,
    chat: {
      id: 'c1',
      title: 'Hello',
      titleSource: 'auto',
      model: 'm',
      updatedAt: 0,
      ...(setup.options ? { options: setup.options } : {})
    }
  })
  rendered.coreHttp.respond('PATCH', '/api/chats/c1', () => ({ status: 200, body: { seq: 1, chat: {} } }))
  return rendered
}

const patches = (http: ReturnType<typeof renderWithStore>['coreHttp']): unknown[] =>
  coreWrites(http)
    .filter((write) => write.method === 'PATCH')
    .map((write) => write.body)

async function open(): Promise<HTMLElement> {
  fireEvent.click(await screen.findByRole('button', { name: /^Model:/ }))
  return screen.findByRole('dialog', { name: 'Models service' })
}

/** Opens a submenu row and picks one of its radio items. */
async function pick(dialog: HTMLElement, row: string, item: RegExp | string): Promise<void> {
  fireEvent.click(await within(dialog).findByRole('button', { name: row }))
  fireEvent.click(await screen.findByRole('menuitemradio', { name: item }))
}

const lmh = ['low', 'medium', 'high']

describe('AnswerOptions', () => {
  it('turns Thinking off for a toggle model with the full set', async () => {
    const { coreHttp } = show({ thinking: { mode: 'toggle', efforts: [] }, options: defaults })
    const dialog = await open()

    const toggle = await within(dialog).findByRole('switch', { name: 'Thinking' })
    await waitFor(() => expect(toggle).toBeChecked())
    fireEvent.click(toggle)

    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options: { ...defaults, thinking: false } }]))
  })

  it('shows an always-thinking model as Always, without a switch', async () => {
    show({ thinking: { mode: 'always', efforts: [] } })
    const dialog = await open()

    expect(await within(dialog).findByText('Always')).toBeInTheDocument()
    expect(within(dialog).queryByRole('switch')).not.toBeInTheDocument()
  })

  it.each([
    ['a model without thinking', { thinking: { mode: 'none', efforts: [] } as Thinking }],
    ['an unknown model', { model: 'gone' }]
  ])('shows no Thinking row and no Effort for %s', async (_name, setup: Setup) => {
    show(setup)
    const dialog = await open()

    expect(await within(dialog).findByRole('button', { name: 'Style: Default' })).toBeInTheDocument()
    expect(within(dialog).queryByText('Thinking')).not.toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: /^Effort/ })).not.toBeInTheDocument()
  })

  it('has no instructions field', async () => {
    show({ options: defaults })
    const dialog = await open()

    await within(dialog).findByRole('button', { name: 'Style: Default' })
    expect(within(dialog).queryByText('Instructions for this chat')).not.toBeInTheDocument()
    expect(within(dialog).queryByRole('textbox')).not.toBeInTheDocument()
  })

  it('shows Effort for a model that has it and patches a pick, keeping the instructions', async () => {
    const options = { ...defaults, instructions: 'Be brief' }
    const { coreHttp } = show({ thinking: { mode: 'toggle', efforts: lmh }, options })
    const dialog = await open()

    expect(await within(dialog).findByRole('button', { name: 'Effort: Medium' })).toBeInTheDocument()
    await pick(dialog, 'Effort: Medium', 'High')

    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options: { ...options, effort: 'high' } }]))
  })

  it('shows the picked effort on its row', async () => {
    show({ thinking: { mode: 'toggle', efforts: lmh }, options: { ...defaults, effort: 'high' } })
    const dialog = await open()

    expect(await within(dialog).findByRole('button', { name: 'Effort: High' })).toHaveTextContent('High')
  })

  it("lists only the model's levels and shows the one it answers with", async () => {
    const { coreHttp } = show({
      thinking: { mode: 'always', efforts: ['low', 'medium', 'xhigh'] },
      options: { ...defaults, effort: 'high' }
    })
    const dialog = await open()

    fireEvent.click(await within(dialog).findByRole('button', { name: 'Effort: Extra high' }))
    const levels = await screen.findAllByRole('menuitemradio')
    expect(levels.map((level) => level.textContent)).toEqual(['Low', 'Medium', 'Extra high'])
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Medium' }))

    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options: { ...defaults, effort: 'medium' } }]))
  })

  it('hides Effort while Thinking is off', async () => {
    show({
      thinking: { mode: 'toggle', efforts: lmh },
      options: { ...defaults, thinking: false }
    })
    const dialog = await open()

    await waitFor(() => expect(within(dialog).getByRole('switch', { name: 'Thinking' })).not.toBeChecked())
    expect(within(dialog).queryByRole('button', { name: /^Effort/ })).not.toBeInTheDocument()
  })

  it('patches the Style', async () => {
    const { coreHttp } = show({ options: defaults })
    const dialog = await open()
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Style: Default' }))
    fireEvent.click(screen.getByRole('menuitemradio', { name: /Creative/ }))

    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options: { ...defaults, preset: 'creative' } }]))
  })

  it('shows a message when core refuses the change', async () => {
    const { coreHttp } = show({ options: defaults })
    coreHttp.respond('PATCH', '/api/chats/c1', () => ({
      status: 400,
      body: { error: 'invalid_options', message: 'no' }
    }))
    const dialog = await open()

    await pick(dialog, 'Style: Default', /Precise/)

    expect(await within(dialog).findByRole('alert')).toHaveTextContent("Couldn't save. Try again.")
  })

  it.each([
    ['default', 'Style: Default'],
    ['custom', 'Style: Custom']
  ] as const)('calls onCustom from Custom and patches nothing when the preset is %s', async (preset, row) => {
    const onCustom = vi.fn()
    const { coreHttp } = show({ options: { ...defaults, preset }, onCustom })
    const dialog = await open()

    await pick(dialog, row, /Custom/)

    expect(onCustom).toHaveBeenCalledTimes(1)
    expect(patches(coreHttp)).toEqual([])
    await waitFor(() => expect(screen.queryByRole('menuitemradio', { name: /Custom/ })).toBeNull())
  })

  it('picking Precise on a custom chat keeps the sampling', async () => {
    const sampling = { temperature: 0.4 }
    const { coreHttp } = show({ options: { ...defaults, preset: 'custom', sampling } })
    const dialog = await open()

    await pick(dialog, 'Style: Custom', /Precise/)

    await waitFor(() =>
      expect(patches(coreHttp)).toEqual([{ options: { ...defaults, preset: 'precise', sampling } }])
    )
  })

  it('keeps a new chat’s change in storage and sends no request', async () => {
    const { coreHttp, platform } = show({ chatId: undefined })
    const dialog = await open()

    await pick(dialog, 'Style: Default', /Precise/)

    await waitFor(() =>
      expect(JSON.parse(platform.storage.values.get('chat.options:new') ?? 'null')).toEqual({
        ...defaults,
        preset: 'precise',
        search: true
      })
    )
    expect(coreWrites(coreHttp)).toEqual([])
  })
})

function PresetReader(): React.JSX.Element {
  return <p>Preset: {useChatOptions(undefined, 'm').options.preset}</p>
}

describe('useChatOptions on a new chat', () => {
  it('shows a change made through one component in another', async () => {
    renderWithStore(
      <>
        <PresetReader />
        <Harness chatId={undefined} model="m" />
      </>,
      {},
      { models: [model('m')] }
    )
    expect(await screen.findByText('Preset: default')).toBeInTheDocument()

    const dialog = await open()
    await pick(dialog, 'Style: Default', /Precise/)

    expect(await screen.findByText('Preset: precise')).toBeInTheDocument()
  })
})

describe('AnswerOptions persona', () => {
  const file = (name: string, overrides: Partial<PromptItem> = {}): PromptItem => ({
    name,
    body: `The ${name} text`,
    description: '',
    persona: true,
    updatedAt: 0,
    ...overrides
  })
  const files = [
    file('tutor'),
    file('summary', { persona: false }),
    file('broken', { body: '', problem: { message: 'No text', line: 0 } }),
    file('critic')
  ]
  type Http = ReturnType<typeof renderWithStore>['coreHttp']
  const listing = (http: Http, prompts: PromptItem[]): void => http.answer('/api/prompts', { prompts })
  const listReads = (http: Http): number =>
    http.requests.filter(({ url }) => url.endsWith('/api/prompts')).length
  const radios = (): (string | null)[] =>
    screen.queryAllByRole('menuitemradio').map((item) => item.textContent)
  const checked = (): (string | null)[] =>
    screen.queryAllByRole('menuitemradio', { checked: true }).map((item) => item.textContent)

  function showPersonas(setup: Setup = {}, prompts: PromptItem[] = files): ReturnType<typeof show> {
    const rendered = show(setup)
    listing(rendered.coreHttp, prompts)
    return rendered
  }

  /** Opens the Persona submenu from its row. */
  async function submenu(dialog: HTMLElement, value = 'None'): Promise<HTMLElement> {
    const trigger = await within(dialog).findByRole('button', { name: `Persona: ${value}` })
    fireEvent.click(trigger)
    await screen.findByRole('menu')
    return trigger
  }

  it.each([
    ['a model without thinking', { thinking: { mode: 'none', efforts: [] } as Thinking }],
    ['a thinking model with efforts', { thinking: { mode: 'toggle', efforts: lmh } as Thinking }],
    ['an unknown model', { model: 'gone' }]
  ])('is the last row, after Style, for %s', async (_name, setup: Setup) => {
    showPersonas(setup)
    const dialog = await open()

    await within(dialog).findByRole('button', { name: 'Persona: None' })
    const names = within(dialog)
      .getAllByRole('button')
      .map((button) => button.getAttribute('aria-label') ?? '')
    expect(names.slice(-2)).toEqual(['Style: Default', 'Persona: None'])
  })

  it('names the chosen persona on its row', async () => {
    showPersonas({ options: { ...defaults, persona: 'tutor' } })
    const dialog = await open()

    const trigger = await within(dialog).findByRole('button', { name: 'Persona: tutor' })
    expect(trigger).toHaveTextContent('tutor')
  })

  it("lists None, the personas in core's order and Manage personas…", async () => {
    showPersonas({ options: defaults })
    const dialog = await open()
    await submenu(dialog)

    await waitFor(() => expect(radios()).toEqual(['None', 'tutor', 'critic']))
    expect(checked()).toEqual(['None'])
    expect(screen.getAllByRole('menuitem').map((item) => item.textContent)).toEqual(['Manage personas…'])
    expect(within(screen.getByRole('menu')).getByRole('separator')).toBeInTheDocument()
  })

  it('offers New persona… once the list is known to have none', async () => {
    showPersonas({}, [file('summary', { persona: false })])
    const dialog = await open()
    await submenu(dialog)

    expect(await screen.findByRole('menuitem', { name: 'New persona…' })).toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: 'Manage personas…' })).not.toBeInTheDocument()
    expect(radios()).toEqual(['None'])
  })

  it("offers None and Manage personas… while the list can't be loaded", async () => {
    const { coreHttp } = show()
    coreHttp.answer('/api/prompts', { error: 'internal', message: 'disk' }, { status: 500 })
    const dialog = await open()
    await waitFor(() => expect(listReads(coreHttp)).toBeGreaterThan(0))
    await submenu(dialog)

    expect(radios()).toEqual(['None'])
    expect(screen.getByRole('menuitem', { name: 'Manage personas…' })).toBeInTheDocument()
  })

  it('reads the list again each time the menu opens', async () => {
    const { coreHttp } = showPersonas()
    await open()
    await waitFor(() => expect(listReads(coreHttp)).toBe(1))

    fireEvent.click(screen.getByRole('button', { name: /^Model:/ }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    listing(coreHttp, [file('editor')])
    const dialog = await open()

    await waitFor(() => expect(listReads(coreHttp)).toBe(2))
    await submenu(dialog)
    await waitFor(() => expect(radios()).toEqual(['None', 'editor']))
  })

  it('changes the rows in place when the list changes meanwhile', async () => {
    const { coreHttp, store } = showPersonas()
    const dialog = await open()
    await submenu(dialog)
    await waitFor(() => expect(radios()).toEqual(['None', 'tutor', 'critic']))
    const shown = screen.getByRole('menu')

    listing(coreHttp, [file('editor'), file('tutor')])
    act(() => {
      store.dispatch(coreApi.util.invalidateTags(['prompts']))
    })

    await waitFor(() => expect(radios()).toEqual(['None', 'editor', 'tutor']))
    expect(screen.getByRole('menu')).toBe(shown)
  })

  it.each([
    ['a persona', defaults, 'None', 'critic', { ...defaults, persona: 'critic' }],
    ['None', { ...defaults, persona: 'tutor' }, 'tutor', 'None', defaults]
  ])('sends the full set for %s and keeps the menu open', async (_name, options, row, item, sent) => {
    const { coreHttp } = showPersonas({ options })
    const dialog = await open()
    await submenu(dialog, row)

    fireEvent.click(await screen.findByRole('menuitemradio', { name: item }))

    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options: sent }]))
    expect(screen.getByRole('menu')).toBeInTheDocument()
    expect(dialog).toBeInTheDocument()
  })

  it('says so when core refuses the choice', async () => {
    const { coreHttp } = showPersonas({ options: defaults })
    coreHttp.respond('PATCH', '/api/chats/c1', () => ({
      status: 400,
      body: { error: 'invalid_options', message: 'no' }
    }))
    const dialog = await open()
    await submenu(dialog)

    fireEvent.click(await screen.findByRole('menuitemradio', { name: 'tutor' }))

    expect(await within(dialog).findByRole('alert')).toHaveTextContent("Couldn't save. Try again.")
  })

  it('keeps a missing persona’s name on the row with nothing checked, until None takes it away', async () => {
    const options = { ...defaults, persona: 'broken' }
    const { coreHttp } = showPersonas({ options })
    const dialog = await open()
    await submenu(dialog, 'broken')

    await waitFor(() => expect(radios()).toEqual(['None', 'tutor', 'critic']))
    expect(checked()).toEqual([])
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'None' }))

    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options: defaults }]))
  })

  it.each([
    ['Manage personas…', files, false],
    ['New persona…', [], true]
  ])('calls onPersonas from %s', async (item, prompts, create) => {
    const onPersonas = vi.fn()
    const { coreHttp } = showPersonas({ onPersonas }, prompts)
    const dialog = await open()
    await submenu(dialog)

    fireEvent.click(await screen.findByRole('menuitem', { name: item }))

    expect(onPersonas).toHaveBeenCalledExactlyOnceWith(create)
    expect(patches(coreHttp)).toEqual([])
  })

  it('opens from the keyboard, and Escape closes only the submenu', async () => {
    showPersonas()
    const dialog = await open()
    const trigger = await within(dialog).findByRole('button', { name: 'Persona: None' })
    trigger.focus()
    // Enter on a button is a click without a pointer.
    fireEvent.click(trigger, { detail: 0 })
    const menu = await screen.findByRole('menu')
    await waitFor(() => expect(menu).toContainElement(document.activeElement as HTMLElement))

    fireEvent.keyDown(document.activeElement as Element, { key: 'Escape' })

    await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument())
    expect(screen.getByRole('dialog', { name: 'Models service' })).toBeInTheDocument()
    await waitFor(() => expect(trigger).toHaveFocus())
  })

  it.each([
    ['Thinking', { thinking: { mode: 'toggle', efforts: [] } as Thinking }],
    ['Effort', { thinking: { mode: 'always', efforts: lmh } as Thinking }],
    ['Style', {}]
  ])('is kept when %s changes', async (control, setup: Setup) => {
    const { coreHttp } = showPersonas({ ...setup, options: { ...defaults, persona: 'tutor' } })
    const dialog = await open()
    await within(dialog).findByRole('button', { name: 'Persona: tutor' })

    if (control === 'Thinking') fireEvent.click(await within(dialog).findByRole('switch'))
    else if (control === 'Effort') await pick(dialog, 'Effort: Medium', 'High')
    else await pick(dialog, 'Style: Default', /Precise/)

    await waitFor(() => expect(patches(coreHttp)).toMatchObject([{ options: { persona: 'tutor' } }]))
  })

  it.each(['Web search', 'Custom style'])('is kept when %s changes', async (control) => {
    const options = { ...defaults, persona: 'tutor' }
    const { coreHttp } = renderWithStore(
      control === 'Custom style' ? (
        <CustomStyleDialog chatId="c1" model="m" open onOpenChange={() => {}} />
      ) : (
        <DropdownMenu open>
          <DropdownMenuContent>
            <WebSearchItem chatId="c1" model="m" />
          </DropdownMenuContent>
        </DropdownMenu>
      ),
      {},
      { models: [{ ...model('m'), tags: ['tools'] }] }
    )
    coreHttp.answer('/api/chats/c1', {
      seq: 0,
      chat: { id: 'c1', title: 'Hello', titleSource: 'auto', model: 'm', updatedAt: 0, options }
    })
    coreHttp.answer('/api/search', { ready: true, provider: 'duckduckgo' })
    coreHttp.respond('PATCH', '/api/chats/c1', () => ({ status: 200, body: { seq: 1, chat: {} } }))

    if (control === 'Custom style') {
      await screen.findByRole('slider', { name: 'Temperature' })
      // The chat has been read once the save is on.
      await waitFor(() => expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled())
      fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    } else {
      const item = await screen.findByRole('menuitemcheckbox', { name: 'Web search' })
      await waitFor(() => expect(item).not.toHaveAttribute('aria-disabled', 'true'))
      fireEvent.click(item)
    }

    await waitFor(() => expect(patches(coreHttp)).toMatchObject([{ options: { persona: 'tutor' } }]))
  })
})

describe('a persona on the chat screen', () => {
  const prompts = [{ name: 'tutor', body: 'Teach', description: '', persona: true, updatedAt: 0 }]
  const other = model('n')

  function screenWith(list: PromptItem[] = prompts): ReturnType<typeof renderWithStore> {
    const rendered = renderWithStore(
      <>
        <ChatScreen showWelcome={false} />
        <SettingsDialog />
      </>,
      {},
      { models: [model('m'), other] }
    )
    rendered.coreHttp.answer('/api/prompts', { prompts: list })
    rendered.coreHttp.respond('POST', '/api/runs', () => ({
      status: 202,
      body: { runId: 'r1', time: 0, chatId: 'c1', seq: 1 }
    }))
    return rendered
  }

  async function choose(): Promise<HTMLElement> {
    const dialog = await open()
    await pick(dialog, 'Persona: None', 'tutor')
    await within(dialog).findByRole('button', { name: 'Persona: tutor' })
    return dialog
  }

  it('a new chat keeps the choice, sends it with its first message, and the next one has none', async () => {
    const { coreHttp, platform, store } = screenWith()
    await choose()
    expect(JSON.parse(platform.storage.values.get('chat.options:new') ?? 'null')).toMatchObject({
      persona: 'tutor'
    })

    const box = screen.getByRole('textbox', { name: 'Message', hidden: true })
    fireEvent.change(box, { target: { value: 'hi' } })
    fireEvent.keyDown(box, { key: 'Enter' })

    await waitFor(() =>
      expect(coreWrites(coreHttp)).toMatchObject([
        { path: '/api/runs', body: { text: 'hi', options: { persona: 'tutor' } } }
      ])
    )
    await waitFor(() => expect(platform.storage.values.has('chat.options:new')).toBe(false))
    act(() => {
      store.dispatch(navigated({ tab: 'chat' }))
    })
    const dialog = screen.queryByRole('dialog', { name: 'Models service' }) ?? (await open())
    expect(await within(dialog).findByRole('button', { name: 'Persona: None' })).toBeInTheDocument()
  })

  it('another model keeps the choice', async () => {
    const { platform } = screenWith()
    const dialog = await choose()

    fireEvent.click(within(dialog).getByRole('option', { name: /^n/ }))

    await waitFor(() =>
      expect(screen.getByRole('button', { name: /^Model: n,/, hidden: true })).toBeInTheDocument()
    )
    expect(JSON.parse(platform.storage.values.get('chat.options:new') ?? 'null')).toMatchObject({
      persona: 'tutor'
    })
    expect(within(dialog).getByRole('button', { name: 'Persona: tutor' })).toBeInTheDocument()
  })

  it.each([
    ['Manage personas…', prompts, 'button', 'New persona'],
    ['New persona…', [], 'heading', 'New persona']
  ])('%s closes the menu and opens Settings', async (item, list, role, name) => {
    screenWith(list)
    const dialog = await open()
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Persona: None' }))

    fireEvent.click(await screen.findByRole('menuitem', { name: item }))

    const settings = await screen.findByRole('dialog', { name: 'Settings' })
    expect(await within(settings).findByRole(role, { name })).toBeInTheDocument()
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: 'Models service' })).not.toBeInTheDocument()
    )
  })
})
