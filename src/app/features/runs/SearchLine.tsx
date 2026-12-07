import type { WebSearch } from '@app/core/generated'

/** Above an answer: what it searched for, or why the search failed. */
export function SearchLine({ search }: { search: WebSearch }): React.JSX.Element {
  if (search.failed) {
    return (
      <p className="mb-2 font-sans text-sm text-muted-foreground">
        Search failed: {search.failed} Answered without it.
      </p>
    )
  }
  return (
    <p className="mb-2 font-sans text-sm text-muted-foreground">
      Searched:{' '}
      {search.queries.map((query, i) => (
        <span key={i}>
          {i > 0 && ' · '}
          <em>{query}</em>
        </span>
      ))}
      {search.sources.length === 0 && ' — no results'}
    </p>
  )
}
