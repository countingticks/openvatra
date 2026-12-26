import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { PromptItem } from '@app/core/generated'
import { Shell } from '@app/shell/Shell'
import { settingsOpened, type SettingsTarget } from '@app/store/uiSlice'
import { coreWrites } from '../../../fakeCoreHttp'
import { renderWithStore } from '../../../renderWithStore'

const prompt = (name: string, over: Partial<PromptItem> = {}): PromptItem => ({
  name,
  description: `${name} description`,
  body: `${name} body`,
  persona: false,
  updatedAt: 0,
  ...over
})

const dialog = (): HTMLElement => screen.getByRole('dialog', { name: 'Settings' })
// The dialog's own title, "Settings", comes first; the page's title is the other.
const title = (): string | null => within(dialog()).getAllByRole('heading', { level: 2 }).at(-1)!.textContent
const field = (name: string): HTMLInputElement => screen.getByRole('textbox', { name })
const type = (name: string, value: string): void => {
  fireEvent.change(field(name), { target: { value } })
}
const button = (name: string | RegExp): HTMLElement => screen.getByRole('button', { name })
const press = (name: string | RegExp): void => {
  fireEvent.click(button(name))
}
const section = (name: string): void => {
  const nav = within(dialog()).getByRole('navigation', { name: 'Settings sections' })
  fireEvent.click(within(nav).getByRole('button', { name }))
}
const inList = (): boolean => screen.queryByRole('button', { name: 'New prompt' }) !== null
const row = (name: string): HTMLElement => button(new RegExp(`^${name}`))
const windowFocused = (): void => act(() => void window.dispatchEvent(new Event('focus')))
const later = (): Promise<void> => act(() => new Promise<void>((resolve) => setTimeout(resolve, 20)))

/** Settings on a page of Prompts, over a core that keeps `files` and writes to them. */
async function show(
  files: PromptItem[],
  target: SettingsTarget = { section: 'prompts' }
): Promise<ReturnType<typeof renderWithStore> & { files: (next: PromptItem[]) => void }> {
  let list = files
  const shown = renderWithStore(<Shell />)
  const { coreHttp } = shown
  const put = (next: PromptItem[]): void => {
    list = [...next].sort((a, b) => (a.name < b.name ? -1 : 1))
    coreHttp.answer('/api/prompts', { prompts: list })
  }
  put(files)
  coreHttp.respond('POST', '/api/prompts', (request) => {
    const saved = prompt('', request.body as Partial<PromptItem>)
    put([...list, saved])
    return { status: 201, body: saved }
  })
  for (const { name } of files) {
    coreHttp.respond('PUT', `/api/prompts/${encodeURIComponent(name)}`, (request) => {
      const saved = prompt('', request.body as Partial<PromptItem>)
      put([...list.filter((item) => item.name !== name), saved])
      return { body: saved }
    })
  }
  act(() => void shown.store.dispatch(settingsOpened(target)))
  await screen.findByRole('dialog', { name: 'Settings' })
  await waitFor(() => expect(screen.queryAllByText(/^(Folder|Name)$/)).not.toHaveLength(0))
  return { ...shown, files: put }
}

/** Holds back the answers to writes until the returned function is called. */
function holdWrites(): () => void {
  const fetch = globalThis.fetch
  let release = (): void => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    const method = init?.method ?? (input instanceof Request ? input.method : 'GET')
    if (method !== 'GET') await held
    return fetch(input, init)
  })
  return release
}

