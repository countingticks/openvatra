import type { Choice } from '@app/core/generated'
import { speedTitle, speedWords } from './modelText'

interface SpeedWordProps {
  speed: Choice['speed']
  tokensPerSecond: number
  source: 'estimate' | 'measured'
  /** The memory word's fit: no speed word when it is tooBig or unknown. */
  fit: Choice['fit']
}

/** "· fast" after a fit word, with the number in its tooltip. Its own element, so "Fits" stays its own text. */
export function SpeedWord({ speed, tokensPerSecond, source, fit }: SpeedWordProps): React.JSX.Element | null {
  const word = speedWords(speed)
  if (fit === 'tooBig' || fit === 'unknown' || word === null || tokensPerSecond <= 0) return null
  const title = speedTitle(tokensPerSecond, source)
  return (
    <>
      <span aria-hidden className="shrink-0 text-muted-foreground">
        {'·'}
      </span>
      <span title={title} aria-description={title} className="shrink-0 text-muted-foreground">
        {word}
      </span>
    </>
  )
}
