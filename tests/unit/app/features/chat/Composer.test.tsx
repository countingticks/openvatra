import { Blob as NodeBlob } from 'node:buffer'
import { createHash, webcrypto } from 'node:crypto'
import { createRef, useState } from 'react'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Provider } from 'react-redux'
import type { Attachment, PromptItem } from '@app/core/generated'
import type { ChipWarning } from '@app/ui/AttachmentChip'
import { PlatformProvider } from '@app/platform/PlatformProvider'
import { Composer, type ComposerHandle } from '@app/features/chat/Composer'
import type { SlashCommand } from '@app/features/chat/slashCommands'
import type { OptionalMember } from '../../../fakePlatform'
import { renderWithStore } from '../../../renderWithStore'
import { showHint } from '../../../showHint'
import { fakePdfjs } from '../../../fakePdfjs'
import { useNodeUploads } from '../../../nodeUploads'

const pdfjs = vi.hoisted(() => ({ current: null as unknown as ReturnType<typeof fakePdfjs> }))
vi.mock('pdfjs-dist', () => ({
  GlobalWorkerOptions: {},
  get PDFWorker() {
    return pdfjs.current.module.PDFWorker
  },
  getDocument: (params: unknown) => pdfjs.current.module.getDocument(params)
}))

const image = vi.hoisted(() => ({ prepare: vi.fn() }))
vi.mock(import('@app/features/chat/imageFile'), async (original) => ({
  ...(await original()),
  prepareImage: image.prepare
}))

type OnSend = React.ComponentProps<typeof Composer>['onSend']

function show(
  storage: Record<string, string> = {},
  onSend: OnSend = vi.fn().mockResolvedValue(undefined),
  imageWarning?: ChipWarning,
  omit?: readonly OptionalMember[]
): ReturnType<typeof renderWithStore> & {
  handle: React.RefObject<ComposerHandle | null>
} {
  const handle = createRef<ComposerHandle>()
  const rendered = renderWithStore(
    <Composer
      chatId="c1"
      answering={false}
      imageWarning={imageWarning}
      onSend={onSend}
      onStop={vi.fn()}
      footer={null}
      ref={handle}
    />,
    {},
    { storage, omit }
  )
  return { ...rendered, handle }
}

const box = (): HTMLTextAreaElement => screen.getByRole('textbox', { name: 'Message' })

describe('Composer yieldFocus', () => {
  const composer = (yieldFocus: boolean, other: boolean): React.ReactElement => (
    <>
      {other && <button ref={(button) => button?.focus()}>Elsewhere</button>}
      <Composer
        chatId="c1"
        answering={false}
        onSend={vi.fn().mockResolvedValue(undefined)}
        onStop={vi.fn()}
        footer={null}
        yieldFocus={yieldFocus}
      />
    </>
  )

  it('leaves the focus where it is', () => {
    renderWithStore(composer(true, true))

    expect(screen.getByRole('button', { name: 'Elsewhere' })).toHaveFocus()
  })

  it('takes the focus when nothing has it', () => {
    renderWithStore(composer(true, false))

    expect(box()).toHaveFocus()
  })

  it('takes the focus from another button without yieldFocus', () => {
    renderWithStore(composer(false, true))

    expect(box()).toHaveFocus()
  })
})

describe('Composer fill', () => {
  it('puts the text in an empty box, focused with the cursor at the end', () => {
    const { handle } = show()

    act(() => handle.current?.fill('c1', 'earlier'))

    expect(box()).toHaveValue('earlier')
    expect(box()).toHaveFocus()
    expect(box().selectionStart).toBe('earlier'.length)
    expect(box().selectionEnd).toBe('earlier'.length)
  })

  it('replaces a draft, discarding it', () => {
    const { handle, platform } = show({ 'chat.draft:c1': 'later' })

    act(() => handle.current?.fill('c1', 'earlier'))

    expect(box()).toHaveValue('earlier')
    expect(platform.storage.values.get('chat.draft:c1')).toBe('earlier')
  })

  it("for another chat changes only that chat's stored draft", () => {
    const { handle, platform } = show({ 'chat.draft:c2': 'y' })

    act(() => handle.current?.fill('c2', 'x'))

    expect(platform.storage.values.get('chat.draft:c2')).toBe('x')
    expect(box()).toHaveValue('')
  })
})

