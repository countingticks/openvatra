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

const efforts: readonly string[] = ['low', 'medium', 'high']
const presets: readonly string[] = ['default', 'precise', 'creative']

/** The four keys, or null for anything else: storage can hold what an older or hand-edited build wrote. */
export function parseChatOptions(raw: string | null): ChatOptions | null {
  if (raw === null) return null
  let value: unknown
  try {
    value = JSON.parse(raw)
  } catch {
    return null
  }
  if (typeof value !== 'object' || value === null) return null
  const { thinking, effort, preset, instructions } = value as Record<string, unknown>
  if (
    typeof thinking !== 'boolean' ||
    typeof effort !== 'string' ||
    !efforts.includes(effort) ||
    typeof preset !== 'string' ||
    !presets.includes(preset) ||
    typeof instructions !== 'string'
  ) {
    return null
  }
  return { thinking, effort, preset, instructions } as ChatOptions
}

export function sameOptions(a: ChatOptions, b: ChatOptions): boolean {
  return (
    a.thinking === b.thinking &&
    a.effort === b.effort &&
    a.preset === b.preset &&
    a.instructions === b.instructions
  )
}

/** A new chat starts from what the last chat used, without its instructions. */
export function fromLastOptions(last: LastOptions | null | undefined): ChatOptions {
  if (!last) return { ...defaultChatOptions }
  return { thinking: last.thinking, effort: last.effort, preset: last.preset, instructions: '' }
}
