import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { ChatOptions, Thinking } from '@app/core/generated'
import type { ModelInfo } from '@app/core/types'
import { AnswerOptions } from '@app/features/chat/AnswerOptions'
import { coreWrites } from '../../../fakeCoreHttp'
import { renderWithStore } from '../../../renderWithStore'
import { showHint } from '../../../showHint'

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
  answering?: boolean
  storage?: Record<string, string>
}

function show(setup: Setup = {}): ReturnType<typeof renderWithStore> {
  const chatId = 'chatId' in setup ? setup.chatId : 'c1'
  const rendered = renderWithStore(
    <AnswerOptions chatId={chatId} model={setup.model ?? 'm'} answering={setup.answering ?? false} />,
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
  fireEvent.click(await screen.findByRole('button', { name: /^Answer options/ }))
  return screen.findByRole('dialog', { name: 'Answer options' })
}

describe('AnswerOptions', () => {
  it('hints its button as Answer options', async () => {
    show()

    expect(await showHint(await screen.findByRole('button', { name: 'Answer options' }))).toHaveTextContent(
      'Answer options'
    )
  })

  it('turns Thinking off for a toggle model with the full set', async () => {
    const { coreHttp } = show({ thinking: { mode: 'toggle', effort: false }, options: defaults })
    const dialog = await open()

    const toggle = await within(dialog).findByRole('switch', { name: 'Thinking' })
    await waitFor(() => expect(toggle).toBeChecked())
    fireEvent.click(toggle)

    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options: { ...defaults, thinking: false } }]))
  })

  it('says an always-thinking model always thinks, without a switch', async () => {
    show({ thinking: { mode: 'always', effort: false } })
    const dialog = await open()

    expect(await within(dialog).findByText('This model always thinks first')).toBeInTheDocument()
    expect(within(dialog).queryByRole('switch')).not.toBeInTheDocument()
  })

  it.each([
    ['a model without thinking', { thinking: { mode: 'none', effort: false } as Thinking }],
    ['an unknown model', { model: 'gone' }]
  ])('shows no Thinking row and no Effort for %s', async (_name, setup: Setup) => {
    show(setup)
    const dialog = await open()

    expect(within(dialog).getByText('Response style')).toBeInTheDocument()
    expect(within(dialog).queryByText('Thinking')).not.toBeInTheDocument()
    expect(within(dialog).queryByText('Effort')).not.toBeInTheDocument()
  })

  it('shows Effort for a model that has it, hides it while Thinking is off, and patches a pick', async () => {
    const { coreHttp } = show({ thinking: { mode: 'toggle', effort: true }, options: defaults })
    const dialog = await open()

    expect(await within(dialog).findByRole('radio', { name: 'Medium' })).toBeChecked()
    fireEvent.click(within(dialog).getByRole('radio', { name: 'High' }))
    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options: { ...defaults, effort: 'high' } }]))
  })

  it('hides Effort while Thinking is off', async () => {
    show({
      thinking: { mode: 'toggle', effort: true },
      options: { ...defaults, thinking: false }
    })
    const dialog = await open()

    await waitFor(() => expect(within(dialog).getByRole('switch', { name: 'Thinking' })).not.toBeChecked())
    expect(within(dialog).queryByText('Effort')).not.toBeInTheDocument()
  })

  it('patches the Response style and shows its hint', async () => {
    const { coreHttp } = show({ options: defaults })
    const dialog = await open()
    expect(within(dialog).getByText("The model's own settings")).toBeInTheDocument()

    fireEvent.click(within(dialog).getByRole('radio', { name: 'Creative' }))

    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options: { ...defaults, preset: 'creative' } }]))
  })

  it('shows the Creative hint for a chat already set to it', async () => {
    show({ options: { ...defaults, preset: 'creative' } })
    const dialog = await open()

    expect(await within(dialog).findByText('Looser, more varied answers')).toBeInTheDocument()
  })

  it('marks the button as changed only when the options differ from the defaults', async () => {
    const first = show({ options: defaults })
    expect(await screen.findByRole('button', { name: 'Answer options' })).toBeInTheDocument()
    first.unmount()

    show({ options: { ...defaults, preset: 'precise' } })
    expect(await screen.findByRole('button', { name: 'Answer options (changed)' })).toBeInTheDocument()
  })

  it('says a change applies from the next message while an answer streams', async () => {
    show({ answering: true })
    const dialog = await open()

    expect(within(dialog).getByText('Applies from your next message')).toBeInTheDocument()
  })

  it('shows a message when core refuses the change', async () => {
    const { coreHttp } = show({ options: defaults })
    coreHttp.respond('PATCH', '/api/chats/c1', () => ({
      status: 400,
      body: { error: 'invalid_options', message: 'no' }
    }))
    const dialog = await open()

    fireEvent.click(within(dialog).getByRole('radio', { name: 'Precise' }))

    expect(await within(dialog).findByRole('alert')).toHaveTextContent("Couldn't save. Try again.")
  })

  it('keeps a new chat’s change in storage and sends no request', async () => {
    const { coreHttp, platform } = show({ chatId: undefined })
    const dialog = await open()

    fireEvent.click(within(dialog).getByRole('radio', { name: 'Precise' }))

    await waitFor(() =>
      expect(JSON.parse(platform.storage.values.get('chat.options:new') ?? 'null')).toEqual({
        ...defaults,
        preset: 'precise'
      })
    )
    expect(coreWrites(coreHttp)).toEqual([])
  })
})
