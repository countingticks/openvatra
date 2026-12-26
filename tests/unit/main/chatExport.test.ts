// @vitest-environment node
import { describe, expect, it, vi } from 'vitest'
import { createChatExport, exportFileName } from '../../../src/main/core/chatExport'

type Request = (path: string, init?: RequestInit) => Promise<Response>

const json = (body: unknown, status = 200): Response =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

describe('chat export', () => {
  it('names the file after the title', async () => {
    const request = vi.fn<Request>(async () => json({ seq: 4, chat: { id: 'c 1', title: 'Trip to Cluj' } }))

    expect(await createChatExport(request).fileName('c 1')).toBe('Trip to Cluj.md')
    expect(request.mock.calls.map(([path]) => path)).toEqual(['/api/chats/c%201'])
  })

  it.each([
    ['md', '# Trip to Cluj\n'],
    ['json', '{\n  "version": 1\n}']
  ] as const)('reads the chat as %s', async (format, text) => {
    const request = vi.fn<Request>(async () => new Response(text))

    expect(await createChatExport(request).read('c 1', format)).toBe(text)
    expect(request.mock.calls.map(([path]) => path)).toEqual([`/api/chats/c%201/export?format=${format}`])
  })

  it("rejects with core's message when core doesn't know the chat", async () => {
    const request = vi.fn<Request>(async () =>
      json({ error: 'chat_not_found', message: 'no such chat' }, 404)
    )

    await expect(createChatExport(request).fileName('c1')).rejects.toThrow('no such chat')
    await expect(createChatExport(request).read('c1', 'json')).rejects.toThrow('no such chat')
  })
})

describe('exportFileName', () => {
  it.each([
    ['Trip: Cluj/Napoca?', 'Trip Cluj Napoca.md'],
    ['con', 'Chat.md'],
    ['...', 'Chat.md'],
    ['a'.repeat(300), `${'a'.repeat(100)}.md`],
    // Windows would take a name's own ending for the type, and write the text into "setup.exe".
    ['Explain setup.exe', 'Explain setup.exe.md']
  ])('%s → %s', (title, fileName) => {
    expect(exportFileName(title)).toBe(fileName)
  })
})
