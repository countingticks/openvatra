// Stands in for pdfjs-dist in unit tests: documents are lists of pages, each a list of text items.

/** One page = its text items as pdf.js gives them. */
export interface FakePdfItem {
  str: string
  hasEOL: boolean
}

export interface FakePdfjs {
  /** What the module mock exposes: getDocument and GlobalWorkerOptions. */
  module: { getDocument(params: unknown): unknown; GlobalWorkerOptions: { workerSrc: string } }
  /** The next getDocument opens these pages, or fails with an Error whose name is given. */
  next(pages: FakePdfItem[][] | { error: 'PasswordException' | 'InvalidPDFException' }): void
  /** Params of every getDocument call, documents destroyed so far, pages read (1-based) per document. */
  calls: unknown[]
  destroyed: number
  pagesRead: number[][]
}

export function fakePdfjs(): FakePdfjs {
  let upcoming: FakePdfItem[][] | { error: string } = []
  const fake: FakePdfjs = {
    calls: [],
    destroyed: 0,
    pagesRead: [],
    next: (what) => {
      upcoming = what
    },
    module: {
      GlobalWorkerOptions: { workerSrc: '' },
      getDocument(params) {
        fake.calls.push(params)
        const opening = upcoming
        const read: number[] = []
        fake.pagesRead.push(read)
        const promise =
          'error' in opening && !Array.isArray(opening)
            ? Promise.reject(Object.assign(new Error(opening.error), { name: opening.error }))
            : Promise.resolve({
                numPages: (opening as FakePdfItem[][]).length,
                getPage: async (n: number) => {
                  read.push(n)
                  return { getTextContent: async () => ({ items: (opening as FakePdfItem[][])[n - 1] }) }
                }
              })
        // The test may never await a failing promise itself.
        promise.catch(() => undefined)
        return {
          promise,
          destroy: async () => {
            fake.destroyed++
          }
        }
      }
    }
  }
  return fake
}