describe('Composer quote', () => {
  const cards = (): HTMLElement[] => screen.getAllByRole('group', { name: 'Quote' })
  const texts = (): (string | null)[] => cards().map((c) => c.querySelector('span')?.textContent ?? null)
  const stored = (storage: Map<string, string>, key: string): unknown => {
    const raw = storage.get(key)
    return raw === undefined ? undefined : JSON.parse(raw)
  }

  it('quote shows a card above the box and focuses it', () => {
    const { handle, platform } = show()

    act(() => handle.current?.quote('c1', { text: 'some words' }))

    expect(cards()[0]).toHaveTextContent('some words')
    expect(box()).toHaveFocus()
    expect(stored(platform.storage.values, 'chat.quotes:c1')).toEqual([{ text: 'some words' }])
  })

  it('a second quote is added below the first', () => {
    const { handle } = show()

    act(() => handle.current?.quote('c1', { text: 'one' }))
    act(() => handle.current?.quote('c1', { text: 'two' }))

    expect(texts()).toEqual(['“one”', '“two”'])
  })

  it('the same text is not added twice', () => {
    const { handle } = show()

    act(() => handle.current?.quote('c1', { text: 'one' }))
    act(() => handle.current?.quote('c1', { text: 'one' }))

    expect(cards()).toHaveLength(1)
  })

  it('a sixth quote is added', () => {
    const { handle } = show()

    for (const q of ['1', '2', '3', '4', '5', '6']) act(() => handle.current?.quote('c1', { text: q }))

    expect(texts()).toEqual(['“1”', '“2”', '“3”', '“4”', '“5”', '“6”'])
  })

  it('x removes only its own chip', () => {
    const { handle, platform } = show()
    act(() => handle.current?.quote('c1', { text: 'one' }))
    act(() => handle.current?.quote('c1', { text: 'two' }))

    fireEvent.click(screen.getAllByRole('button', { name: 'Remove quote' })[0]!)

    expect(texts()).toEqual(['“two”'])
    expect(stored(platform.storage.values, 'chat.quotes:c1')).toEqual([{ text: 'two' }])
    expect(box()).toHaveFocus()
  })

  it('Remove quote clears the card and its storage', () => {
    const { handle, platform } = show()
    act(() => handle.current?.quote('c1', { text: 'one' }))

    fireEvent.click(screen.getByRole('button', { name: 'Remove quote' }))

    expect(screen.queryByRole('group', { name: 'Quote' })).toBeNull()
    expect(platform.storage.values.has('chat.quotes:c1')).toBe(false)
  })

  it("the quotes are kept per chat: another chat's storage is written, the shown cards are untouched", () => {
    const { handle, platform } = show({ 'chat.quotes:c1': JSON.stringify([{ text: 'mine' }]) })

    act(() => handle.current?.quote('c2', { text: 'theirs' }))

    expect(stored(platform.storage.values, 'chat.quotes:c2')).toEqual([{ text: 'theirs' }])
    expect(texts()).toEqual(['“mine”'])
  })

  it('a stored value that is not a list reads as no quotes', () => {
    show({ 'chat.quotes:c1': '{"a":1}' })

    expect(screen.queryByRole('group', { name: 'Quote' })).toBeNull()
  })

  it('a stored list of strings reads as quotes without replies', () => {
    show({ 'chat.quotes:c1': JSON.stringify(['one', 'two']) })

    expect(texts()).toEqual(['“one”', '“two”'])
    expect(screen.queryByText('With reply')).toBeNull()
  })

  it('a card shows no With reply badge', () => {
    const { handle } = show()

    act(() => handle.current?.quote('c1', { text: 'one', reply: 'why' }))
    act(() => handle.current?.quote('c1', { text: 'two' }))

    expect(cards()).toHaveLength(2)
    expect(screen.queryByText('With reply')).toBeNull()
    expect(within(cards()[0]!).getByTitle(/why/)).toBeInTheDocument()
  })

  it('a replied quote with an empty box shows Send and sends', async () => {
    const onSend = vi.fn<OnSend>()
    onSend.mockResolvedValue(undefined)
    const { handle } = show({}, onSend)
    act(() => handle.current?.quote('c1', { text: 'q', reply: 'why' }))

    fireEvent.click(screen.getByRole('button', { name: 'Send (Enter)' }))

    await waitFor(() =>
      expect(onSend).toHaveBeenCalledWith('', expect.any(String), [{ text: 'q', reply: 'why' }], [])
    )
  })

  it('send passes the quotes and clears them once accepted; a failed send keeps them', async () => {
    const onSend = vi.fn<OnSend>().mockRejectedValueOnce(new Error('no')).mockResolvedValue(undefined)
    const { handle, platform } = show({}, onSend)
    act(() => handle.current?.quote('c1', { text: 'q' }))
    fireEvent.change(box(), { target: { value: 'Explain' } })

    fireEvent.keyDown(box(), { key: 'Enter' })
    await waitFor(() => expect(screen.getByRole('alert')).toBeInTheDocument())
    expect(cards()[0]).toHaveTextContent('q')
    expect(box()).toHaveValue('Explain')

    fireEvent.keyDown(box(), { key: 'Enter' })
    await waitFor(() => expect(screen.queryByRole('group', { name: 'Quote' })).toBeNull())
    expect(onSend).toHaveBeenLastCalledWith('Explain', expect.any(String), [{ text: 'q' }], [])
    expect(box()).toHaveValue('')
    expect(platform.storage.values.has('chat.quotes:c1')).toBe(false)
  })

  it('hints Send with its shortcut, without a native title', async () => {
    show()
    fireEvent.change(box(), { target: { value: 'hi' } })
    const send = screen.getByRole('button', { name: 'Send (Enter)' })

    expect(send).not.toHaveAttribute('title')
    expect(await showHint(send)).toHaveTextContent('SendEnter')
  })

  it('an unreplied quote with an empty box shows no Send', () => {
    const { handle } = show()

    act(() => handle.current?.quote('c1', { text: 'q' }))

    expect(screen.queryByRole('button', { name: 'Send (Enter)' })).toBeNull()
  })

  it('fill replaces the quotes, and without any clears them', () => {
    const { handle } = show({ 'chat.quotes:c1': JSON.stringify([{ text: 'old' }]) })

    act(() => handle.current?.fill('c1', 'text', [{ text: 'new' }, { text: 'newer' }]))
    expect(texts()).toEqual(['“new”', '“newer”'])

    act(() => handle.current?.fill('c1', 'text'))
    expect(screen.queryByRole('group', { name: 'Quote' })).toBeNull()
  })
})

