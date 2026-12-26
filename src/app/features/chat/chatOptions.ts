import type {
  ChatOptions,
  ChatSampling,
  Model,
  Sampling,
  Settings as ChatSettings,
  Thinking
} from '@app/core/generated'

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
const presets: readonly string[] = ['default', 'precise', 'creative', 'custom']

/** The range of each sampling field, as core's checkSampling takes them. */
export const samplingRanges: Readonly<
  Record<keyof ChatSampling, { min: number; max: number; whole: boolean }>
> = {
  temperature: { min: 0, max: 2, whole: false },
  topP: { min: 0, max: 1, whole: false },
  minP: { min: 0, max: 1, whole: false },
  topK: { min: 0, max: 200, whole: true },
  repeatPenalty: { min: 1, max: 2, whole: false },
  maxTokens: { min: 16, max: 32768, whole: true },
  seed: { min: 0, max: 4294967295, whole: true }
}
const samplingKeys = Object.keys(samplingRanges) as (keyof ChatSampling)[]

/** The known keys of a stored sampling, or null when one is not a number in its range. Unknown keys are dropped. */
function parseSampling(value: unknown): ChatSampling | null {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return null
  const record = value as Record<string, unknown>
  const out: ChatSampling = {}
  for (const key of samplingKeys) {
    const field = record[key]
    if (field === undefined || field === null) continue
    const range = samplingRanges[key]
    if (
      typeof field !== 'number' ||
      !Number.isFinite(field) ||
      field < range.min ||
      field > range.max ||
      (range.whole && !Number.isInteger(field))
    ) {
      return null
    }
    out[key] = field
  }
  return out
}

function setFields(sampling: ChatSampling | null | undefined): [string, number][] {
  return samplingKeys.flatMap((key) => {
    const field = sampling?.[key]
    return typeof field === 'number' ? [[key, field] as [string, number]] : []
  })
}

/** The four keys, with search, sampling and persona where set, or null for anything else: storage can hold what an older or hand-edited build wrote. */
export function parseChatOptions(raw: string | null): ChatOptions | null {
  if (raw === null) return null
  let value: unknown
  try {
    value = JSON.parse(raw)
  } catch {
    return null
  }
  if (typeof value !== 'object' || value === null) return null
  const { thinking, effort, preset, instructions, search, sampling, persona } = value as Record<
    string,
    unknown
  >
  if (
    typeof thinking !== 'boolean' ||
    typeof effort !== 'string' ||
    !efforts.includes(effort) ||
    typeof preset !== 'string' ||
    !presets.includes(preset) ||
    typeof instructions !== 'string' ||
    (search !== undefined && typeof search !== 'boolean') ||
    (persona !== undefined && typeof persona !== 'string')
  ) {
    return null
  }
  let parsed: ChatSampling | null = null
  if (sampling !== undefined && sampling !== null) {
    parsed = parseSampling(sampling)
    if (parsed === null) return null
  }
  return {
    thinking,
    effort,
    preset,
    instructions,
    ...(search === undefined ? {} : { search }),
    ...(persona ? { persona } : {}),
    ...(parsed !== null && setFields(parsed).length > 0 ? { sampling: parsed } : {})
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
    (a.search ?? false) === (b.search ?? false) &&
    (a.persona ?? '') === (b.persona ?? '') &&
    sameSampling(a.sampling, b.sampling)
  )
}

function sameSampling(a: ChatSampling | null | undefined, b: ChatSampling | null | undefined): boolean {
  return samplingKeys.every((key) => {
    const x = a?.[key]
    const y = b?.[key]
    return (typeof x === 'number' ? x : null) === (typeof y === 'number' ? y : null)
  })
}

/**
 * Options with the effort and style last chosen for a model, else the defaults: what a chat made on it or moved to it
 * uses (core's Settings.forModel does the same).
 */
export function forModel(
  options: ChatOptions,
  config: Pick<ChatSettings, 'efforts' | 'styles'> | undefined,
  model: string | null
): ChatOptions {
  const own = model === null ? undefined : config?.efforts?.[model]
  const style = model === null ? undefined : config?.styles?.[model]
  const next: ChatOptions = {
    ...options,
    effort: effortLevels.find((level) => level === own) ?? defaultChatOptions.effort,
    preset: style?.preset ?? defaultChatOptions.preset
  }
  delete next.sampling
  if (style?.sampling) next.sampling = style.sampling
  return next
}

/**
 * A new chat starts from what the last chat used, without its instructions, and its model's own effort and style; the
 * very first one searches the web.
 */
export function newChatOptions(
  config: Pick<ChatSettings, 'efforts' | 'styles' | 'lastOptions'> | undefined,
  model: string | null
): ChatOptions {
  const last = config?.lastOptions
  return forModel(
    {
      ...defaultChatOptions,
      thinking: last?.thinking ?? defaultChatOptions.thinking,
      ...(!last || last.search === true ? { search: true } : {})
    },
    config,
    model
  )
}

export const effortLabels: Readonly<Record<ChatOptions['effort'], string>> = {
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  xhigh: 'Extra high',
  max: 'Max'
}

/**
 * The effort a model answers with under these options, or null when none applies: no thinking, thinking switched off,
 * or a model without efforts. The model menu's Effort row and the model button both show it.
 */
export function shownEffort(
  thinking: Thinking | null | undefined,
  options: ChatOptions
): ChatOptions['effort'] | null {
  if (!thinking) return null
  if (thinking.mode !== 'always' && !options.thinking) return null
  return effortFor(thinking.efforts, options.effort)
}

/**
 * The sampling a chat answers with under the Default style: the model's NoThinking set when the answer doesn't think (no
 * thinking, or a toggle model with Thinking off), else its Thinking set; {} when the model or its defaults are unknown.
 */
export function answerSampling(
  model: Pick<Model, 'thinking' | 'sampling'> | undefined,
  options: Pick<ChatOptions, 'thinking'>
): Sampling {
  if (!model?.sampling) return {}
  const mode = model.thinking?.mode ?? 'none'
  const thinks = mode === 'always' || (mode === 'toggle' && options.thinking)
  return thinks ? model.sampling.thinking : model.sampling.noThinking
}
