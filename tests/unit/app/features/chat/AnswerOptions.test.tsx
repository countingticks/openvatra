import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { ChatOptions, Thinking } from '@app/core/generated'
import type { ModelInfo } from '@app/core/types'
import { AnswerOptions } from '@app/features/chat/AnswerOptions'
import { ModelButton } from '@app/features/models'
import { coreWrites } from '../../../fakeCoreHttp'
import { renderWithStore } from '../../../renderWithStore'

const model = (id: string, thinking?: Thinking): ModelInfo => ({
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
}

function Harness({ chatId, model }: { chatId: string | undefined; model: string }): React.JSX.Element {
  return (
    <ModelButton
      model={model}
      onPick={async () => {}}
      options={<AnswerOptions chatId={chatId} model={model} />}
    />
  )
}

function show(setup: Setup = {}): ReturnType<typeof renderWithStore> {
  const chatId = 'chatId' in setup ? setup.chatId : 'c1'
  const rendered = renderWithStore(
    <Harness chatId={chatId} model={setup.model ?? 'm'} />,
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

  it('patches the Style, and each choice has its hint', async () => {
    const { coreHttp } = show({ options: defaults })
    const dialog = await open()
    fireEvent.click(await within(dialog).findByRole('button', { name: 'Style: Default' }))
    expect(await screen.findByText('Looser, more varied answers')).toBeInTheDocument()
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