describe('Composer slash commands', () => {
  function showCommands(withCommands = true): {
    onSend: ReturnType<typeof vi.fn>
    run: ReturnType<typeof vi.fn>
    runOff: ReturnType<typeof vi.fn>
    storage: Map<string, string>
  } {
    const onSend = vi.fn().mockResolvedValue(undefined)
    const run = vi.fn()
    const runOff = vi.fn()
    const commands: SlashCommand[] = [
      {
        name: 'compact',
        description: 'Summarise earlier messages',
        hint: '[focus]',
        disabled: null,
        checkArgs: (args) => (args.includes('!') ? 'No shouting' : null),
        run
      },
      { name: 'clear', description: 'Clear it', disabled: 'Nothing to clear', run: runOff }
    ]
    const { platform } = renderWithStore(
      <Composer
        chatId="c1"
        answering={false}
        onSend={onSend}
        onStop={vi.fn()}
        footer={null}
        commands={withCommands ? commands : undefined}
      />
    )
    return { onSend, run, runOff, storage: platform.storage.values }
  }
  const type = (text: string): void => {
    fireEvent.change(box(), { target: { value: text } })
  }
  const options = (): HTMLElement[] =>
    within(screen.getByRole('listbox', { name: 'Commands and prompts' })).getAllByRole('option')

  it('opens a listbox with every command on "/", and filters as you type', () => {
    showCommands()

    type('/')
    expect(options()).toHaveLength(2)
    expect(options()[0]).toHaveTextContent('/compact')
    expect(options()[1]).toHaveTextContent('Nothing to clear')

    type('/c')
    expect(options()).toHaveLength(2)
    type('/co')
    expect(options()).toHaveLength(1)
  })

  it('ArrowDown moves the active row, and the textbox points at it', () => {
    showCommands()
    type('/')
    expect(options()[0]).toHaveAttribute('aria-selected', 'true')
    expect(box()).toHaveAttribute('aria-activedescendant', options()[0].id)

    fireEvent.keyDown(box(), { key: 'ArrowDown' })

    expect(options()[1]).toHaveAttribute('aria-selected', 'true')
    expect(box()).toHaveAttribute('aria-activedescendant', options()[1].id)
  })

  it('Enter runs the enabled row once, empties the box and sends nothing', () => {
    const { onSend, run, storage } = showCommands()
    type('/compact')

    fireEvent.keyDown(box(), { key: 'Enter' })

    expect(run).toHaveBeenCalledTimes(1)
    expect(run).toHaveBeenCalledWith('')
    expect(box()).toHaveValue('')
    expect(storage.get('chat.draft:c1')).toBeUndefined()
    expect(onSend).not.toHaveBeenCalled()
  })

  it('shows the hint and runs with the trimmed arguments for "/compact dates"', () => {
    const { onSend, run } = showCommands()

    type('/compact  dates ')

    expect(options()).toHaveLength(1)
    expect(options()[0]).toHaveTextContent('/compact[focus]')
    fireEvent.keyDown(box(), { key: 'Enter' })
    expect(run).toHaveBeenCalledExactlyOnceWith('dates')
    expect(box()).toHaveValue('')
    expect(onSend).not.toHaveBeenCalled()
  })

  it('shows no hint while only the name is typed', () => {
    showCommands()

    type('/compact')

    expect(options()[0]).not.toHaveTextContent('[focus]')
  })

  it('dims a row whose arguments checkArgs refuses, and Enter does not run it', () => {
    const { onSend, run } = showCommands()
    type('/compact now!')

    expect(options()[0]).toHaveAttribute('aria-disabled', 'true')
    expect(options()[0]).toHaveTextContent('No shouting')
    fireEvent.keyDown(box(), { key: 'Enter' })

    expect(run).not.toHaveBeenCalled()
    expect(box()).toHaveValue('/compact now!')
    expect(onSend).not.toHaveBeenCalled()
  })

  it('Enter on a disabled row does nothing and keeps the text', () => {
    const { onSend, runOff } = showCommands()
    type('/clear')

    fireEvent.keyDown(box(), { key: 'Enter' })

    expect(runOff).not.toHaveBeenCalled()
    expect(box()).toHaveValue('/clear')
    expect(onSend).not.toHaveBeenCalled()
  })

  it('a click runs a row', () => {
    const { run } = showCommands()
    type('/')

    fireEvent.click(options()[0])

    expect(run).toHaveBeenCalledTimes(1)
    expect(box()).toHaveValue('')
  })

  it('Esc closes the listbox, and the next Enter sends the text', async () => {
    const { onSend } = showCommands()
    type('/compact')

    fireEvent.keyDown(box(), { key: 'Escape' })
    expect(screen.queryByRole('listbox')).toBeNull()
    fireEvent.keyDown(box(), { key: 'Enter' })

    await waitFor(() => expect(onSend).toHaveBeenCalledWith('/compact', expect.any(String), [], []))
  })

  it('shows no listbox when nothing matches', () => {
    showCommands()

    type('/zz')

    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('shows no listbox without commands', () => {
    showCommands(false)

    type('/')

    expect(screen.queryByRole('listbox')).toBeNull()
  })
})

describe('Composer prompts', () => {
  const prompt = (name: string, body = `The ${name} text: {{text}}`, description = ''): PromptItem => ({
    name,
    body,
    description,
    persona: false,
    updatedAt: 0
  })
  const summary = prompt('summary', 'Summarise {{text}} now', 'Five points')

  interface Shown {
    prompts?: readonly PromptItem[]
    commands?: SlashCommand[]
    answering?: boolean
  }

  function showPrompts(shown: Shown = { prompts: [summary] }): {
    onSend: ReturnType<typeof vi.fn>
    onStop: ReturnType<typeof vi.fn>
    onNewPrompt: ReturnType<typeof vi.fn>
    onSlash: ReturnType<typeof vi.fn>
    storage: Map<string, string>
    handle: React.RefObject<ComposerHandle | null>
    /** The list is read again while the menu is open. */
    read(prompts: PromptItem[] | undefined): void
  } {
    const onSend = vi.fn().mockResolvedValue(undefined)
    const onStop = vi.fn()
    const onNewPrompt = vi.fn()
    const onSlash = vi.fn()
    const handle = createRef<ComposerHandle>()
    let set: (prompts: readonly PromptItem[] | undefined) => void = () => {}
    function Box(): React.JSX.Element {
      const [prompts, setPrompts] = useState(shown.prompts)
      set = setPrompts
      return (
        <Composer
          ref={handle}
          chatId="c1"
          answering={shown.answering ?? false}
          onSend={onSend}
          onStop={onStop}
          footer={null}
          commands={shown.commands}
          prompts={prompts}
          onNewPrompt={onNewPrompt}
          onSlash={onSlash}
        />
      )
    }
    const { platform } = renderWithStore(<Box />)
    return {
      onSend,
      onStop,
      onNewPrompt,
      onSlash,
      storage: platform.storage.values,
      handle,
      read: (prompts) => act(() => set(prompts))
    }
  }

  const type = (text: string): void => {
    fireEvent.change(box(), { target: { value: text } })
  }
  const key = (name: string, init: object = {}): boolean => fireEvent.keyDown(box(), { key: name, ...init })
  const rows = (): (string | null)[] =>
    within(screen.getByRole('listbox', { name: 'Commands and prompts' }))
      .getAllByRole('option')
      .map((option) => option.textContent)
  const chosen = (): HTMLElement => screen.getByRole('option', { selected: true })
  const compact = (run = vi.fn()): SlashCommand => ({
    name: 'compact',
    description: 'Summarise earlier messages',
    disabled: null,
    run
  })

  afterEach(() => {
    Reflect.deleteProperty(document, 'execCommand')
    Reflect.deleteProperty(Element.prototype, 'scrollIntoView')
  })

  it('lists the commands first, then the prompts, with a prompt named as a command under it', () => {
    const run = vi.fn()
    showPrompts({ prompts: [prompt('compact', 'Make it small'), summary], commands: [compact(run)] })

    type('/')
    expect(rows()).toEqual(['/compactSummarise earlier messages', '/compact', '/summaryFive points'])

    type('/compact')
    expect(rows()).toEqual(['/compactSummarise earlier messages', '/compact'])
    key('Enter')
    expect(run).toHaveBeenCalledOnce()
    expect(box()).toHaveValue('')

    type('/compact')
    key('ArrowDown')
    key('Enter')
    expect(box()).toHaveValue('Make it small')
    expect(run).toHaveBeenCalledOnce()
  })

  it('shows no menu without a match', () => {
    showPrompts()

    type('/zz')

    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('shows "[text]" while text follows the name, and the whole name in a title', () => {
    showPrompts()

    type('/summary')
    expect(rows()).toEqual(['/summaryFive points'])
    expect(screen.getByTitle('/summary')).toBeInTheDocument()

    type('/summary the notes')
    expect(rows()).toEqual(['/summary[text]Five points'])
  })

  it('Enter picks a prompt, and the next Enter sends the filled text', async () => {
    const { onSend } = showPrompts()
    type('/summary the notes')

    key('Enter')

    expect(box()).toHaveValue('Summarise the notes now')
    expect(box().selectionStart).toBe('Summarise the notes'.length)
    expect(onSend).not.toHaveBeenCalled()

    key('Enter')
    await waitFor(() =>
      expect(onSend).toHaveBeenCalledExactlyOnceWith('Summarise the notes now', expect.any(String), [], [])
    )
  })

  it('sends a prompt whose text is a "/…" itself, instead of opening the menu again', async () => {
    const { onSend } = showPrompts({ prompts: [{ ...summary, body: '/summary' }] })
    type('/summary')

    key('Enter')
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument()

    key('Enter')
    await waitFor(() => expect(onSend).toHaveBeenCalledOnce())
  })

  it('stores the filled text as the draft', () => {
    const { storage } = showPrompts()
    type('/sum')

    key('Enter')

    expect(storage.get('chat.draft:c1')).toBe('Summarise  now')
  })

  it('a click picks a prompt, and quotes and attached files stay', async () => {
    const { handle, onSend } = showPrompts()
    act(() => {
      handle.current?.quote('c1', { text: 'quoted' })
      handle.current?.attach([new File(['x'], 'notes.txt', { type: 'text/plain' })])
    })
    type('/sum')

    fireEvent.click(screen.getByRole('option', { name: /summary/ }))

    expect(box()).toHaveValue('Summarise  now')
    expect(screen.getByRole('group', { name: 'Quote' })).toHaveTextContent('quoted')
    expect(screen.getByRole('list', { name: 'Attached files' })).toHaveTextContent('notes.txt')
    expect(onSend).not.toHaveBeenCalled()
  })

  it.each([
    ['takes it', 'short {{text}}', true, 1],
    ['answers false', 'short {{text}}', false, 1],
    ['is left out for over 200 line breaks', `${'line\n'.repeat(201)}end`, true, 0],
    ['takes 200 line breaks', `${'line\n'.repeat(200)}end`, true, 1]
  ])("puts the text in the box when the browser's insert %s", (_, body, answer, calls) => {
    const execCommand = vi.fn((_command: string, _ui: boolean, text: string) => {
      if (answer) fireEvent.change(box(), { target: { value: text } })
      return answer
    })
    Object.defineProperty(document, 'execCommand', { configurable: true, value: execCommand })
    const { storage } = showPrompts({ prompts: [prompt('long', body)] })
    type('/long')

    key('Enter')

    const filled = body.replace('{{text}}', '')
    expect(execCommand).toHaveBeenCalledTimes(calls)
    if (calls > 0) expect(execCommand).toHaveBeenCalledWith('insertText', false, filled)
    expect(box()).toHaveValue(filled)
    expect(storage.get('chat.draft:c1')).toBe(filled)
  })

  it('leaves the arrows to the caret once one row is left, and Shift+Enter adds a line', () => {
    const { onSend } = showPrompts({ prompts: [summary, prompt('tutor')] })

    type('/')
    expect(key('ArrowDown')).toBe(false)
    expect(chosen()).toHaveTextContent('tutor')
    expect(key('ArrowDown')).toBe(false)
    expect(chosen()).toHaveTextContent('summary')

    type('/summary\nfirst\nsecond')
    expect(rows()).toHaveLength(1)
    expect(key('ArrowUp')).toBe(true)
    expect(key('ArrowDown')).toBe(true)
    expect(key('Enter', { shiftKey: true })).toBe(true)
    expect(box()).toHaveValue('/summary\nfirst\nsecond')
    expect(onSend).not.toHaveBeenCalled()
  })

  it('while a chat answers, Esc closes the menu before it stops, and Enter queues the picked text', async () => {
    const { onSend, onStop } = showPrompts({ prompts: [summary], answering: true })
    type('/sum')

    key('Escape')
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(onStop).not.toHaveBeenCalled()
    key('Escape')
    expect(onStop).toHaveBeenCalledOnce()

    type('/summ')
    key('Enter')
    key('Enter')
    await waitFor(() =>
      expect(onSend).toHaveBeenCalledExactlyOnceWith('Summarise  now', expect.any(String), [], [])
    )
  })

  it('does nothing while an input method composes, by key or by click', () => {
    const { onSend } = showPrompts({ prompts: [summary, prompt('tutor')] })
    type('/')
    fireEvent.compositionStart(box())

    key('ArrowDown', { isComposing: true })
    key('Enter', { isComposing: true })
    fireEvent.click(screen.getByRole('option', { name: /tutor/ }))

    expect(box()).toHaveValue('/')
    expect(chosen()).toHaveTextContent('summary')
    expect(onSend).not.toHaveBeenCalled()

    fireEvent.compositionEnd(box())
    fireEvent.click(screen.getByRole('option', { name: /tutor/ }))
    expect(box()).toHaveValue('The tutor text: ')
  })

  it('keeps the active row when the list changes under the open menu, else takes the first', () => {
    const { read } = showPrompts({ prompts: [summary, prompt('tutor')] })
    type('/')
    key('ArrowDown')

    read([prompt('brief'), summary, prompt('tutor', 'Teach me')])
    expect(chosen()).toHaveTextContent('tutor')
    expect(box()).toHaveAttribute('aria-activedescendant', chosen().id)

    read([prompt('brief'), summary])
    expect(chosen()).toHaveTextContent('brief')

    read([prompt('again'), prompt('brief', 'Read again')])
    expect(chosen()).toHaveTextContent('brief')
    key('Enter')
    expect(box()).toHaveValue('Read again')
  })

  it('keeps the first row active by name when another comes before it', () => {
    const { read } = showPrompts()
    type('/')

    read([prompt('brief'), summary])

    expect(chosen()).toHaveTextContent('summary')
  })

  it('offers "New prompt…" at "/" without any prompt, and not at "/x" or once there is one', () => {
    const { onNewPrompt, onSend, read, storage } = showPrompts({ prompts: [] })

    type('/x')
    expect(screen.queryByRole('listbox')).toBeNull()

    type('/')
    expect(rows()).toEqual(['New prompt…Save a text you use often'])
    read([summary])
    expect(rows()).toEqual(['/summaryFive points'])
    read([])
    key('Enter')

    expect(onNewPrompt).toHaveBeenCalledOnce()
    expect(box()).toHaveValue('')
    expect(storage.get('chat.draft:c1')).toBeUndefined()
    expect(onSend).not.toHaveBeenCalled()
  })

  it('puts "New prompt…" after the commands, and leaves it out while the prompts aren\'t known', () => {
    const { read } = showPrompts({ prompts: undefined, commands: [compact()] })

    type('/')
    expect(rows()).toEqual(['/compactSummarise earlier messages'])

    read([])
    expect(rows()).toEqual(['/compactSummarise earlier messages', 'New prompt…Save a text you use often'])
  })

  it('says when the draft has just become a "/…"', () => {
    const { onSlash } = showPrompts()

    type('hi /')
    expect(onSlash).not.toHaveBeenCalled()
    type('/')
    type('/su')
    expect(onSlash).toHaveBeenCalledOnce()
    type('')
    type('/s')
    expect(onSlash).toHaveBeenCalledTimes(2)
  })

  it('scrolls the active row into view', () => {
    const scrollIntoView = vi.fn()
    Element.prototype.scrollIntoView = scrollIntoView
    showPrompts({ prompts: [summary, prompt('tutor')] })
    type('/')

    key('ArrowDown')

    expect(scrollIntoView).toHaveBeenLastCalledWith({ block: 'nearest' })
    expect(scrollIntoView.mock.contexts.at(-1)).toBe(chosen())
  })
})

describe('Composer attachments', () => {
  const attachment = (overrides: Partial<Attachment> = {}): Attachment => ({
    id: 'a1',
    kind: 'text',
    mime: 'text/plain',
    name: 'notes.txt',
    size: 2048,
    tokens: 512,
    ...overrides
  })
  beforeEach(() => {
    image.prepare.mockReset()
    // Built per call: a nested describe swaps in Node's Blob for its tests.
    image.prepare.mockImplementation(async () => ({
      ok: true,
      blob: new Blob(['jpeg'], { type: 'image/jpeg' })
    }))
  })
  const file = (name = 'notes.txt', size?: number): File => {
    const made = new File(['hello'], name, { type: 'text/plain' })
    if (size !== undefined) Object.defineProperty(made, 'size', { value: size })
    return made
  }
  const picker = (): HTMLInputElement => {
    const input = document.querySelector('input[type="file"]')
    if (!(input instanceof HTMLInputElement)) throw new Error('no file input')
    return input
  }
  const pick = (...files: File[]): void => {
    fireEvent.change(picker(), { target: { files } })
  }
  const uploads = (http: ReturnType<typeof renderWithStore>['coreHttp']): unknown[] =>
    http.requests.filter((r) => r.method === 'POST' && r.url.endsWith('/api/attachments')).map((r) => r.body)
  const chips = (): HTMLElement[] =>
    within(screen.getByRole('list', { name: 'Attached files' })).getAllByRole('listitem')
  const refuse = (http: ReturnType<typeof renderWithStore>['coreHttp'], message: string): void =>
    http.respond('POST', '/api/attachments', () => ({
      status: 415,
      body: { error: 'unsupported_type', message }
    }))

  // An upload needs the connection to core, which the window gets a moment after it renders.
  async function showReady(
    onSend?: OnSend,
    omit?: readonly OptionalMember[]
  ): Promise<ReturnType<typeof show>> {
    const rendered = show({}, onSend, undefined, omit)
    await waitFor(() => expect(rendered.store.getState().coreConnection).not.toBeNull())
    return rendered
  }

  const deletes = (http: ReturnType<typeof renderWithStore>['coreHttp']): string[] =>
    http.requests
      .filter((r) => r.method === 'DELETE' && r.url.includes('/api/attachments/'))
      .map((r) => new URL(r.url).pathname)

  async function showUploading(
    onSend?: OnSend,
    omit?: readonly OptionalMember[]
  ): Promise<ReturnType<typeof show>> {
    const rendered = await showReady(onSend, omit)
    rendered.coreHttp.respond('POST', '/api/attachments', () => ({ status: 201, body: attachment() }))
    return rendered
  }

  it('attaches from the + menu; picked files become chips that upload, then stop showing the spinner', async () => {
    const { coreHttp } = await showUploading()
    const clicked = vi.spyOn(picker(), 'click').mockImplementation(() => {})
    fireEvent.click(screen.getByRole('button', { name: 'Add files and tools' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Attach files' }))
    expect(clicked).toHaveBeenCalledOnce()

    pick(file('a.txt'), file('b.txt'))

    expect(chips()).toHaveLength(2)
    expect(screen.getByRole('status', { name: 'Uploading a.txt' })).toBeInTheDocument()
    await waitFor(() => expect(screen.queryAllByRole('status', { name: /Uploading/ })).toHaveLength(0))
    expect(uploads(coreHttp)).toEqual([{ chatId: 'c1' }, { chatId: 'c1' }])
  })

  it('shows the sentence of core for a file type it refuses', async () => {
    const { coreHttp } = await showReady()
    refuse(coreHttp, "This file type can't be attached.")

    pick(file('pic.gif'))

    expect(await screen.findByText("This file type can't be attached.")).toBeInTheDocument()
  })

  describe('images', () => {
    useNodeUploads()

    it('uploads the prepared blob of a picked image under its own name', async () => {
      const { coreHttp } = await showUploading()

      pick(file('shot.png'))
      await waitFor(() => expect(screen.queryAllByRole('status', { name: /Uploading/ })).toHaveLength(0))

      const upload = coreHttp.requests.find((r) => r.url.endsWith('/api/attachments'))
      expect(upload?.files).toEqual([{ field: 'file', filename: 'shot.png', text: 'jpeg' }])
    })

    it('shows the sentence of an image that cannot be read and uploads nothing', async () => {
      const { coreHttp } = await showUploading()
      image.prepare.mockResolvedValue({ ok: false, error: "This file couldn't be read." })

      pick(file('shot.png'))

      expect(await screen.findByText("This file couldn't be read.")).toBeInTheDocument()
      expect(uploads(coreHttp)).toHaveLength(0)
    })
  })

  it('shows the thumbnail of a stored image chip', async () => {
    const { coreHttp, handle } = await showReady()
    coreHttp.respond('GET', '/api/attachments/a1/content', () => ({
      status: 200,
      body: new NodeBlob(['png!'], { type: 'image/png' })
    }))

    act(() =>
      handle.current?.fill('c1', '', [], [attachment({ kind: 'image', mime: 'image/png', name: 'shot.png' })])
    )
    const thumb = await within(screen.getByRole('list', { name: 'Attached files' })).findByRole(
      'presentation'
    )

    expect(thumb).toHaveAttribute('src', `data:image/png;base64,${btoa('png!')}`)
    const asked = coreHttp.requests.find((r) => r.url.includes('/content'))
    expect(asked && new URL(asked.url).search).toBe('?thumb=1')
  })

  describe('image warning', () => {
    const warning = { text: "This model can't see images" }
    const imageStored = (): Record<string, string> => ({
      'chat.attachments:c1': JSON.stringify([
        attachment({ kind: 'image', mime: 'image/png', name: 'shot.png' })
      ])
    })
    const textStored = (): Record<string, string> => ({
      'chat.attachments:c1': JSON.stringify([attachment()])
    })

    it('shows the warning on an image chip, and Enter sends nothing and keeps the text', async () => {
      const onSend = vi.fn().mockResolvedValue(undefined)
      show(imageStored(), onSend, warning)
      fireEvent.change(box(), { target: { value: 'describe' } })

      fireEvent.keyDown(box(), { key: 'Enter' })

      expect(screen.getByText("This model can't see images")).toBeInTheDocument()
      expect(onSend).not.toHaveBeenCalled()
      expect(box()).toHaveValue('describe')
      const send = screen.getByRole('button', { name: /^Send/ })
      expect(send).toHaveAttribute('aria-disabled', 'true')
      fireEvent.click(send)
      expect(onSend).not.toHaveBeenCalled()
      expect(await showHint(send)).toHaveTextContent("This model can't see images")
    })

    it('sends once the image chip is removed', async () => {
      const onSend = vi.fn().mockResolvedValue(undefined)
      show(imageStored(), onSend, warning)
      fireEvent.change(box(), { target: { value: 'hi' } })

      fireEvent.click(screen.getByRole('button', { name: 'Remove shot.png' }))
      fireEvent.keyDown(box(), { key: 'Enter' })

      await waitFor(() => expect(onSend).toHaveBeenCalledOnce())
    })

    it('never shows the warning on a text chip', () => {
      show(textStored(), undefined, warning)

      expect(screen.getByText('notes.txt')).toBeInTheDocument()
      expect(screen.queryByText("This model can't see images")).toBeNull()
    })
  })

  describe('removing a chip', () => {
    const remove = (name = 'notes.txt'): void => {
      fireEvent.click(screen.getByRole('button', { name: `Remove ${name}` }))
    }

    it('x on an uploaded chip deletes its upload in core', async () => {
      const { coreHttp } = await showUploading()
      coreHttp.respond('DELETE', '/api/attachments/a1', () => ({ status: 204 }))
      pick(file())
      await waitFor(() => expect(screen.queryAllByRole('status', { name: /Uploading/ })).toHaveLength(0))

      remove()

      await waitFor(() => expect(deletes(coreHttp)).toEqual(['/api/attachments/a1']))
      expect(screen.queryByRole('list', { name: 'Attached files' })).not.toBeInTheDocument()
    })

    it('x on a chip still uploading deletes the upload once it answers', async () => {
      const { coreHttp } = await showUploading()
      coreHttp.respond('DELETE', '/api/attachments/a1', () => ({ status: 204 }))
      pick(file())

      remove()

      expect(screen.queryByRole('list', { name: 'Attached files' })).not.toBeInTheDocument()
      await waitFor(() => expect(deletes(coreHttp)).toEqual(['/api/attachments/a1']))
    })

    it('a refused delete still removes the chip and shows nothing', async () => {
      const { coreHttp } = await showUploading()
      coreHttp.respond('DELETE', '/api/attachments/a1', () => ({
        status: 409,
        body: { error: 'attachment_in_use', message: 'In use.' }
      }))
      pick(file())
      await waitFor(() => expect(screen.queryAllByRole('status', { name: /Uploading/ })).toHaveLength(0))

      remove()

      await waitFor(() => expect(deletes(coreHttp)).toHaveLength(1))
      expect(screen.queryByRole('list', { name: 'Attached files' })).not.toBeInTheDocument()
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    })

    it('x on a failed chip sends no delete', async () => {
      const { coreHttp } = await showReady()
      refuse(coreHttp, "This file type can't be attached.")
      pick(file('pic.gif'))
      await screen.findByText("This file type can't be attached.")

      remove('pic.gif')

      expect(deletes(coreHttp)).toEqual([])
    })

    it('sending clears the chips without deleting them', async () => {
      const onSend = vi.fn().mockResolvedValue(undefined)
      const { coreHttp } = await showUploading(onSend)
      pick(file())
      await waitFor(() => expect(screen.queryAllByRole('status', { name: /Uploading/ })).toHaveLength(0))
      fireEvent.change(box(), { target: { value: 'hi' } })

      fireEvent.keyDown(box(), { key: 'Enter' })

      await waitFor(() => expect(onSend).toHaveBeenCalled())
      expect(deletes(coreHttp)).toEqual([])
    })
  })

  it('refuses an 11th file without uploading it', async () => {
    const { coreHttp } = await showUploading()

    pick(...Array.from({ length: 10 }, (_, i) => file(`f${i}.txt`)))
    pick(file('eleventh.txt'))

    expect(screen.getByText('A message can have at most 10 files.')).toBeInTheDocument()
    await waitFor(() => expect(screen.queryAllByRole('status', { name: /Uploading/ })).toHaveLength(0))
    expect(uploads(coreHttp)).toHaveLength(10)
  })

  it('refuses a file over 20 MB without uploading it', async () => {
    const { coreHttp } = await showUploading()

    pick(file('big.txt', 21 * 1024 * 1024))

    expect(screen.getByText('This file is too large to attach (at most 20 MB).')).toBeInTheDocument()
    expect(uploads(coreHttp)).toHaveLength(0)
  })

  describe('PDFs', () => {
    const pdfFile = (name = 'paper.pdf', size?: number): File => {
      const made = new File(['%PDF-1.4'], name, { type: 'application/pdf' })
      if (size !== undefined) Object.defineProperty(made, 'size', { value: size })
      return made
    }
    const page = (text: string): { str: string; hasEOL: boolean }[] => [{ str: text, hasEOL: false }]
    const idle = (): Promise<void> =>
      waitFor(() => expect(screen.queryAllByRole('status', { name: /Uploading/ })).toHaveLength(0))

    useNodeUploads()
    beforeEach(() => {
      pdfjs.current = fakePdfjs()
    })

    it('uploads the page-marked text as the file, with source pdf, and the chip ends done', async () => {
      const { coreHttp } = await showUploading()
      pdfjs.current.next([
        page('first page of the paper, long enough'),
        page('second page of the paper, also long')
      ])

      pick(pdfFile())
      await idle()

      const upload = coreHttp.requests.find((r) => r.url.endsWith('/api/attachments'))
      expect(upload?.files).toEqual([
        {
          field: 'file',
          filename: 'paper.pdf',
          text: '--- Page 1 ---\nfirst page of the paper, long enough\n\n--- Page 2 ---\nsecond page of the paper, also long'
        }
      ])
      expect(upload?.body).toEqual({ source: 'pdf', chatId: 'c1' })
      expect(screen.queryByText(/couldn/)).toBeNull()
    })

    /** jsdom draws nothing: a canvas that reads as two colours and encodes to a JPEG. */
    const drawablePages = (): void => {
      vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
        getImageData: () => ({ data: new Uint8ClampedArray([0, 0, 0, 255, 255, 255, 255, 255]) })
      } as unknown as ReturnType<HTMLCanvasElement['getContext']>)
      vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation((done) =>
        done(new NodeBlob(['jpeg']) as Blob)
      )
    }
    afterEach(() => {
      vi.restoreAllMocks()
    })

    it('uploads the recognised text of a scanned PDF, with source pdf', async () => {
      const { coreHttp } = await showUploading()
      drawablePages()
      coreHttp.respond('POST', '/api/attachments/ocr', () => ({
        body: { texts: ['what the scanned page says'], language: 'en-US', unsure: [] }
      }))
      pdfjs.current.next([page('x')])

      pick(pdfFile())
      await idle()

      const upload = coreHttp.requests.find((r) => r.url.endsWith('/api/attachments'))
      expect(upload?.files).toEqual([
        { field: 'file', filename: 'paper.pdf', text: '--- Page 1 ---\nwhat the scanned page says' }
      ])
      expect(upload?.body).toEqual({ source: 'pdf', chatId: 'c1' })
    })

    it('names a badly read page of a scan on the chip and at the end of its text', async () => {
      const { coreHttp } = await showUploading()
      drawablePages()
      coreHttp.respond('POST', '/api/attachments/ocr', () => ({
        body: { texts: ['what the scanned page says'], language: 'en-US', unsure: [0] }
      }))
      pdfjs.current.next([page('x')])

      pick(pdfFile())
      await idle()

      const sentence = 'The text of page 1 may be wrong or incomplete.'
      expect(screen.getByText(sentence)).toBeInTheDocument()
      const upload = coreHttp.requests.find((r) => r.url.endsWith('/api/attachments'))
      expect(upload?.files).toEqual([
        {
          field: 'file',
          filename: 'paper.pdf',
          text: `--- Page 1 ---\nwhat the scanned page says\n\n(${sentence})`
        }
      ])
    })

    it("shows core's sentence for a scan no language can read, and uploads nothing", async () => {
      const { coreHttp } = await showUploading()
      drawablePages()
      const message = 'Install a Windows language with text recognition.'
      coreHttp.respond('POST', '/api/attachments/ocr', () => ({
        status: 422,
        body: { error: 'ocr_unavailable', message }
      }))
      pdfjs.current.next([page('x')])

      pick(pdfFile())

      expect(await screen.findByText(message)).toBeInTheDocument()
      expect(coreHttp.requests.filter((r) => r.url.endsWith('/api/attachments'))).toHaveLength(0)
    })

    /**
     * Holds each recognition call until the returned function answers it (the oldest first); six pages of text that
     * only recognition can read.
     */
    async function showScanning(
      onSend?: OnSend
    ): Promise<ReturnType<typeof show> & { asked: () => number; answer: () => Promise<void> }> {
      const rendered = await showUploading(onSend)
      drawablePages()
      const waiting: (() => void)[] = []
      let asked = 0
      const original = rendered.coreHttp.fetch
      vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = input instanceof Request ? input.url : String(input)
        if (url.endsWith('/api/attachments/ocr')) {
          asked++
          await new Promise<void>((resolve) => waiting.push(resolve))
        }
        return original(input, init)
      })
      rendered.coreHttp.respond('POST', '/api/attachments/ocr', () => ({
        body: { texts: Array<string>(5).fill('what the scanned page says'), language: '', unsure: [] }
      }))
      pdfjs.current.next(Array.from({ length: 6 }, () => page('')))
      const answer = async (): Promise<void> => {
        await waitFor(() => expect(waiting.length).toBeGreaterThan(0))
        act(() => waiting.shift()?.())
      }
      return { ...rendered, asked: () => asked, answer }
    }

    it('counts the pages of a scan on the chip while they are read', async () => {
      const { asked, answer } = await showScanning()

      pick(pdfFile())
      expect(await screen.findByText('Page 0 of 6')).toBeInTheDocument()
      expect(screen.getByRole('status', { name: 'Uploading paper.pdf' })).toBeInTheDocument()

      await answer()
      expect(await screen.findByText('Page 5 of 6')).toBeInTheDocument()
      await waitFor(() => expect(asked()).toBe(2))

      await answer()
      await idle()
      expect(screen.queryByText(/Page \d of/)).toBeNull()
    })

    it('shows what of a PDF was not read, and not after a new mount', async () => {
      const first = await showUploading()
      drawablePages()
      vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation((done) => done(null))
      pdfjs.current.next([page(''), page('second page of the paper, also long')])

      pick(pdfFile())
      await idle()

      const sentence = "Some pages without text couldn't be read."
      expect(screen.getByText(sentence)).toBeInTheDocument()
      const stored = Object.fromEntries(first.platform.storage.values)
      first.unmount()
      show(stored)
      expect(screen.getByText('notes.txt')).toBeInTheDocument()
      expect(screen.queryByText(sentence)).toBeNull()
    })

    it('stops the reading of a removed chip and uploads nothing', async () => {
      const { coreHttp, asked, answer } = await showScanning()
      pick(pdfFile())
      await waitFor(() => expect(asked()).toBe(1))

      fireEvent.click(screen.getByRole('button', { name: 'Remove paper.pdf' }))
      await answer()
      // The next PDF is read after the stopped one, so by its upload the stopped one is through.
      pdfjs.current.next([page('first page of the paper, long enough')])
      pick(pdfFile('next.pdf'))
      await idle()

      expect(asked()).toBe(1)
      expect(uploads(coreHttp)).toHaveLength(1)
    })

    it('stops the reading when another chat is shown', async () => {
      const { coreHttp, platform, store, rerender, asked, answer } = await showScanning()
      pick(pdfFile())
      await waitFor(() => expect(asked()).toBe(1))

      rerender(
        <PlatformProvider platform={platform.platform}>
          <Provider store={store}>
            <Composer chatId="c2" answering={false} onSend={vi.fn()} onStop={vi.fn()} footer={null} />
          </Provider>
        </PlatformProvider>
      )
      await answer()
      pdfjs.current.next([page('first page of the paper, long enough')])
      pick(pdfFile('next.pdf'))
      await idle()

      expect(asked()).toBe(1)
      expect(uploads(coreHttp)).toEqual([{ source: 'pdf', chatId: 'c2' }])
    })

    it('Enter while a scan is read sends once it is done', async () => {
      const onSend = vi.fn().mockResolvedValue(undefined)
      const { asked, answer } = await showScanning(onSend)
      pick(pdfFile())
      await waitFor(() => expect(asked()).toBe(1))

      fireEvent.keyDown(box(), { key: 'Enter' })
      expect(onSend).not.toHaveBeenCalled()
      await answer()
      await answer()

      await waitFor(() => expect(onSend).toHaveBeenCalledWith('', expect.any(String), [], ['a1']))
    })

    it.each([
      ['a password-protected PDF', { error: 'PasswordException' as const }, 'This PDF is password-protected.']
    ])('%s shows its sentence and uploads nothing', async (_, pages, sentence) => {
      const { coreHttp } = await showUploading()
      pdfjs.current.next(pages)

      pick(pdfFile())

      expect(await screen.findByText(sentence)).toBeInTheDocument()
      expect(uploads(coreHttp)).toHaveLength(0)
    })

    it('uploads a 30 MB PDF and refuses a 101 MB one without reading it', async () => {
      const { coreHttp } = await showUploading()
      pdfjs.current.next([page('first page of the paper, long enough')])

      pick(pdfFile('big.pdf', 30 * 1024 * 1024))
      await idle()
      expect(uploads(coreHttp)).toHaveLength(1)

      pick(pdfFile('huge.pdf', 101 * 1024 * 1024))
      expect(screen.getByText('This PDF is too large to attach (at most 100 MB).')).toBeInTheDocument()
      expect(pdfjs.current.calls).toHaveLength(1)
      expect(uploads(coreHttp)).toHaveLength(1)
    })

    it('keeps the 20 MB sentence for other files', async () => {
      await showUploading()

      pick(file('big.txt', 21 * 1024 * 1024))

      expect(screen.getByText('This file is too large to attach (at most 20 MB).')).toBeInTheDocument()
    })

    it('Enter while a PDF is read sends after its upload, with its id', async () => {
      const onSend = vi.fn().mockResolvedValue(undefined)
      await showUploading(onSend)
      pdfjs.current.next([page('first page of the paper, long enough')])
      pick(pdfFile())

      fireEvent.keyDown(box(), { key: 'Enter' })
      expect(onSend).not.toHaveBeenCalled()

      await waitFor(() => expect(onSend).toHaveBeenCalledWith('', expect.any(String), [], ['a1']))
    })

    it('reads an upper-case .PDF as a PDF', async () => {
      const { coreHttp } = await showUploading()
      pdfjs.current.next([page('first page of the paper, long enough')])

      pick(pdfFile('paper.PDF'))
      await idle()

      expect(pdfjs.current.calls).toHaveLength(1)
      expect(uploads(coreHttp)).toEqual([{ source: 'pdf', chatId: 'c1' }])
    })
  })

  describe('linking a file to its place on disk', () => {
    const idle = (): Promise<void> =>
      waitFor(() => expect(screen.queryAllByRole('status', { name: /Uploading/ })).toHaveLength(0))
    const hashOf = (text: string): string => createHash('sha256').update(text).digest('hex')
    const pdfFile = (): File => new File(['%PDF-1.4'], 'paper.pdf', { type: 'application/pdf' })

    useNodeUploads()
    beforeEach(() => {
      // jsdom's crypto has no subtle.
      vi.stubGlobal('crypto', webcrypto)
      pdfjs.current = fakePdfjs()
      pdfjs.current.next([[{ str: 'first page of the paper, long enough', hasEOL: false }]])
    })

    it('links a text file and a PDF with the picked file and the hash of its bytes', async () => {
      const { platform } = await showUploading()
      const { getDocument } = pdfjs.current.module
      let emptied: ArrayBuffer | undefined
      pdfjs.current.module.getDocument = (params) => {
        // As pdf.js does: the buffer moves to the worker and nothing is left of it here.
        emptied = (params as { data: Uint8Array<ArrayBuffer> }).data.buffer
        structuredClone(emptied, { transfer: [emptied] })
        return getDocument(params)
      }
      const text = file()
      const pdf = pdfFile()

      pick(text)
      await waitFor(() => expect(platform.files.linkSource).toHaveBeenCalledTimes(1))
      pick(pdf)
      await waitFor(() => expect(platform.files.linkSource).toHaveBeenCalledTimes(2))

      expect(emptied?.byteLength).toBe(0)
      const [first, second] = platform.files.linkSource.mock.calls
      expect(first).toEqual(['a1', expect.anything(), hashOf('hello')])
      expect(first[1]).toBe(text)
      expect(second).toEqual(['a1', expect.anything(), hashOf('%PDF-1.4')])
      expect(second[1]).toBe(pdf)
    })

    it("doesn't link an image", async () => {
      const { platform } = await showUploading()
      pick(file('shot.png'))
      await idle()

      // A text file after it: once that one is linked, the image would have been too.
      const text = file()
      pick(text)

      await waitFor(() => expect(platform.files.linkSource).toHaveBeenCalled())
      expect(platform.files.linkSource.mock.calls.map((call) => call[1])).toEqual([text])
    })

    it("doesn't link a file whose chip was removed while it uploaded", async () => {
      const { coreHttp, platform } = await showUploading()
      coreHttp.respond('DELETE', '/api/attachments/a1', () => ({ status: 204 }))
      pick(file('gone.txt'))
      fireEvent.click(screen.getByRole('button', { name: 'Remove gone.txt' }))
      await waitFor(() => expect(coreHttp.requests.some((r) => r.method === 'DELETE')).toBe(true))

      const kept = file()
      pick(kept)

      await waitFor(() => expect(platform.files.linkSource).toHaveBeenCalled())
      expect(platform.files.linkSource.mock.calls.map((call) => call[1])).toEqual([kept])
    })

    it('a rejected link leaves the chip done, without an error on screen', async () => {
      const logged = vi.spyOn(console, 'error').mockImplementation(() => {})
      const { platform } = await showUploading()
      platform.files.linkSource.mockRejectedValue(new Error('no link'))

      pick(file())

      await waitFor(() => expect(logged).toHaveBeenCalledWith(expect.any(String), new Error('no link')))
      logged.mockRestore()
      await idle()
      expect(chips()).toHaveLength(1)
      expect(screen.getByText('notes.txt')).toBeInTheDocument()
      expect(screen.queryByRole('alert')).toBeNull()
      expect(screen.queryByText(/no link/)).toBeNull()
      expect(platform.storage.values.get('chat.attachments:c1')).toContain('"a1"')
    })

    it('a host without files still attaches', async () => {
      const { coreHttp, platform } = await showUploading(undefined, ['files'])

      pick(file(), pdfFile())
      await idle()

      expect(uploads(coreHttp)).toHaveLength(2)
      expect(chips()).toHaveLength(2)
      expect(platform.storage.values.get('chat.attachments:c1')).toContain('"a1"')
      expect(platform.files.linkSource).not.toHaveBeenCalled()
    })
  })

  it('× removes a chip, and a removed uploading chip stays gone after its upload', async () => {
    await showUploading()
    pick(file('a.txt'), file('b.txt'))

    fireEvent.click(screen.getByRole('button', { name: 'Remove a.txt' }))
    expect(box()).toHaveFocus()
    await waitFor(() => expect(screen.queryAllByRole('status', { name: /Uploading/ })).toHaveLength(0))

    expect(chips()).toHaveLength(1)
    expect(screen.queryByText('a.txt')).toBeNull()
  })

  it('pasting a file attaches it; pasting text types it', async () => {
    await showUploading()

    const pasted = fireEvent.paste(box(), { clipboardData: { files: [file('pasted.txt')] } })
    expect(pasted).toBe(false)
    expect(chips()).toHaveLength(1)
    await waitFor(() => expect(screen.queryAllByRole('status', { name: /Uploading/ })).toHaveLength(0))

    const typed = fireEvent.paste(box(), { clipboardData: { files: [] } })
    expect(typed).toBe(true)
  })

  it('Enter while a chip uploads sends after the upload, with its id', async () => {
    const onSend = vi.fn().mockResolvedValue(undefined)
    await showUploading(onSend)
    pick(file())

    fireEvent.keyDown(box(), { key: 'Enter' })
    expect(onSend).not.toHaveBeenCalled()

    await waitFor(() => expect(onSend).toHaveBeenCalledWith('', expect.any(String), [], ['a1']))
    expect(screen.queryByRole('status', { name: /Uploading/ })).toBeNull()
  })

  it.each([
    ['another chat is shown', false],
    ['the chat was left and is shown again', true]
  ])('sends nothing when the upload it waited for ends while %s', async (_when, back) => {
    const onSend = vi.fn().mockResolvedValue(undefined)
    const { coreHttp, platform, store, rerender } = await showUploading(onSend)
    coreHttp.respond('DELETE', '/api/attachments/a1', () => ({ status: 204 }))
    platform.storage.values.set(
      'chat.attachments:c2',
      JSON.stringify([attachment({ id: 'a2', name: 'other.md' })])
    )
    const showChat = (chatId: string): void =>
      rerender(
        <PlatformProvider platform={platform.platform}>
          <Provider store={store}>
            <Composer chatId={chatId} answering={false} onSend={onSend} onStop={vi.fn()} footer={null} />
          </Provider>
        </PlatformProvider>
      )
    fireEvent.change(box(), { target: { value: 'about this file' } })
    pick(file())
    fireEvent.keyDown(box(), { key: 'Enter' })

    showChat('c2')
    if (back) showChat('c1')
    await waitFor(() => expect(deletes(coreHttp)).toEqual(['/api/attachments/a1']))
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0))
    })

    expect(onSend).not.toHaveBeenCalled()
    expect(platform.storage.values.get('chat.draft:c1')).toBe('about this file')
    expect(platform.storage.values.get('chat.attachments:c2')).toContain('a2')
    if (back) {
      expect(screen.getByRole('alert')).toHaveTextContent(
        'Not sent: you left this chat while a file was uploading.'
      )
    } else {
      expect(screen.getByText('other.md')).toBeInTheDocument()
      expect(screen.queryByRole('alert')).toBeNull()
    }
  })

  it('only a failed chip and no text: nothing is sent and the box says no file could be attached', async () => {
    const onSend = vi.fn().mockResolvedValue(undefined)
    const { coreHttp } = await showReady(onSend)
    refuse(coreHttp, 'no')
    pick(file('pic.gif'))

    // Enter before the upload answers: the chip counts as sendable until it fails.
    fireEvent.keyDown(box(), { key: 'Enter' })

    expect(await screen.findByRole('alert')).toHaveTextContent('No file could be attached.')
    expect(onSend).not.toHaveBeenCalled()
  })

  it('clears the chips and their stored list after a send; a failed send keeps them', async () => {
    const onSend = vi.fn().mockRejectedValueOnce(new Error('no')).mockResolvedValue(undefined)
    const { platform } = await showUploading(onSend)
    pick(file())
    await waitFor(() => expect(screen.queryAllByRole('status', { name: /Uploading/ })).toHaveLength(0))
    expect(platform.storage.values.get('chat.attachments:c1')).toBeDefined()

    fireEvent.keyDown(box(), { key: 'Enter' })
    await screen.findByRole('alert')
    expect(chips()).toHaveLength(1)
    expect(platform.storage.values.get('chat.attachments:c1')).toBeDefined()

    fireEvent.keyDown(box(), { key: 'Enter' })
    await waitFor(() => expect(screen.queryByRole('list', { name: 'Attached files' })).toBeNull())
    expect(platform.storage.values.get('chat.attachments:c1')).toBeUndefined()
  })

  it('shows the stored chips of a chat, and those of another chat after a switch', () => {
    const { platform, store, rerender } = show({
      'chat.attachments:c1': JSON.stringify([attachment()]),
      'chat.attachments:c2': JSON.stringify([attachment({ id: 'a2', name: 'other.md' })])
    })
    expect(screen.getByText('notes.txt')).toBeInTheDocument()

    rerender(
      <PlatformProvider platform={platform.platform}>
        <Provider store={store}>
          <Composer chatId="c2" answering={false} onSend={vi.fn()} onStop={vi.fn()} footer={null} />
        </Provider>
      </PlatformProvider>
    )

    expect(screen.getByText('other.md')).toBeInTheDocument()
    expect(screen.queryByText('notes.txt')).toBeNull()
  })

  it('fill puts attachments back as done chips', () => {
    const { handle } = show()

    act(() => handle.current?.fill('c1', 't', [], [attachment()]))

    expect(screen.getByText('notes.txt')).toBeInTheDocument()
    expect(screen.queryByRole('status', { name: /Uploading/ })).toBeNull()
  })
})
