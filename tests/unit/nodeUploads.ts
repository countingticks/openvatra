// jsdom's Blob cannot be streamed, so Node's fetch sends a jsdom file part empty and nameless ("blob"). Tests that
// read what an upload carried swap in Node's own Blob, File and FormData for the duration of the test.
import { Blob as NodeBlob, File as NodeFile } from 'node:buffer'
import { afterEach, beforeEach, vi } from 'vitest'

/** Node's FormData class: global before jsdom replaced it, and reachable from what a Response parses. */
async function nodeFormData(): Promise<typeof FormData> {
  const parsed = await new Response('--b\r\nContent-Disposition: form-data; name="a"\r\n\r\n1\r\n--b--\r\n', {
    headers: { 'content-type': 'multipart/form-data; boundary=b' }
  }).formData()
  return parsed.constructor as typeof FormData
}

/** Call inside a describe: its tests upload with Node's Blob and FormData. */
export function useNodeUploads(): void {
  beforeEach(async () => {
    vi.stubGlobal('FormData', await nodeFormData())
    vi.stubGlobal('Blob', NodeBlob)
    vi.stubGlobal('File', NodeFile)
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })
}
