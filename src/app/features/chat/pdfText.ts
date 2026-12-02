import workerUrl from 'pdfjs-dist/build/pdf.worker.min.mjs?url'

export const PDF_MAX_PAGES = 500

export type PdfText = { ok: true; text: string } | { ok: false; error: string }

const SCANNED = "This PDF has no text (it may be scanned). Text recognition isn't supported."
const MIN_CHARS_PER_PAGE = 20

/** The tail of the read queue: reads run one at a time, so only one document's worker is alive. */
let queue: Promise<unknown> = Promise.resolve()

async function read(data: ArrayBuffer): Promise<PdfText> {
  // Loaded here, never at the top of the file, so pdf.js stays out of the startup bundle.
  const pdfjs = await import('pdfjs-dist')
  pdfjs.GlobalWorkerOptions.workerSrc = workerUrl
  // pdf.js 6 dropped the option from its types; passing it keeps eval off should a build still read it (CSP has no
  // 'unsafe-eval' either way).
  const params = { data: new Uint8Array(data), isEvalSupported: false }
  const task = pdfjs.getDocument(params)
  try {
    const doc = await task.promise
    const count = Math.min(doc.numPages, PDF_MAX_PAGES)
    const pages: string[] = []
    for (let n = 1; n <= count; n++) {
      const content = await (await doc.getPage(n)).getTextContent()
      let text = ''
      for (const item of content.items) {
        if (!('str' in item)) continue
        text += item.str + (item.hasEOL ? '\n' : '')
      }
      pages.push(text.trim())
    }
    const chars = pages.reduce((sum, page) => sum + page.replace(/\s/g, '').length, 0)
    if (count === 0 || chars / count < MIN_CHARS_PER_PAGE) return { ok: false, error: SCANNED }
    let text = pages.map((page, i) => `--- Page ${i + 1} ---\n${page}`).join('\n\n')
    if (doc.numPages > PDF_MAX_PAGES) {
      text += `\n\n(Only the first ${PDF_MAX_PAGES} of ${doc.numPages} pages were read.)`
    }
    return { ok: true, text }
  } finally {
    await task.destroy()
  }
}

/** Reads the text of a PDF, one document at a time; never rejects. */
export function readPdfText(data: ArrayBuffer): Promise<PdfText> {
  const run = queue
    .then(() => read(data))
    .catch((error: unknown): PdfText => ({
      ok: false,
      error:
        error instanceof Error && error.name === 'PasswordException'
          ? 'This PDF is password-protected.'
          : "This file couldn't be read."
    }))
  queue = run
  return run
}
