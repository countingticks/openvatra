import { beforeEach, describe, expect, it, vi } from 'vitest'
import { PDF_MAX_PAGES, readPdfText } from '@app/features/chat/pdfText'
import { fakePdfjs, type FakePdfItem } from '../../../fakePdfjs'

const pdf = vi.hoisted(() => ({ current: null as unknown as ReturnType<typeof fakePdfjs> }))
// Seen at each getDocument call: the worker URL set so far and how many documents were destroyed.
const seen = vi.hoisted(() => ({ workerSrc: [] as string[], destroyed: [] as number[] }))

vi.mock('pdfjs-dist', () => ({
  GlobalWorkerOptions: {
    get workerSrc() {
      return pdf.current.module.GlobalWorkerOptions.workerSrc
    },
    set workerSrc(value: string) {
      pdf.current.module.GlobalWorkerOptions.workerSrc = value
    }
  },
  getDocument(params: unknown) {
    seen.workerSrc.push(pdf.current.module.GlobalWorkerOptions.workerSrc)
    seen.destroyed.push(pdf.current.destroyed)
    return pdf.current.module.getDocument(params)
  }
}))

const data = new ArrayBuffer(4)
const line = (str: string): FakePdfItem => ({ str, hasEOL: true })
const pageOf = (chars: number): FakePdfItem[] => [{ str: 'x'.repeat(chars), hasEOL: false }]

beforeEach(() => {
  pdf.current = fakePdfjs()
  seen.workerSrc = []
  seen.destroyed = []
})

describe('readPdfText', () => {
  it('marks each page and joins them with a blank line', async () => {
    pdf.current.next([[line('Hello world, first page.')], [line('Second page is here too.')]])
    expect(await readPdfText(data)).toEqual({
      ok: true,
      text: '--- Page 1 ---\nHello world, first page.\n\n--- Page 2 ---\nSecond page is here too.'
    })
  })

  it('ends a line at an item with an end of line, runs the others on, and trims the page', async () => {
    pdf.current.next([
      [
        { str: '  Title', hasEOL: true },
        { str: 'some words ', hasEOL: false },
        { str: 'run on', hasEOL: false },
        { str: ' then more text here', hasEOL: true }
      ]
    ])
    expect(await readPdfText(data)).toEqual({
      ok: true,
      text: '--- Page 1 ---\nTitle\nsome words run on then more text here'
    })
  })

  it('reads at most 500 pages and says so', async () => {
    pdf.current.next(Array.from({ length: PDF_MAX_PAGES + 1 }, () => pageOf(30)))
    const result = await readPdfText(data)
    expect(pdf.current.pagesRead[0]).toHaveLength(500)
    expect(result.ok && result.text.endsWith('\n\n(Only the first 500 of 501 pages were read.)')).toBe(true)
  })

  it.each([
    [19, false],
    [20, true]
  ])('pages averaging %i characters: ok is %s', async (chars, ok) => {
    pdf.current.next([pageOf(chars), pageOf(chars)])
    const result = await readPdfText(data)
    expect(result.ok).toBe(ok)
    if (!result.ok) expect(result.error).toMatch(/no text \(it may be scanned\)/)
  })

  it('treats a PDF with no pages as scanned', async () => {
    pdf.current.next([])
    expect(await readPdfText(data)).toEqual({
      ok: false,
      error: "This PDF has no text (it may be scanned). Text recognition isn't supported."
    })
  })

  it.each([
    ['PasswordException', 'This PDF is password-protected.'],
    ['InvalidPDFException', "This file couldn't be read."]
  ] as const)('%s gives its plain message', async (name, error) => {
    pdf.current.next({ error: name })
    expect(await readPdfText(data)).toEqual({ ok: false, error })
  })

  it('opens the document without eval, after the worker is set', async () => {
    pdf.current.next([pageOf(30)])
    await readPdfText(data)
    expect(pdf.current.calls).toEqual([{ data: expect.any(Uint8Array), isEvalSupported: false }])
    expect(seen.workerSrc[0]).not.toBe('')
  })

  it('starts a second read only after the first document is destroyed', async () => {
    pdf.current.next([pageOf(30)])
    const first = readPdfText(data)
    const second = readPdfText(data)
    await Promise.all([first, second])
    expect(seen.destroyed).toEqual([0, 1])
  })

  it('destroys the document after a success and after a failure', async () => {
    pdf.current.next([pageOf(30)])
    await readPdfText(data)
    expect(pdf.current.destroyed).toBe(1)
    pdf.current.next({ error: 'InvalidPDFException' })
    await readPdfText(data)
    expect(pdf.current.destroyed).toBe(2)
  })
})
