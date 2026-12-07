import type { ReactNode } from 'react'
import { Markdown } from '@app/ui/Markdown'
import type { Citation } from '@app/ui/remarkCitations'
import { ThinkingDisclosure } from './ThinkingDisclosure'

/** One answer as the reader sees it: its thinking (when there was some), its text, and what goes under it. */
export function AnswerBlock({
  text,
  reasoning,
  thinkingLabel,
  quotable = false,
  live = false,
  header,
  citations,
  children
}: {
  text: string
  reasoning: string
  thinkingLabel: string
  /** The text can be quoted from a selection (a finished answer; the live one cannot). */
  quotable?: boolean
  /** The text is still growing: render it in memoized chunks. Never set together with `quotable`. */
  live?: boolean
  /** What sits above the thinking: the answer's search and sources. */
  header?: ReactNode
  /** The answer's numbered sources, for the `[n]` in its text. */
  citations?: readonly Citation[]
  children?: ReactNode
}): React.JSX.Element {
  return (
    <div className="group font-serif text-[17px] leading-[1.65]">
      {header}
      {reasoning !== '' && <ThinkingDisclosure label={thinkingLabel} reasoning={reasoning} />}
      {text !== '' &&
        (quotable ? (
          <div data-quote data-find>
            <Markdown text={text} citations={citations} />
          </div>
        ) : (
          <Markdown text={text} live={live} citations={citations} />
        ))}
      {children}
    </div>
  )
}
