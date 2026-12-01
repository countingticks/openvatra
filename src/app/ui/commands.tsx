// A registry for command-palette rows that screens fill and the shell reads: the open chat's "Find in chat" or its
// models live in the chat feature, but the palette is the shell's.
import { createContext, useContext, useEffect, useRef, useState, useSyncExternalStore } from 'react'

export type CommandGroup = 'actions' | 'models'

export interface Command {
  /** Stable within its group: 'find', 'compact', 'model:<id>'. */
  id: string
  group: CommandGroup
  label: string
  /** aria-keyshortcuts form, e.g. 'Control+F'. */
  shortcut?: string
  /** Why it can't run now, or null when it can (the slash menu's rule). */
  disabled: string | null
  /** The row is the current choice (the open chat's model). */
  current?: boolean
  run(): void
}

interface CommandStore {
  register(owner: object, commands: readonly Command[]): void
  unregister(owner: object): void
  subscribe(listener: () => void): () => void
  getSnapshot(): readonly Command[]
}

const none: readonly Command[] = []
const noStore: CommandStore = {
  register: () => undefined,
  unregister: () => undefined,
  subscribe: () => () => undefined,
  getSnapshot: () => none
}

/** Everything about a row except `run`: when this changes, readers need to hear about it. */
function signature(commands: readonly Command[]): string {
  return JSON.stringify(
    commands.map(({ id, group, label, shortcut, disabled, current }) => [
      id,
      group,
      label,
      shortcut,
      disabled,
      current
    ])
  )
}

function createStore(): CommandStore {
  // Map keeps insertion order, so owners list in mount order even when they re-register.
  const owners = new Map<object, readonly Command[]>()
  const latestRun = new Map<string, () => void>()
  const listeners = new Set<() => void>()
  let snapshot: readonly Command[] = none
  let lastSignature = signature(none)

  function refresh(): void {
    const all = [...owners.values()].flat()
    latestRun.clear()
    for (const command of all) latestRun.set(`${command.group}:${command.id}`, () => command.run())
    const next = signature(all)
    if (next === lastSignature) return
    lastSignature = next
    // The rows readers hold call whatever `run` is registered at the time, so a new `run` needs no new snapshot.
    snapshot = all.map((command) => ({
      ...command,
      run: () => latestRun.get(`${command.group}:${command.id}`)?.()
    }))
    for (const listener of listeners) listener()
  }

  return {
    register(owner, commands) {
      owners.set(owner, commands)
      refresh()
    },
    unregister(owner) {
      if (owners.delete(owner)) refresh()
    },
    subscribe(listener) {
      listeners.add(listener)
      return () => listeners.delete(listener)
    },
    getSnapshot: () => snapshot
  }
}

const CommandsContext = createContext<CommandStore | null>(null)

export function CommandsProvider({ children }: { children: React.ReactNode }): React.JSX.Element {
  const [store] = useState(createStore)
  return <CommandsContext.Provider value={store}>{children}</CommandsContext.Provider>
}

/** Registers the caller's rows while it is mounted; each render replaces them. */
export function useRegisterCommands(commands: readonly Command[]): void {
  const store = useContext(CommandsContext) ?? noStore
  const owner = useRef({})
  useEffect(() => {
    store.register(owner.current, commands)
  })
  useEffect(() => {
    const key = owner.current
    return () => store.unregister(key)
  }, [store])
}

/** Every registered row, in mount order. */
export function useCommands(): readonly Command[] {
  const store = useContext(CommandsContext) ?? noStore
  return useSyncExternalStore(store.subscribe, store.getSnapshot)
}
