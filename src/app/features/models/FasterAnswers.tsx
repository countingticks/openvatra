import { useId } from 'react'
import type { ModelOptions } from '@app/core/generated'
import { SegmentedControl } from '@app/ui/SegmentedControl'

const modes = [
  { value: 'auto', label: 'Auto' },
  { value: 'off', label: 'Off' }
] as const

interface FasterAnswersProps {
  value: ModelOptions['speculative']
  /** 'off', or undefined for Auto (the stored key is removed). */
  onChange: (next: 'off' | undefined) => void
  /** Auto loads this model without speculation: it was slower on this PC. */
  turnedOff: boolean
}

/** Speculative decoding for this model: Auto lets core use it, Off turns it off. */
export function FasterAnswers({ value, onChange, turnedOff }: FasterAnswersProps): React.JSX.Element {
  const labelId = useId()
  return (
    <div className="col-span-2 flex flex-col gap-1">
      <span id={labelId} className="text-xs leading-none font-medium">
        Faster answers
      </span>
      <SegmentedControl
        labelledBy={labelId}
        value={value === 'off' ? 'off' : 'auto'}
        options={modes}
        onChange={(next) => onChange(next === 'off' ? 'off' : undefined)}
      />
      <p className="text-xs text-muted-foreground">
        {turnedOff && value !== 'off'
          ? 'Off: it was slower on this PC. It is tried again with the next engine update.'
          : 'Guesses the next words and checks them; same model, same kind of answers, often faster — much faster when the answer repeats your text.'}
      </p>
    </div>
  )
}
