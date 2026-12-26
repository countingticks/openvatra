// @vitest-environment node
import { describe, expect, it, vi } from 'vitest'
import { createDataClient, type DataClient } from '../../../src/main/core/dataClient'

type Request = (path: string, init?: RequestInit) => Promise<Response>

const json = (body: unknown, status: number): Response =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

const path = 'C:\\Users\\ana\\Documents\\OpenVatra-backup.zip'

const withPath: [string, string, (data: DataClient) => Promise<void>][] = [
  ['backup', '/api/data/backup', (data) => data.backup(path)],
  ['import', '/api/data/import', (data) => data.import(path)],
  ['restore', '/api/data/restore', (data) => data.restore(path)]
]
const withoutPath: typeof withPath = [
  ['confirmRestore', '/api/data/restore/confirm', (data) => data.confirmRestore()],
  ['undoRestore', '/api/data/restore/undo', (data) => data.undoRestore()]
]

describe('the data client', () => {
  it.each(withPath)(
    '%s posts the path to %s, and is done once core has started',
    async (_name, route, call) => {
      const request = vi.fn<Request>(async () => json({ status: 'started' }, 202))

      await expect(call(createDataClient(request))).resolves.toBeUndefined()
      expect(request).toHaveBeenCalledExactlyOnceWith(route, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ path })
      })
    }
  )

  it.each(withoutPath)('%s is a post to %s without a body', async (_name, route, call) => {
    const request = vi.fn<Request>(async () => new Response(null, { status: 204 }))

    await expect(call(createDataClient(request))).resolves.toBeUndefined()
    expect(request).toHaveBeenCalledExactlyOnceWith(route, { method: 'POST' })
  })

  it.each([...withPath, ...withoutPath])("%s rejects with core's sentence and code", async (_n, _r, call) => {
    const data = createDataClient(async () => json({ error: 'data_busy', message: 'Wait for it.' }, 409))

    await expect(call(data)).rejects.toMatchObject({ message: 'Wait for it.', code: 'data_busy' })
  })

  it.each([
    ['no JSON', new Response('oops', { status: 500 })],
    ['a code that is none', json({ error: `no ${path}` }, 500)]
  ])('gives the status as the code of an answer with %s', async (_name, response) => {
    const data = createDataClient(async () => response)

    await expect(data.backup(path)).rejects.toMatchObject({
      message: 'core answered with HTTP 500',
      code: 'HTTP 500'
    })
  })
})
