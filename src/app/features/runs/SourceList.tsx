import type { SearchSource } from '@app/core/generated'
import { isWebUrl } from '@app/ui/webUrl'
import { siteOf } from './answerText'

/** Under an answer: the pages its search found, each a link that opens in the browser. */
export function SourceList({ sources }: { sources: readonly SearchSource[] }): React.JSX.Element | null {
  if (sources.length === 0) return null
  return (
    <div className="mt-3 font-sans text-sm">
      <p className="font-medium">Sources:</p>
      <ul aria-label="Sources" className="mt-1 list-disc space-y-0.5 pl-5">
        {sources.map((source) => {
          const site = siteOf(source.url)
          const title = source.title || site
          return (
            <li key={source.n}>
              {isWebUrl(source.url) ? (
                <a
                  href={source.url}
                  target="_blank"
                  rel="noreferrer"
                  className="text-primary underline underline-offset-2"
                >
                  {title}
                </a>
              ) : (
                title
              )}
              <span className="text-muted-foreground"> — {site}</span>
            </li>
          )
        })}
      </ul>
    </div>
  )
}
