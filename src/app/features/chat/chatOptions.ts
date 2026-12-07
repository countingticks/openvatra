import type { ChatOptions, LastOptions } from '@app/core/generated'

/** What a chat uses until its options are changed (core's chats default). */
export const defaultChatOptions: Readonly<ChatOptions> = {
  thinking: true,
  effort: 'medium',
  preset: 'default',
  instructions: ''
}

/** A new chat keeps its choices here until the first send. */
export const newChatOptionsKey = 'chat.options:new'

/** Every effort a chat can ask for, lowest first; a model takes some of them (its thinking.efforts). */
export const effortLevels: readonly ChatOptions['effort'][] = ['low', 'medium', 'high', 'xhigh', 'max']
const efforts: readonly string[] = effortLevels
const presets: readonly string[] = ['default', 'precise', 'creative']

/** The four keys and an optional search flag, or null for anything else: storage can hold what an older or hand-edited build wrote. */
export function parseChatOptions(raw: string | null): ChatOptions | null {
  if (raw === null) return null
  let value: unknown
  try {
    value = JSON.parse(raw)
  } catch {
    return null
  }
  if (typeof value !== 'object' || value === null) return null
  const { thinking, effort, preset, instructions, search } = value as Record<string, unknown>
  if (
    typeof thinking !== 'boolean' ||
    typeof effort !== 'string' ||
    !efforts.includes(effort) ||
    typeof preset !== 'string' ||
    !presets.includes(preset) ||
    typeof instructions !== 'string' ||
    (search !== undefined && typeof search !== 'boolean')
  ) {
    return null
  }
  return {
    thinking,
    effort,
    preset,
    instructions,
    ...(search === undefined ? {} : { search })
  } as ChatOptions
}

/**
 * The effort a model with these efforts answers with when the chat asks for want: want when the model takes it, else
 * the nearest level it takes, a tie going to the higher one (core's provider.Thinking.EffortFor does the same).
 */
export function effortFor(
  modelEfforts: readonly string[],
  want: ChatOptions['effort']
): ChatOptions['effort'] | null {
  if (modelEfforts.length === 0) return null
  if (modelEfforts.includes(want)) return want
  const at = effortLevels.indexOf(want)
  for (let step = 1; step < effortLevels.length; step++) {
    for (const level of [effortLevels[at + step], effortLevels[at - step]]) {
      if (level !== undefined && modelEfforts.includes(level)) return level
    }
  }
  return null
}

export function sameOptions(a: ChatOptions, b: ChatOptions): boolean {
  return (
    a.thinking === b.thinking &&
    a.effort === b.effort &&
    a.preset === b.preset &&
    a.instructions === b.instructions &&
    (a.search ?? false) === (b.search ?? false)
  )
}

/** A new chat starts from what the last chat used, without its instructions; the very first one searches the web. */
export function fromLastOptions(last: LastOptions | null | undefined): ChatOptions {
  if (!last) return { ...defaultChatOptions, search: true }
  return {
    thinking: last.thinking,
    effort: last.effort,
    preset: last.preset,
    instructions: '',
    ...(last.search === true ? { search: true } : {})
  }
}
