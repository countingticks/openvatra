import { fireEvent, screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { ChatSection } from '@app/features/settings/ChatSection'
import { coreWrites } from '../../../fakeCoreHttp'
import { exampleConnection, renderWithStore } from '../../../renderWithStore'

const ready = { status: 'ready', port: 53121, version: '1', connection: exampleConnection } as const
const path = '/api/config/chat'
const lastOptions = { thinking: false, effort: 'high', preset: 'precise' }

function show(instructions = 'Answer in Romanian'): ReturnType<typeof renderWithStore> {
  const rendered = renderWithStore(<ChatSection />, {}, { coreState: ready })
  rendered.coreHttp.setConfig('chat', {
    rev: 3,
    value: { lastModel: 'tiny', instructions, lastOptions }
  })
  return rendered
}

const field = (): Promise<HTMLElement> => screen.findByRole('textbox', { name: 'Instructions' })

async function edit(text: string): Promise<void> {
  const box = await field()
  await waitFor(() => expect(box).toHaveValue('Answer in Romanian'))
  fireEvent.focus(box)
  fireEvent.change(box, { target: { value: text } })
  fireEvent.blur(box)
}

const puts = (http: ReturnType<typeof renderWithStore>['coreHttp']): unknown[] =>
  coreWrites(http)
    .filter((write) => write.method === 'PUT' && write.path === path)
    .map((write) => write.body)

describe('ChatSection', () => {
  it('shows the stored instructions and saves an edit with the last rev, the rest as stored', async () => {
    const { coreHttp } = show()

    await edit('Answer in Romanian, briefly')

    await waitFor(() =>
      expect(puts(coreHttp)).toEqual([
        {
          rev: 3,
          value: { lastModel: 'tiny', instructions: 'Answer in Romanian, briefly', lastOptions }
        }
      ])
    )
    expect(screen.getByText('Added to every chat')).toBeInTheDocument()
  })

  it('on a 409 config_conflict, retries once on top of the newer value', async () => {
    const { coreHttp } = show()
    let calls = 0
    coreHttp.respond('PUT', path, (request) => {
      calls++
      if (calls === 1) {
        return {
          status: 409,
          body: {
            error: 'config_conflict',
            message: 'the section changed since it was read',
            current: { rev: 7, value: { lastModel: 'big', instructions: 'Old', lastOptions: null } }
          }
        }
      }
      return { body: { rev: 8, value: (request.body as { value: unknown }).value } }
    })

    await edit('New')

    await waitFor(() =>
      expect(puts(coreHttp)).toEqual([
        { rev: 3, value: { lastModel: 'tiny', instructions: 'New', lastOptions } },
        { rev: 7, value: { lastModel: 'big', instructions: 'New', lastOptions: null } }
      ])
    )
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('shows a message when core refuses the change', async () => {
    const { coreHttp } = show()
    coreHttp.respond('PUT', path, () => ({
      status: 400,
      body: { error: 'invalid_settings', message: 'too long' }
    }))

    await edit('New')

    expect(await screen.findByRole('alert')).toHaveTextContent("Couldn't save. Try again.")
  })
})
