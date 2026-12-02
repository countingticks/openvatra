import { waitFor } from '@testing-library/react'
import { Blob as NodeBlob } from 'node:buffer'
import { createElement } from 'react'
import { describe, expect, it } from 'vitest'
import { attachmentsApi } from '@app/core/attachments'
import { renderWithStore } from '../../renderWithStore'

const answer = { id: 'a1', kind: 'text', mime: 'text/plain', name: 'notes.txt', size: 5, tokens: 2 }

async function ready(): Promise<ReturnType<typeof renderWithStore>> {
  const rendered = renderWithStore(createElement('div'))
  await waitFor(() => expect(rendered.store.getState().coreConnection).not.toBeNull())
  return rendered
}

describe('uploadAttachment', () => {
  it('sends the chat id and resolves to the answer of core', async () => {
    const { store, coreHttp } = await ready()
    coreHttp.respond('POST', '/api/attachments', () => ({ status: 201, body: answer }))
    const result = await store
      .dispatch(
        attachmentsApi.endpoints.uploadAttachment.initiate({
          file: new Blob(['hello']),
          name: 'notes.txt',
          chatId: 'c1'
        })
      )
      .unwrap()
    expect(result).toEqual(answer)
    const sent = coreHttp.requests.filter((r) => r.method === 'POST')
    expect(sent).toHaveLength(1)
    expect(sent[0].body).toEqual({ chatId: 'c1' })
  })

  it('sends no chat id field without a chat', async () => {
    const { store, coreHttp } = await ready()
    coreHttp.respond('POST', '/api/attachments', () => ({ status: 201, body: answer }))
    await store
      .dispatch(
        attachmentsApi.endpoints.uploadAttachment.initiate({ file: new Blob(['hello']), name: 'notes.txt' })
      )
      .unwrap()
    expect(coreHttp.requests.find((r) => r.method === 'POST')?.body).toEqual({})
  })

  it('rejects with the body of core on a 415', async () => {
    const { store, coreHttp } = await ready()
    const body = { error: 'unsupported_type', message: "This file type can't be attached." }
    coreHttp.respond('POST', '/api/attachments', () => ({ status: 415, body }))
    await expect(
      store
        .dispatch(
          attachmentsApi.endpoints.uploadAttachment.initiate({ file: new Blob(['x']), name: 'a.png' })
        )
        .unwrap()
    ).rejects.toEqual({ status: 415, data: body })
  })
})

describe('attachmentText', () => {
  it('returns the body text of the content route', async () => {
    const { store, coreHttp } = await ready()
    coreHttp.respond('GET', '/api/attachments/a1/content', () => ({ status: 200, body: '# Notes\nhello' }))
    const result = await store
      .dispatch(attachmentsApi.endpoints.attachmentText.initiate({ id: 'a1' }))
      .unwrap()
    expect(result).toBe('# Notes\nhello')
  })
})

describe('attachmentImage', () => {
  it.each([
    [true, '/api/attachments/a1/content?thumb=1'],
    [false, '/api/attachments/a1/content']
  ])('with thumb %s asks %s and resolves to a data URL', async (thumb, path) => {
    const { store, coreHttp } = await ready()
    coreHttp.respond('GET', '/api/attachments/a1/content', () => ({
      status: 200,
      body: new NodeBlob(['png!'], { type: 'image/png' })
    }))
    const result = await store
      .dispatch(attachmentsApi.endpoints.attachmentImage.initiate({ id: 'a1', thumb }))
      .unwrap()
    expect(result).toBe(`data:image/png;base64,${btoa('png!')}`)
    const asked = coreHttp.requests.find((r) => r.method === 'GET' && r.url.includes('/content'))
    expect(asked && new URL(asked.url).pathname + new URL(asked.url).search).toBe(path)
  })
})
