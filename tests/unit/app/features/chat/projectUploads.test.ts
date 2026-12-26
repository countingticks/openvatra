import { webcrypto } from 'node:crypto'
import { act, waitFor } from '@testing-library/react'
import { createElement, useEffect, useState } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { coreApi } from '@app/core/coreApi'
import { useListProjectFilesQuery, type Event, type ProjectFile } from '@app/core/generated'
import { selectProjectUploads, useProjectUploads } from '@app/features/chat/projectUploads'
import { selectSched } from '@app/features/runs'
import { fakePdfjs } from '../../../fakePdfjs'
import { useNodeUploads } from '../../../nodeUploads'
import { renderWithStore } from '../../../renderWithStore'

const pdfjs = vi.hoisted(() => ({ current: null as unknown as ReturnType<typeof fakePdfjs> }))
vi.mock('pdfjs-dist', () => ({
  GlobalWorkerOptions: {},
  get PDFWorker() {
    return pdfjs.current.module.PDFWorker
  },
  getDocument: (params: unknown) => pdfjs.current.module.getDocument(params)
}))

const MB = 1024 * 1024
const projectFile = (id: string, name: string, index?: ProjectFile['index']): ProjectFile => ({
  id,
  name,
  kind: 'text',
  mime: 'text/plain',
  size: 5,
  tokens: 2,
  ...(index && { index })
})
const textFile = (name: string, size?: number): File => {
  const file = new File(['hello'], name)
  if (size !== undefined) Object.defineProperty(file, 'size', { value: size })
  return file
}

/** A promise the test opens. */
function gate(): { opened: Promise<void>; open(): void } {
  const { promise, resolve } = Promise.withResolvers<void>()
  return { opened: promise, open: resolve }
}

/** The next PDFs are one page long and open only when the test says so. */
function heldPdfs(): { open(): void } {
  pdfjs.current.next([[{ str: 'first page of the paper, long enough', hasEOL: false }]])
  const { getDocument } = pdfjs.current.module
  const held = gate()
  pdfjs.current.module.getDocument = (params) => {
    const task = getDocument(params) as { promise: Promise<unknown> }
    return { ...task, promise: held.opened.then(() => task.promise) }
  }
  return held
}

let projects = 0

interface Connected extends ReturnType<typeof renderWithStore> {
  id: string
  /** Of the project's files in core. */
  path: string
  list(): ProjectFile[] | undefined
  add(...picked: File[]): void
  dismiss(name: string): void
  /** What the rows of the uploads say. */
  rows(): string[]
  fileNames(): string[] | undefined
  posted(): string[]
  removed(): string[]
  /** Holds core's answers to a method on the files until the returned gate opens. */
  hold(method: 'GET' | 'POST'): { open(): void }
  push(type: string, data: object): void
  leave(): void
  comeBack(): void
}

/** The page of a project of its own, and a core that keeps its files. */
async function connect(
  start: ProjectFile[] = [],
  { maxFiles = 50 }: { maxFiles?: number } = {}
): Promise<Connected> {
  const id = `p${++projects}`
  const path = `/api/projects/${id}/files`
  let files = start
  let added = 0
  let uploads: ReturnType<typeof useProjectUploads> | undefined
  const Page = (): null => {
    const current = useProjectUploads(id)
    useListProjectFilesQuery({ id })
    useEffect(() => {
      uploads = current
    })
    return null
  }
  let setOpen: (open: boolean) => void = () => {}
  const App = (): React.JSX.Element | null => {
    const [open, set] = useState(false)
    useEffect(() => {
      setOpen = set
    }, [])
    return open ? createElement(Page) : null
  }
  const rendered = renderWithStore(createElement(App))
  const { coreHttp, store } = rendered
  coreHttp.respond('GET', path, () => ({ body: { files, maxFiles, maxTokens: 3_000_000 } }))
  coreHttp.respond('POST', path, (request) => {
    const file = projectFile(`f${++added}`, request.files[0].filename)
    files = [file, ...files]
    coreHttp.answer(`${path}/${file.id}`, undefined, { method: 'DELETE', status: 204 })
    return { status: 201, body: file }
  })
  // Holds the answers to a method on the files until the gate opens; the request is seen by core before that.
  const holds = new Map<string, Promise<void>>()
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    const answer = await coreHttp.fetch(input, init)
    if (input instanceof Request && new URL(input.url).pathname === path) await holds.get(input.method)
    return answer
  })
  await waitFor(() => expect(coreHttp.openStreams()).toBe(1))

  const list = (): ProjectFile[] | undefined =>
    coreApi.endpoints.listProjectFiles.select({ id })(store.getState()).data?.files
  act(() => setOpen(true))
  await waitFor(() => expect(list()).toBeDefined())
  return {
    ...rendered,
    id,
    path,
    list,
    add: (...picked: File[]) => act(() => uploads?.add(picked)),
    dismiss: (name: string) =>
      act(() => {
        const upload = selectProjectUploads(store.getState(), id).find((item) => item.name === name)
        if (upload) uploads?.dismiss(upload.key)
      }),
    rows: () =>
      selectProjectUploads(store.getState(), id).map(
        ({ name, note, error }) => `${name}: ${error ?? note ?? 'Reading…'}`
      ),
    fileNames: () => list()?.map(({ name }) => name),
    posted: () =>
      coreHttp.requests
        .filter((request) => request.method === 'POST' && request.url.endsWith(path))
        .map((request) => request.files[0].filename),
    removed: () =>
      coreHttp.requests
        .filter((request) => request.method === 'DELETE' && request.url.includes(path))
        .map((request) => new URL(request.url).pathname),
    hold: (method: 'GET' | 'POST') => {
      const held = gate()
      holds.set(method, held.opened)
      return held
    },
    push: (type: string, data: object) =>
      act(() => coreHttp.push({ data: { type, stream: 'system', v: 1, time: 0, data } as Event })),
    leave: () => act(() => setOpen(false)),
    comeBack: () => act(() => setOpen(true))
  }
}

