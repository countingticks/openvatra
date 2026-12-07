import type { WebSearch } from '@app/core/generated'
import { isWebUrl } from '@app/ui/webUrl'
import { siteOf } from './answerText'

/** Under an answer: the pages its search found, each a link that opens in the browser, or why the search failed. */
export function SourceList({ search }: { search: WebSearch }): React.JSX.Element | null {
  if (search.failed) {
    return (
      <p className="mt-3 font-sans text-sm text-muted-foreground">
        Search failed: {search.failed} Answered without it.
      </p>
    )
  }
  if (search.sources.length === 0) return null
  return (
    <div className="mt-3 font-sans text-sm">
      <p className="font-medium">Sources:</p>
      <ul aria-label="Sources" className="mt-1 list-disc space-y-0.5 pl-5">
        {search.sources.map((source) => {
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
