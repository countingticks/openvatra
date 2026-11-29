// The window's writes to one of core's config sections. One at a time per store and section, each PUT with the rev
// it last saw, and the screen changes only when core answers (no optimistic update): a failure leaves the cached
// value as it was.
import type { AppDispatch, RootState } from '@app/store/store'

export interface ConfigEntry<V> {
  rev: number
  value: V
}

/** How one section is read, cached and written; the endpoints differ, the rules don't. */
export interface ConfigSectionWriter<V extends object, E extends ConfigEntry<V>> {
  name: string
  cached(getState: () => RootState): E | undefined
  read(dispatch: AppDispatch): Promise<E>
  remember(dispatch: AppDispatch, entry: E): Promise<void>
  put(dispatch: AppDispatch, body: ConfigEntry<V>): Promise<E>
}

interface Conflict<E> {
  status: 409
  data: { error: 'config_conflict'; current: E }
}

function isConflict<E>(error: unknown): error is Conflict<E> {
  if (typeof error !== 'object' || error === null) return false
  const { status, data } = error as { status?: unknown; data?: { error?: unknown; current?: unknown } }
  return status === 409 && data?.error === 'config_conflict' && typeof data.current === 'object'
}

/** Keys set to undefined are left out; the rest replace what core has. */
function merge<V extends object>(value: V, change: Partial<V>): V {
  const next = { ...value } as Record<string, unknown>
  for (const [key, changed] of Object.entries(change)) {
    if (changed !== undefined) next[key] = changed
  }
  return next as V
}

async function put<V extends object, E extends ConfigEntry<V>>(
  section: ConfigSectionWriter<V, E>,
  dispatch: AppDispatch,
  entry: E,
  change: Partial<V>
): Promise<void> {
  const answer = await section.put(dispatch, { rev: entry.rev, value: merge(entry.value, change) })
  await section.remember(dispatch, answer)
}

async function write<V extends object, E extends ConfigEntry<V>>(
  section: ConfigSectionWriter<V, E>,
  change: Partial<V>,
  dispatch: AppDispatch,
  getState: () => RootState
): Promise<void> {
  const entry = section.cached(getState) ?? (await section.read(dispatch))
  try {
    await put(section, dispatch, entry, change)
  } catch (error) {
    if (!isConflict<E>(error)) throw error
    // Someone else wrote in between: apply this change on top of theirs, once.
    await section.remember(dispatch, error.data.current)
    try {
      await put(section, dispatch, error.data.current, change)
    } catch (again) {
      if (isConflict<E>(again)) await section.remember(dispatch, again.data.current)
      throw again
    }
  }
}

// One promise chain per store and section, so a change is PUT with the rev the previous one got back.
const queues = new WeakMap<AppDispatch, Map<string, Promise<void>>>()

export function enqueueConfigWrite<V extends object, E extends ConfigEntry<V>>(
  section: ConfigSectionWriter<V, E>,
  change: Partial<V>,
  dispatch: AppDispatch,
  getState: () => RootState
): Promise<void> {
  let perSection = queues.get(dispatch)
  if (!perSection) {
    perSection = new Map()
    queues.set(dispatch, perSection)
  }
  const previous = perSection.get(section.name) ?? Promise.resolve()
  const run = previous.then(() => write(section, change, dispatch, getState))
  // A failed write must not block the next one.
  perSection.set(
    section.name,
    run.catch(() => undefined)
  )
  return run
}
