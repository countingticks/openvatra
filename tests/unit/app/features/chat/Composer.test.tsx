import { Blob as NodeBlob } from 'node:buffer'
import { createRef } from 'react'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { Provider } from 'react-redux'
import type { Attachment } from '@app/core/generated'
import type { ChipWarning } from '@app/ui/AttachmentChip'
import { PlatformProvider } from '@app/platform/PlatformProvider'
import { Composer, type ComposerHandle } from '@app/features/chat/Composer'
import type { SlashCommand } from '@app/features/chat/slashCommands'
import { renderWithStore } from '../../../renderWithStore'
import { showHint } from '../../../showHint'
import { fakePdfjs } from '../../../fakePdfjs'
import { useNodeUploads } from '../../../nodeUploads'

const pdfjs = vi.hoisted(() => ({ current: null as unknown as ReturnType<typeof fakePdfjs> }))
vi.mock('pdfjs-dist', () => ({
  GlobalWorkerOptions: {},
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
  imageWarning?: ChipWarning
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
    { storage }
  )
  return { ...rendered, handle }
}

const box = (): HTMLTextAreaElement => screen.getByRole('textbox', { name: 'Message' })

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
    within(screen.getByRole('listbox', { name: 'Commands' })).getAllByRole('option')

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
  async function showReady(onSend?: OnSend): Promise<ReturnType<typeof show>> {
    const rendered = show({}, onSend)
    await waitFor(() => expect(rendered.store.getState().coreConnection).not.toBeNull())
    return rendered
  }

  async function showUploading(onSend?: OnSend): Promise<ReturnType<typeof show>> {
    const rendered = await showReady(onSend)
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
    const deletes = (http: ReturnType<typeof renderWithStore>['coreHttp']): string[] =>
      http.requests
        .filter((r) => r.method === 'DELETE' && r.url.includes('/api/attachments/'))
        .map((r) => new URL(r.url).pathname)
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

    it.each([
      [
        'a scanned PDF',
        [page('x')],
        "This PDF has no text (it may be scanned). Text recognition isn't supported."
      ],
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