describe('useProjectUploads', () => {
  useNodeUploads()
  beforeEach(() => {
    vi.stubGlobal('crypto', webcrypto)
    pdfjs.current = fakePdfjs()
  })

  it('uploads the files one after another in the order they were added, and links each to its place', async () => {
    const { add, rows, fileNames, posted, hold, platform } = await connect()
    const held = hold('POST')
    const [a, b, c] = [textFile('a.txt'), textFile('b.txt'), textFile('c.txt')]

    add(a, b)
    add(c)
    await waitFor(() => expect(posted()).toEqual(['a.txt']))
    expect(rows()).toEqual(['a.txt: Reading…', 'b.txt: Reading…', 'c.txt: Reading…'])
    held.open()

    await waitFor(() => expect(rows()).toEqual([]))
    expect(posted()).toEqual(['a.txt', 'b.txt', 'c.txt'])
    expect(fileNames()).toEqual(['c.txt', 'b.txt', 'a.txt'])
    await waitFor(() => expect(platform.files.linkSource).toHaveBeenCalledTimes(3))
    expect(platform.files.linkSource.mock.calls.map(([id, file]) => [id, file])).toEqual([
      ['f1', a],
      ['f2', b],
      ['f3', c]
    ])
  })

  it('has every file once on the page, from the moment it is added', async () => {
    const { add, rows, id, list, store } = await connect([projectFile('old', 'old.txt')])
    const shown = new Set<string>()
    add(textFile('a.txt'))
    store.subscribe(() => {
      const coming = selectProjectUploads(store.getState(), id).map(({ name }) => name)
      shown.add([...coming, ...(list() ?? []).map(({ name }) => name)].join(' '))
    })

    await waitFor(() => expect(rows()).toEqual([]))
    expect([...shown]).toEqual(['a.txt old.txt'])
  })

  it('says why a file is refused before anything is read or sent', async () => {
    const { add, rows, posted } = await connect(
      [projectFile('f0', 'Notes.txt'), projectFile('f9', 'b.txt')],
      {
        maxFiles: 3
      }
    )
    const pdf = heldPdfs()

    add(
      textFile('photo.PNG', 30 * MB),
      textFile('notes.TXT', 21 * MB),
      textFile('huge.pdf', 101 * MB),
      textFile('notes.TXT'),
      new File(['%PDF-1.4'], 'paper.pdf'),
      textFile('Paper.pdf'),
      textFile('c.txt')
    )

    expect(rows()).toEqual([
      "photo.PNG: Images can't be added to a project.",
      'notes.TXT: This file is too large to attach (at most 20 MB).',
      'huge.pdf: This PDF is too large to attach (at most 100 MB).',
      'notes.TXT: This project already has a file with this name. Remove it first.',
      'paper.pdf: Reading…',
      'Paper.pdf: This project already has a file with this name. Remove it first.',
      'c.txt: A project can have at most 3 files.'
    ])
    expect(posted()).toEqual([])
    pdf.open()
    await waitFor(() => expect(posted()).toEqual(['paper.pdf']))
    await waitFor(() => expect(rows()).toHaveLength(6))
  })

  it("keeps a failed upload's row with core's sentence, goes on, and dismisses it", async () => {
    const { add, dismiss, rows, fileNames, coreHttp, path } = await connect()
    const body = { error: 'project_full', message: "There isn't enough room left in this project." }
    coreHttp.answer(path, body, { method: 'POST', status: 409 })
    pdfjs.current.next({ error: 'PasswordException' })

    add(textFile('a.txt'), new File(['%PDF-1.4'], 'locked.pdf'))

    await waitFor(() =>
      expect(rows()).toEqual([
        "a.txt: There isn't enough room left in this project.",
        'locked.pdf: This PDF is password-protected.'
      ])
    )
    dismiss('a.txt')
    expect(rows()).toEqual(['locked.pdf: This PDF is password-protected.'])
    expect(fileNames()).toEqual([])
  })

  it("says so when the file can't be read from the disk, as with a folder", async () => {
    const { add, rows, posted } = await connect()
    const folder = textFile('receipts')
    folder.slice = () => {
      const part = new Blob([])
      part.arrayBuffer = () => Promise.reject(new DOMException('gone', 'NotFoundError'))
      return part
    }

    add(folder)

    await waitFor(() => expect(rows()).toEqual(["receipts: This file couldn't be read."]))
    expect(posted()).toEqual([])
  })

  it('goes on reading while another page is open', async () => {
    const { add, rows, fileNames, posted, leave, comeBack } = await connect()
    const pdf = heldPdfs()
    add(new File(['%PDF-1.4'], 'paper.pdf'), textFile('b.txt'))
    await waitFor(() => expect(pdfjs.current.calls).toHaveLength(1))

    leave()
    comeBack()
    expect(rows()).toEqual(['paper.pdf: Reading…', 'b.txt: Reading…'])
    leave()
    pdf.open()
    await waitFor(() => expect(posted()).toEqual(['paper.pdf', 'b.txt']))
    comeBack()

    await waitFor(() => expect(rows()).toEqual([]))
    expect(fileNames()).toEqual(['b.txt', 'paper.pdf'])
  })

  it('stops a reading, sends nothing of it and takes the next file', async () => {
    const { add, dismiss, rows, posted, fileNames } = await connect()
    heldPdfs()
    add(new File(['%PDF-1.4'], 'paper.pdf'), textFile('b.txt'), textFile('c.txt'))
    await waitFor(() => expect(pdfjs.current.calls).toHaveLength(1))

    dismiss('paper.pdf')
    dismiss('b.txt')
    expect(rows()).toEqual(['c.txt: Reading…'])

    await waitFor(() => expect(fileNames()).toEqual(['c.txt']))
    expect(posted()).toEqual(['c.txt'])
  })

  it('removes a file that was stopped while it was uploaded', async () => {
    const { add, dismiss, rows, posted, removed, path, hold, platform } = await connect()
    const held = hold('POST')
    add(textFile('a.txt'))
    await waitFor(() => expect(posted()).toEqual(['a.txt']))

    dismiss('a.txt')
    expect(rows()).toEqual([])
    held.open()

    await waitFor(() => expect(removed()).toEqual([`${path}/f1`]))
    expect(platform.files.linkSource).not.toHaveBeenCalled()
  })

  it('shows a file whose indexing ended before the list was there as done', async () => {
    const { add, rows, hold, push, list, coreHttp, path, store } = await connect()
    // The list as core made it, and what happened since.
    coreHttp.answer(path, {
      files: [projectFile('f1', 'a.txt', { state: 'indexing', done: 1, total: 4 })],
      maxFiles: 50,
      maxTokens: 3_000_000
    })
    const held = hold('GET')
    add(textFile('a.txt'))
    await waitFor(() => expect(coreHttp.requests.filter((r) => r.url.endsWith(path))).toHaveLength(3))
    push('attachment.indexing', { id: 'f1', done: 4, total: 4 })
    // A marker after it: once that is in the store, the event before it was handled.
    push('sched.state', { holder: 'marker', waiting: [] })
    await waitFor(() => expect(selectSched(store.getState())?.holder).toBe('marker'))
    expect(rows()).toEqual(['a.txt: Reading…'])
    held.open()

    await waitFor(() => expect(rows()).toEqual([]))
    await waitFor(() => expect(list()).toEqual([projectFile('f1', 'a.txt')]))
  })

  it('stops and forgets the files of a deleted project', async () => {
    const { add, rows, posted, push, id, fileNames } = await connect()
    const pdf = heldPdfs()
    add(new File(['%PDF-1.4'], 'paper.pdf'), textFile('b.txt'))
    await waitFor(() => expect(pdfjs.current.calls).toHaveLength(1))

    push('project.deleted', { projectId: 'someone-elses' })
    expect(rows()).toHaveLength(2)
    push('project.deleted', { projectId: id })
    await waitFor(() => expect(rows()).toEqual([]))
    pdf.open()

    // PDFs are read one after another: once the next one is there, the stopped one is through.
    add(new File(['%PDF-1.4'], 'next.pdf'))
    await waitFor(() => expect(fileNames()).toEqual(['next.pdf']))
    expect(posted()).toEqual(['next.pdf'])
  })
})
