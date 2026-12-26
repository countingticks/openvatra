import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { PromptItem } from '@app/core/generated'
import { Shell } from '@app/shell/Shell'
import { settingsOpened } from '@app/store/uiSlice'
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
// The dialog's own section is named Prompts too, so groups are looked up inside its body.
const body = (): HTMLElement => within(dialog()).getByRole('region', { name: 'Settings body' })
const group = (name: string): HTMLElement => within(body()).getByRole('region', { name })

async function show(prompts: PromptItem[]): Promise<ReturnType<typeof renderWithStore>> {
  const shown = renderWithStore(<Shell />)
  shown.coreHttp.answer('/api/prompts', { prompts })
  act(() => void shown.store.dispatch(settingsOpened({ section: 'prompts' })))
  await screen.findByRole('dialog', { name: 'Settings' })
  return shown
}

describe('Settings › Prompts', () => {
  it('lists prompts and personas in their groups', async () => {
    await show([prompt('summary'), prompt('tutor', { persona: true }), prompt('weekly')])

    await screen.findByRole('button', { name: 'New prompt' })
    const rows = (name: string): string[] =>
      within(group(name))
        .getAllByRole('listitem')
        .map((row) => row.textContent ?? '')
    expect(rows('Prompts')).toEqual(['summarysummary description', 'weeklyweekly description'])
    expect(rows('Personas')).toEqual(['tutortutor description'])
    expect(group('Prompts')).toHaveTextContent('Type / in the message box to use one')
    expect(group('Personas')).toHaveTextContent('Instructions a chat can take, chosen in the model menu')
    expect(within(group('Prompts')).getByRole('button', { name: 'New prompt' })).toBeInTheDocument()
    expect(within(group('Personas')).getByRole('button', { name: 'New persona' })).toBeInTheDocument()
    expect(group('Files')).toHaveTextContent(
      'Each prompt is a Markdown file that other editors can change too'
    )
  })

  it('says when a group is empty', async () => {
    await show([])

    expect(await screen.findByText('No prompts yet')).toBeInTheDocument()
    expect(screen.getByText('No personas yet')).toBeInTheDocument()
  })

  it.each([
    [
      'with its line',
      { message: 'This line isn\'t "key: value".', line: 3 },
      'Line 3: This line isn\'t "key: value".'
    ],
    ['without a line', { message: 'The file is too large.' }, 'The file is too large.']
  ])("shows a file's problem %s", async (_name, problem, text) => {
    await show([prompt('broken', { problem, body: '', description: '' })])

    const reason = await screen.findByText(text)
    expect(reason).toHaveAttribute('title', text)
    expect(within(group('Prompts')).getByText('broken')).toBeInTheDocument()
    expect(within(group('Prompts')).queryByRole('button', { name: /broken/ })).not.toBeInTheDocument()
  })

  it('says it could not load, and loads on Try again', async () => {
    const { coreHttp, store } = renderWithStore(<Shell />)
    coreHttp.answer('/api/prompts', { error: 'internal', message: 'no' }, { status: 500 })
    act(() => void store.dispatch(settingsOpened({ section: 'prompts' })))

    expect(await screen.findByText("Prompts couldn't be loaded")).toBeInTheDocument()
    expect(group('Files')).toBeInTheDocument()
    expect(within(body()).queryByRole('region', { name: 'Prompts' })).not.toBeInTheDocument()

    coreHttp.answer('/api/prompts', { prompts: [prompt('summary')] })
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))

    expect(await screen.findByRole('button', { name: /^summary/ })).toBeInTheDocument()
    expect(screen.queryByText("Prompts couldn't be loaded")).not.toBeInTheDocument()
  })

  it('opens the folder, and says when it could not', async () => {
    const { openFolder } = await show([])
    const open = await screen.findByRole('button', { name: 'Open the prompts folder' })

    fireEvent.click(open)
    expect(openFolder).toHaveBeenCalledWith('prompts')

    openFolder.mockRejectedValue(new Error('The folder could not be opened'))
    fireEvent.click(open)
    expect(await screen.findByRole('alert')).toHaveTextContent('That folder could not be opened.')
  })

  it('reads the list again when the window gets the focus', async () => {
    const { coreHttp } = await show([prompt('summary')])
    await screen.findByRole('button', { name: /^summary/ })

    coreHttp.answer('/api/prompts', { prompts: [prompt('summary'), prompt('written-elsewhere')] })
    act(() => void window.dispatchEvent(new Event('focus')))

    await waitFor(() =>
      expect(screen.getByRole('button', { name: /^written-elsewhere/ })).toBeInTheDocument()
    )
  })

  const broken = (name: string, over: Partial<PromptItem> = {}): PromptItem =>
    prompt(name, { body: '', description: '', problem: { message: 'Broken.' }, ...over })
  const press = (name: string): void => {
    fireEvent.click(screen.getByRole('button', { name }))
  }

  it('asks under a row with a problem, and Keep gives the focus back to Delete…', async () => {
    const { coreHttp } = await show([broken('notes')])
    await screen.findByText('Broken.')

    press('Delete…')

    expect(screen.getByRole('alert')).toHaveTextContent('Move “notes” to the Recycle Bin?')
    expect(screen.getByRole('button', { name: 'Keep' })).toHaveFocus()
    press('Keep')
    expect(screen.getByRole('button', { name: 'Delete…' })).toHaveFocus()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(coreWrites(coreHttp)).toEqual([])
  })

  it('deletes a file with a space and a capital by the name core gave, and focuses the next row', async () => {
    const { coreHttp } = await show([broken('meeting notes'), prompt('summary')])
    coreHttp.respond('DELETE', '/api/prompts/meeting%20notes', () => {
      coreHttp.answer('/api/prompts', { prompts: [prompt('summary')] })
      return { status: 204 }
    })
    await screen.findByText('Broken.')

    press('Delete…')
    press('Move to Recycle Bin')

    await waitFor(() => expect(screen.getByRole('button', { name: /^summary/ })).toHaveFocus())
    expect(screen.queryByText('meeting notes')).not.toBeInTheDocument()
    expect(coreWrites(coreHttp)).toMatchObject([{ method: 'DELETE', path: '/api/prompts/meeting%20notes' }])
  })

  it('shows why a row could not be deleted, under it', async () => {
    const { coreHttp } = await show([broken('notes')])
    const message = "The prompt couldn't be moved to the Recycle Bin."
    coreHttp.respond('DELETE', '/api/prompts/notes', () => ({
      status: 500,
      body: { error: 'trash_failed', message }
    }))
    await screen.findByText('Broken.')

    press('Delete…')
    press('Move to Recycle Bin')

    expect(await screen.findByText(message)).toHaveAttribute('role', 'alert')
    expect(screen.getByText('Broken.')).toBeInTheDocument()
  })
})
