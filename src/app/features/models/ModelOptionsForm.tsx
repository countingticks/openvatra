import { useEffect, useState } from 'react'
import { ArgsField } from './ArgsField'
import { ContextField } from './ContextField'
import { FasterAnswers } from './FasterAnswers'
import { PlacementSelect } from './PlacementSelect'
import { useGetHardwareQuery, useGetModelFitQuery, type ModelOptions } from '@app/core/generated'
import { fitFacts, fitLook, fitWords } from './modelText'
import { SpeedWord } from './SpeedWord'
import type { ModelInfo } from '@app/core/types'

interface ModelOptionsFormProps {
  id: string
  model: ModelInfo
  options: ModelOptions | undefined
  /** Whether the options are open: a folded form asks core nothing. */
  expanded: boolean
  /** The model's new options, or undefined when nothing is set. */
  onChange: (next: ModelOptions | undefined) => void
  /** The buttons under the fields. */
  footer?: React.ReactNode
}

/** What Custom starts from when core has no choice for the model (its shape is unknown). */
const fallbackContext = 16384

/** The options with some fields replaced; undefined keys are dropped, and undefined is returned when none is left. */
function withFields(
  options: ModelOptions | undefined,
  fields: Partial<ModelOptions>
): ModelOptions | undefined {
  const next = Object.fromEntries(
    Object.entries({ ...options, ...fields }).filter(([, value]) => value !== undefined)
  ) as ModelOptions
  return Object.keys(next).length > 0 ? next : undefined
}

/** How long after the last keystroke the hint asks core about the typed size. */
const draftDelayMs = 300

interface TypedSize {
  /** The stored size when it was typed: a draft only counts while the stored size is still that one. */
  stored: ModelOptions['context']
  size: number
}

/** What the chosen size and placement mean for this PC, asked of core as they change: a word, then the details. */
function FitLine({
  modelId,
  context,
  placement,
  speculative,
  expanded
}: {
  speculative: boolean
  modelId: string
  expanded: boolean
  context: number | null | undefined
  placement: ModelOptions['placement']
}): React.JSX.Element {
  const fit = useGetModelFitQuery(
    {
      id: modelId,
      context: typeof context === 'number' ? String(context) : 'auto',
      placement: placement ?? 'auto'
    },
    { skip: !expanded }
  )
  const hardware = useGetHardwareQuery()
  const choice = fit.currentData
  const parts = choice ? fitFacts(choice, hardware.data?.gpu?.totalBytes ?? null, speculative) : null
  const words = choice ? fitWords(choice.fit) : null
  const look = choice && choice.fit !== 'unknown' ? fitLook[choice.fit] : null

  return (
    <p
      aria-live="polite"
      title={parts?.detail}
      className="col-span-2 flex min-h-4 items-center gap-1.5 text-xs"
    >
      {words && look && (
        <span className={`flex shrink-0 items-center gap-1 font-medium ${look.colour}`}>
          <look.icon aria-hidden className="size-3.5" />
          {words}
        </span>
      )}
      {choice && (
        <SpeedWord
          speed={choice.speed}
          tokensPerSecond={choice.tokensPerSecond}
          source={choice.speedSource === 'measured' ? 'measured' : 'estimate'}
          fit={choice.fit}
        />
      )}
      {parts && (
        <>
          {words && (
            <span aria-hidden className="shrink-0 text-muted-foreground">
              {'·'}
            </span>
          )}
          <span className="min-w-0 truncate text-muted-foreground">{parts.facts}</span>
          {parts.speed && (
            <>
              <span aria-hidden className="shrink-0 text-muted-foreground">
                {'·'}
              </span>
              <span className="shrink-0 text-muted-foreground">{parts.speed}</span>
            </>
          )}
        </>
      )}
    </p>
  )
}

/** A model's own settings: context size and placement (chat models), and its arguments. */
export function ModelOptionsForm({
  id,
  model,
  options,
  expanded,
  onChange,
  footer
}: ModelOptionsFormProps): React.JSX.Element {
  const stored = options?.context
  const [typed, setTyped] = useState<TypedSize>()
  const [settled, setSettled] = useState<TypedSize>()
  // Typing asks core after a pause, so "131072" is not asked as 1, 13, 131 ...; other changes ask at once.
  useEffect(() => {
    const timer = setTimeout(() => setSettled(typed), draftDelayMs)
    return () => clearTimeout(timer)
  }, [typed])
  const asked = settled && settled.stored === stored ? settled.size : stored

  return (
    <div
      id={id}
      role="group"
      aria-label={`Options for ${model.name}`}
      className="mt-2 flex flex-col gap-3.5 rounded-lg bg-card p-3.5"
    >
      {model.kind === 'chat' && (
        <div className="grid grid-cols-2 gap-x-4 gap-y-3">
          <ContextField
            // Closing the options forgets that the user was in Custom: a stored 32k reads as 32k when reopened.
            key={String(expanded)}
            value={options?.context}
            auto={model.context?.context ?? fallbackContext}
            onCommit={(context) => onChange(withFields(options, { context }))}
            onDraft={(size) => setTyped(size === undefined ? undefined : { stored, size })}
          />
          <PlacementSelect
            value={options?.placement}
            moe={model.moe}
            onChange={(placement) => onChange(withFields(options, { placement }))}
          />
          <FitLine
            modelId={model.id}
            context={asked}
            placement={options?.placement}
            speculative={options?.speculative !== 'off'}
            expanded={expanded}
          />
          <FasterAnswers
            value={options?.speculative}
            onChange={(speculative) => onChange(withFields(options, { speculative }))}
          />
        </div>
      )}
      <ArgsField
        label="Extra arguments"
        value={options?.args ?? ''}
        placeholder="--temp 0.7 --jinja"
        hint="llama-server arguments, e.g. --temp 0.7"
        onCommit={(text) => onChange(withFields(options, { args: text || undefined }))}
      />
      {footer}
    </div>
  )
}
