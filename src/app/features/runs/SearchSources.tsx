import type { WebSearch } from '@app/core/generated'
import { Hint } from '@app/ui/Hint'
import { isWebUrl } from '@app/ui/webUrl'
import { siteOf } from './answerText'

const chip =
  'inline-flex max-w-full items-center gap-1.5 rounded-md border border-border px-2 py-0.5 font-sans text-xs'

/** What an answer searched, and the pages it drew on, above its text. */
export function SearchSources({ search }: { search: WebSearch }): React.JSX.Element {
  if (search.failed) {
    return (
      <p className="mb-2 font-sans text-sm text-muted-foreground">
        Search failed: {search.failed} Answered without it.
      </p>
    )
  }
  return (
    <div className="mb-3 space-y-2">
      <p className="font-sans text-sm text-muted-foreground">
        Searched:{' '}
        {search.queries.map((query, i) => (
          <span key={i}>
            {i > 0 && ' · '}
            <em>{query}</em>
          </span>
        ))}
        {search.sources.length === 0 && ' — no results'}
      </p>
      {search.sources.length > 0 && (
        <ul aria-label="Sources" className="flex flex-wrap gap-1.5">
          {search.sources.map((source) => {
            const site = siteOf(source.url)
            const label = `Source ${source.n}: ${source.title} (${site})`
            const body = (
              <>
                <span className="font-medium tabular-nums">{source.n}</span>
                <span className="text-muted-foreground">{site}</span>
                <span className="max-w-[16rem] truncate">{source.title}</span>
              </>
            )
            return (
              <li key={source.n} className="min-w-0">
                {isWebUrl(source.url) ? (
                  <Hint label={source.url}>
                    <a
                      href={source.url}
                      target="_blank"
                      rel="noreferrer"
                      aria-label={label}
                      className={`${chip} hover:bg-accent`}
                    >
                      {body}
                    </a>
                  </Hint>
                ) : (
                  <span aria-label={label} role="group" className={chip}>
                    {body}
                  </span>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
