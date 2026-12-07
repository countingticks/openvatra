import type { ReactNode } from 'react'
import { Markdown } from '@app/ui/Markdown'
import { ThinkingDisclosure } from './ThinkingDisclosure'

/** One answer as the reader sees it: its thinking (when there was some), its text, and what goes under it. */
export function AnswerBlock({
  text,
  reasoning,
  thinkingLabel,
  quotable = false,
  live = false,
  links,
  children
}: {
  text: string
  reasoning: string
  thinkingLabel: string
  /** The text can be quoted from a selection (a finished answer; the live one cannot). */
  quotable?: boolean
  /** The text is still growing: render it in memoized chunks. Never set together with `quotable`. */
  live?: boolean
  /** The answer searched: only these addresses are links in its text, so a made-up one can't be clicked. */
  links?: readonly string[]
  children?: ReactNode
}): React.JSX.Element {
  return (
    <div className="group font-serif text-[17px] leading-[1.65]">
      {reasoning !== '' && <ThinkingDisclosure label={thinkingLabel} reasoning={reasoning} />}
      {text !== '' &&
        (quotable ? (
          <div data-quote data-find>
            <Markdown text={text} links={links} />
          </div>
        ) : (
          <Markdown text={text} live={live} links={links} />
        ))}
      {children}
    </div>
  )
}
