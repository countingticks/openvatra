// The user's data as a whole: main asks core with its own token to write a backup, to read one, and to import chats.
// Core only starts the job here; the window follows it through core's API and events. Nothing here logs a path. No
// Electron imports, so tests need only a fake `request`.
import { coreErrorMessage } from './coreError'

export interface DataClient {
  backup(path: string): Promise<void>
  import(path: string): Promise<void>
  /** Core checks the backup; nothing is replaced yet. */
  restore(path: string): Promise<void>
  /** Marks the checked backup for core's next start. Core refuses writes from then on, so the caller restarts it. */
  confirmRestore(): Promise<void>
  /** Marks the data before the last restore, the same way. */
  undoRestore(): Promise<void>
}

/** A request that core refused: its sentence for the user, and its code for the log. */
export class DataRefusal extends Error {
  constructor(
    message: string,
    readonly code: string
  ) {
    super(message)
  }
}

async function refusal(response: Response): Promise<DataRefusal> {
  const body: unknown = await response
    .clone()
    .json()
    .catch(() => null)
  const code = typeof body === 'object' && body !== null && 'error' in body ? body.error : undefined
  return new DataRefusal(
    await coreErrorMessage(response),
    // It goes to the log, so only what looks like a code.
    typeof code === 'string' && /^[a-z_]{1,64}$/.test(code) ? code : `HTTP ${response.status}`
  )
}

export function createDataClient(
  request: (path: string, init?: RequestInit) => Promise<Response>
): DataClient {
  async function post(route: string, body?: { path: string }): Promise<void> {
    const response = await request(route, {
      method: 'POST',
      ...(body && { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
    })
    if (!response.ok) throw await refusal(response)
  }
  return {
    backup: (path) => post('/api/data/backup', { path }),
    import: (path) => post('/api/data/import', { path }),
    restore: (path) => post('/api/data/restore', { path }),
    confirmRestore: () => post('/api/data/restore/confirm'),
    undoRestore: () => post('/api/data/restore/undo')
  }
}