describe('the prompt editor', () => {
  it('opens a new prompt with Name focused, its title, hints and Save off', async () => {
    await show([])

    press('New prompt')

    expect(title()).toBe('New prompt')
    expect(field('Name')).toHaveFocus()
    expect(field('Name')).toHaveAccessibleDescription('Small letters, digits and hyphens. Typed as /name')
    expect(field('Description')).toHaveAttribute('placeholder', 'Optional')
    expect(field('Description')).toHaveAttribute('maxlength', '120')
    expect(field('Text')).toHaveAccessibleDescription(
      'Put {{text}} where the cursor, or what you type after the name, goes'
    )
    expect(button('Save')).toBeDisabled()
    expect(button('Back to Prompts')).toBeInTheDocument()
  })

  it('has Name focused when Settings itself opens on a new persona', async () => {
    await show([], { section: 'prompts', page: { page: 'new', persona: true } })
    await later()

    expect(title()).toBe('New persona')
    expect(field('Name')).toHaveFocus()
    expect(field('Name')).toHaveAccessibleDescription('Small letters, digits and hyphens')
    expect(field('Instructions')).toHaveAccessibleDescription(
      'Added after the instructions of Settings and of the project'
    )
  })

  it('opens a saved one with its fields and Back focused; Back returns to its row', async () => {
    await show([prompt('summary')])

    fireEvent.click(await screen.findByRole('button', { name: /^summary/ }))

    expect(title()).toBe('summary')
    expect(button('Back to Prompts')).toHaveFocus()
    expect(field('Name')).toHaveValue('summary')
    expect(field('Description')).toHaveValue('summary description')
    expect(field('Text')).toHaveValue('summary body')

    press('Back to Prompts')

    await waitFor(() => expect(row('summary')).toHaveFocus())
  })

  it('has Save on only with a change, a name, a text, and the text within its limit', async () => {
    await show([prompt('summary')])
    fireEvent.click(await screen.findByRole('button', { name: /^summary/ }))
    expect(button('Save')).toBeDisabled()

    type('Text', 'other')
    expect(button('Save')).toBeEnabled()
    type('Text', 'summary body')
    expect(button('Save')).toBeDisabled()
    type('Text', '   ')
    expect(button('Save')).toBeDisabled()
    type('Text', 'other')
    type('Name', ' ')
    expect(button('Save')).toBeDisabled()
  })

  it.each([
    ['Esc', () => fireEvent.keyDown(dialog(), { key: 'Escape' })],
    ['the close button', () => press('Close settings')]
  ])('keeps a draft after %s and Ctrl+, again', async (_name, close) => {
    await show([prompt('summary')])
    fireEvent.click(await screen.findByRole('button', { name: /^summary/ }))
    type('Text', 'half written')

    close()
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    fireEvent.keyDown(window, { key: ',', ctrlKey: true })
    await screen.findByRole('dialog', { name: 'Settings' })
    section('Prompts')

    expect(await screen.findByRole('button', { name: /^summary.*Not saved yet/ })).toBeInTheDocument()
    press(/^summary/)
    expect(field('Text')).toHaveValue('half written')
    expect(button('Save')).toBeEnabled()
  })

  it('keeps a draft after another section, and after Back', async () => {
    await show([prompt('summary')])
    fireEvent.click(await screen.findByRole('button', { name: /^summary/ }))
    type('Text', 'half written')

    section('General')
    section('Prompts')
    fireEvent.click(await screen.findByRole('button', { name: /^summary.*Not saved yet/ }))
    expect(field('Text')).toHaveValue('half written')

    press('Back to Prompts')
    expect(row('summary')).toHaveTextContent('Not saved yet')
  })

  it('gives a new one no row; New opens the draft left there, and Cancel drops it', async () => {
    await show([])
    press('New persona')
    type('Name', 'tutor')
    press('Back to Prompts')

    await waitFor(() => expect(button('New persona')).toHaveFocus())
    expect(screen.queryByRole('button', { name: /^tutor/ })).not.toBeInTheDocument()
    expect(screen.queryByText('Not saved yet')).not.toBeInTheDocument()

    press('New persona')
    expect(field('Name')).toHaveValue('tutor')
    press('Cancel')

    await waitFor(() => expect(button('New persona')).toHaveFocus())
    press('New persona')
    expect(field('Name')).toHaveValue('')
  })

  it('creates a new one with POST, shows its row focused and keeps no draft', async () => {
    const { coreHttp } = await show([prompt('weekly')])
    press('New prompt')
    type('Name', 'summary')
    type('Text', 'Five points')

    press('Save')

    await waitFor(() => expect(row('summary')).toHaveFocus())
    expect(row('summary')).not.toHaveTextContent('Not saved yet')
    expect(coreWrites(coreHttp)).toEqual([
      {
        method: 'POST',
        path: '/api/prompts',
        body: { name: 'summary', description: '', body: 'Five points', persona: false }
      }
    ])
    press('New prompt')
    expect(field('Name')).toHaveValue('')
  })

  it('renames with the old name in the path and leaves one row', async () => {
    const { coreHttp } = await show([prompt('summary')])
    fireEvent.click(await screen.findByRole('button', { name: /^summary/ }))
    type('Name', 'digest')

    press('Save')

    await waitFor(() => expect(row('digest')).toHaveFocus())
    expect(screen.queryByRole('button', { name: /^summary/ })).not.toBeInTheDocument()
    expect(coreWrites(coreHttp)).toMatchObject([{ method: 'PUT', path: '/api/prompts/summary' }])
  })

  it('percent-encodes a name in the path', async () => {
    const { coreHttp } = await show([prompt('rezumă')])
    fireEvent.click(await screen.findByRole('button', { name: /^rezumă/ }))
    type('Text', 'other')

    press('Save')

    await waitFor(() =>
      expect(coreWrites(coreHttp)).toMatchObject([{ method: 'PUT', path: '/api/prompts/rezum%C4%83' }])
    )
  })

  it('counts a persona of 4,001 characters as too long', async () => {
    await show([])
    press('New persona')
    type('Name', 'tutor')

    type('Instructions', 'a'.repeat(4001))

    expect(field('Instructions')).toHaveAccessibleDescription('4,001 of 4,000 characters')
    expect(field('Instructions')).toHaveAttribute('aria-invalid', 'true')
    expect(button('Save')).toBeDisabled()
  })

  it('lets a persona of 4,000 emoji be saved', async () => {
    const { coreHttp } = await show([])
    press('New persona')
    type('Name', 'tutor')
    type('Instructions', '😀'.repeat(4000))
    expect(field('Instructions')).toHaveAttribute('aria-invalid', 'false')

    press('Save')

    await waitFor(() => expect(coreWrites(coreHttp)).toHaveLength(1))
  })

  it('lets a prompt have more than a persona', async () => {
    await show([])
    press('New prompt')
    type('Name', 'long')

    type('Text', 'a'.repeat(20_000))
    expect(button('Save')).toBeEnabled()
    type('Text', 'a'.repeat(20_001))

    expect(field('Text')).toHaveAccessibleDescription('20,001 of 20,000 characters')
    expect(button('Save')).toBeDisabled()
  })

  it('makes the file again with POST when it went before the PUT', async () => {
    const { coreHttp } = await show([prompt('summary')])
    coreHttp.respond('PUT', '/api/prompts/summary', () => ({
      status: 404,
      body: { error: 'prompt_not_found', message: 'No prompt with that name.' }
    }))
    fireEvent.click(await screen.findByRole('button', { name: /^summary/ }))
    type('Text', 'other')

    press('Save')

    await waitFor(() => expect(row('summary')).toHaveFocus())
    expect(coreWrites(coreHttp).map(({ method }) => method)).toEqual(['PUT', 'POST'])
  })

  it('has read-only fields and both buttons off while it saves', async () => {
    await show([])
    press('New prompt')
    type('Name', 'summary')
    type('Text', 'text')
    const release = holdWrites()

    press('Save')

    for (const name of ['Name', 'Description', 'Text']) expect(field(name)).toHaveAttribute('readonly')
    expect(button('Save')).toBeDisabled()
    expect(button('Cancel')).toBeDisabled()
    release()
    await waitFor(() => expect(inList()).toBe(true))
  })

  it('moves nothing when a save succeeds after the user left', async () => {
    const { coreHttp } = await show([])
    press('New prompt')
    type('Name', 'summary')
    type('Text', 'text')
    const release = holdWrites()
    press('Save')

    section('General')
    release()

    await waitFor(() => expect(coreWrites(coreHttp)).toHaveLength(1))
    await later()
    expect(title()).toBe('General')
    section('Prompts')
    fireEvent.click(await screen.findByRole('button', { name: 'New prompt' }))
    expect(field('Name')).toHaveValue('')
  })

  it('keeps the draft when a save fails after the user left', async () => {
    const { coreHttp } = await show([])
    coreHttp.respond('POST', '/api/prompts', () => ({ status: 500, body: undefined }))
    press('New prompt')
    type('Name', 'summary')
    type('Text', 'text')
    const release = holdWrites()
    press('Save')

    section('General')
    release()
    await later()

    expect(title()).toBe('General')
    section('Prompts')
    fireEvent.click(await screen.findByRole('button', { name: 'New prompt' }))
    expect(field('Name')).toHaveValue('summary')
  })

  it.each([
    ['prompt_exists', 409, 'There is already a prompt or persona with this name.'],
    ['bad_prompt', 400, 'Windows keeps this name for itself.']
  ])("shows core's text under Name for %s", async (error, status, message) => {
    const { coreHttp } = await show([])
    coreHttp.respond('POST', '/api/prompts', () => ({ status, body: { error, message } }))
    press('New prompt')
    type('Name', 'summary')
    type('Text', 'text')
    button('Save').focus()

    press('Save')

    expect(await screen.findByRole('alert')).toHaveTextContent(message)
    expect(field('Name')).toHaveAccessibleDescription(message)
    expect(field('Name')).toHaveAttribute('aria-invalid', 'true')
    expect(field('Name')).toHaveFocus()
    type('Name', 'summary-2')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(field('Name')).toHaveAttribute('aria-invalid', 'false')
  })

  it("says it couldn't save for any other failure, until the next edit", async () => {
    const { coreHttp } = await show([])
    coreHttp.respond('POST', '/api/prompts', () => ({
      status: 500,
      body: { error: 'internal', message: 'boom' }
    }))
    press('New prompt')
    type('Name', 'summary')
    type('Text', 'text')

    press('Save')

    expect(await screen.findByRole('alert')).toHaveTextContent("Couldn't save. Try again.")
    expect(field('Name')).toHaveAttribute('aria-invalid', 'false')
    expect(field('Text')).toHaveValue('text')
    type('Text', 'more')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('shows the new text of a file that changed, without a draft', async () => {
    const { files } = await show([prompt('summary')])
    fireEvent.click(await screen.findByRole('button', { name: /^summary/ }))

    files([prompt('summary', { body: 'written elsewhere' })])
    windowFocused()

    await waitFor(() => expect(field('Text')).toHaveValue('written elsewhere'))
    expect(button('Save')).toBeDisabled()
  })

  it('keeps the draft over a file that changed, and Save writes over it', async () => {
    const { files, coreHttp } = await show([prompt('summary')])
    fireEvent.click(await screen.findByRole('button', { name: /^summary/ }))
    type('Text', 'mine')

    files([prompt('summary', { body: 'written elsewhere' })])
    windowFocused()
    await later()

    expect(field('Text')).toHaveValue('mine')
    press('Save')
    await waitFor(() =>
      expect(coreWrites(coreHttp)).toMatchObject([{ method: 'PUT', body: { body: 'mine' } }])
    )
  })

  it.each([
    ['goes away', []],
    ['gets a problem', [prompt('summary', { body: '', problem: { message: 'Broken.' } })]]
  ])('returns to the lists when the file %s and there is no draft', async (_name, next) => {
    const { files } = await show([prompt('summary')])
    fireEvent.click(await screen.findByRole('button', { name: /^summary/ }))

    files(next)
    windowFocused()

    await waitFor(() => expect(inList()).toBe(true))
    expect(title()).toBe('Prompts')
  })

  it('stays when the file goes and there is a draft; Save makes it again', async () => {
    const { files, coreHttp } = await show([prompt('summary')])
    fireEvent.click(await screen.findByRole('button', { name: /^summary/ }))
    type('Text', 'mine')

    files([])
    windowFocused()
    await later()

    expect(field('Text')).toHaveValue('mine')
    press('Save')
    await waitFor(() => expect(coreWrites(coreHttp)).toMatchObject([{ method: 'POST' }]))
    await waitFor(() => expect(row('summary')).toHaveFocus())
  })

  it("stays when the file gets a problem, and shows core's text on Save", async () => {
    const { files, coreHttp } = await show([prompt('summary')])
    fireEvent.click(await screen.findByRole('button', { name: /^summary/ }))
    type('Text', 'mine')
    coreHttp.respond('PUT', '/api/prompts/summary', () => ({
      status: 400,
      body: { error: 'bad_prompt', message: 'Fix the file first: Broken.' }
    }))

    files([prompt('summary', { body: '', problem: { message: 'Broken.' } })])
    windowFocused()
    await later()

    expect(field('Text')).toHaveValue('mine')
    press('Save')
    expect(await screen.findByRole('alert')).toHaveTextContent('Fix the file first: Broken.')
  })

  it("keeps a row for a draft whose file is gone, at its name's place", async () => {
    const { files } = await show([prompt('a'), prompt('m'), prompt('z')])
    fireEvent.click(await screen.findByRole('button', { name: /^m/ }))
    type('Text', 'mine')
    press('Back to Prompts')

    files([prompt('a'), prompt('z')])
    windowFocused()
    await later()

    const rows = within(screen.getAllByRole('list')[0]!).getAllByRole('button')
    expect(rows.map((item) => item.textContent)).toEqual([
      'aa description',
      'mm descriptionNot saved yet',
      'zz description'
    ])
    fireEvent.click(rows[1]!)
    expect(field('Text')).toHaveValue('mine')
    press('Cancel')
    await waitFor(() => expect(button('New prompt')).toHaveFocus())
  })

  it('saves with Ctrl+S, which never reaches Chromium', async () => {
    const { coreHttp } = await show([])
    press('New prompt')

    // Off: nothing happens, but the key is still taken.
    expect(fireEvent.keyDown(field('Name'), { key: 's', ctrlKey: true })).toBe(false)
    type('Name', 'summary')
    type('Text', 'text')
    expect(fireEvent.keyDown(field('Text'), { key: 's', ctrlKey: true })).toBe(false)

    await waitFor(() => expect(inList()).toBe(true))
    expect(coreWrites(coreHttp)).toHaveLength(1)
  })

  it('does not save with Ctrl+S while composing, nor with Enter in a field', async () => {
    const { coreHttp } = await show([])
    press('New prompt')
    type('Name', 'summary')
    type('Text', 'text')

    fireEvent.keyDown(field('Name'), { key: 's', ctrlKey: true, isComposing: true })
    fireEvent.keyDown(field('Name'), { key: 'Enter' })
    fireEvent.keyDown(field('Description'), { key: 'Enter' })
    await later()

    expect(coreWrites(coreHttp)).toEqual([])
    expect(field('Name')).toHaveValue('summary')
  })
})

describe('deleting from the editor', () => {
  /** Core's answer to a DELETE: the file is gone from the next list. */
  const deleted = (shown: Awaited<ReturnType<typeof show>>, name: string, left: PromptItem[]): void => {
    shown.coreHttp.respond('DELETE', `/api/prompts/${name}`, () => {
      shown.files(left)
      return { status: 204 }
    })
  }
  const open = async (name: string): Promise<void> => {
    fireEvent.click(await screen.findByRole('button', { name: new RegExp(`^${name}`) }))
  }

  it.each([
    [false, 'Move “summary” to the Recycle Bin?'],
    [true, 'Move “summary” to the Recycle Bin? Chats that use it go on without it.']
  ])(
    'asks in the footer, focused on Keep, which gives it back to Delete… (persona: %s)',
    async (persona, question) => {
      const { coreHttp } = await show([prompt('summary', { persona })])
      await open('summary')

      press('Delete…')

      const asked = screen.getByRole('alert')
      expect(asked.querySelector('p')).toHaveTextContent(question)
      expect(button('Keep')).toHaveFocus()
      expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument()
      press('Keep')
      expect(button('Delete…')).toHaveFocus()
      expect(button('Save')).toBeInTheDocument()
      expect(coreWrites(coreHttp)).toEqual([])
    }
  )

  it('has no Delete… for a new one, nor for a draft whose file is gone', async () => {
    const { files } = await show([prompt('summary')])
    press('New prompt')
    expect(screen.queryByRole('button', { name: 'Delete…' })).not.toBeInTheDocument()
    press('Back to Prompts')
    await open('summary')
    type('Text', 'mine')

    files([])
    windowFocused()

    await waitFor(() => expect(screen.queryByRole('button', { name: 'Delete…' })).not.toBeInTheDocument())
  })

  it.each([
    ['the next row of its group', 'b', /^c/],
    ['else the previous one', 'c', /^b/],
    ['else the group’s New', 'only', 'New persona']
  ])('leads to the lists with the focus on %s', async (_name, name, focused) => {
    const all = [prompt('b'), prompt('c'), prompt('only', { persona: true })]
    const shown = await show(all)
    const { coreHttp } = shown
    deleted(
      shown,
      name,
      all.filter((item) => item.name !== name)
    )
    await open(name)
    type(name === 'only' ? 'Instructions' : 'Text', 'a draft that goes')

    press('Delete…')
    press('Move to Recycle Bin')

    await waitFor(() => expect(button(focused)).toHaveFocus())
    expect(screen.queryByRole('button', { name: new RegExp(`^${name} `) })).not.toBeInTheDocument()
    expect(screen.queryByText('Not saved yet')).not.toBeInTheDocument()
    expect(coreWrites(coreHttp)).toEqual([
      { method: 'DELETE', path: `/api/prompts/${name}`, body: undefined }
    ])
  })

  it('takes a file that is gone already as deleted', async () => {
    const { coreHttp } = await show([prompt('summary')])
    coreHttp.respond('DELETE', '/api/prompts/summary', () => ({
      status: 404,
      body: { error: 'prompt_not_found', message: 'No prompt with that name.' }
    }))
    await open('summary')

    press('Delete…')
    press('Move to Recycle Bin')

    await waitFor(() => expect(button('New prompt')).toHaveFocus())
  })

  it('shows why it could not, where a failed save says so', async () => {
    const { coreHttp } = await show([prompt('summary')])
    const message = "The prompt couldn't be moved to the Recycle Bin."
    coreHttp.respond('DELETE', '/api/prompts/summary', () => ({
      status: 500,
      body: { error: 'trash_failed', message }
    }))
    await open('summary')

    press('Delete…')
    press('Move to Recycle Bin')

    expect(await screen.findByText(message)).toHaveAttribute('role', 'alert')
    expect(title()).toBe('summary')
    expect(button('Delete…')).toBeInTheDocument()
    type('Text', 'other')
    expect(screen.queryByText(message)).not.toBeInTheDocument()
  })
})
