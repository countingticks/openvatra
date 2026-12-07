import { useId, useState } from 'react'
import { useGetConfigSearchQuery, type SearchSettings } from '@app/core/generated'
import { useAppDispatch } from '@app/store/hooks'
import { SegmentedControl } from '@app/ui/SegmentedControl'
import { SettingRow } from './SettingRow'
import { updateSearchSettings } from './searchSettings'

type Provider = SearchSettings['provider']

const providers: readonly { value: Provider; label: string }[] = [
  { value: 'none', label: 'None' },
  { value: 'brave', label: 'Brave' },
  { value: 'searxng', label: 'SearXNG' }
]

const addressError = 'Enter an http:// or https:// address.'

function isWebAddress(text: string): boolean {
  try {
    const { protocol } = new URL(text)
    return protocol === 'http:' || protocol === 'https:'
  } catch {
    return false
  }
}

/** Settings › Chat › Web search: which search the globe uses, and the SearXNG address it needs. */
export function WebSearchSettings(): React.JSX.Element {
  const dispatch = useAppDispatch()
  const { data } = useGetConfigSearchQuery()
  const saved = data?.value
  // SearXNG chosen with no address yet: shown, but not saved until there is an address to use.
  const [waiting, setWaiting] = useState(false)
  // The address as typed; null shows what core has.
  const [draft, setDraft] = useState<string | null>(null)
  const [invalid, setInvalid] = useState(false)
  const [failed, setFailed] = useState(false)
  const ids = { provider: useId(), address: useId() }

  const provider: Provider = waiting ? 'searxng' : (saved?.provider ?? 'none')

  function save(change: Partial<SearchSettings>): void {
    setFailed(false)
    dispatch(updateSearchSettings(change)).then(
      () => setDraft(null),
      () => {
        setFailed(true)
        setWaiting(false)
        setDraft(null)
      }
    )
  }

  function choose(next: Provider): void {
    setInvalid(false)
    if (next === 'searxng' && !saved?.searxngUrl) {
      setWaiting(true)
      return
    }
    setWaiting(false)
    save({ provider: next })
  }

  function commitAddress(): void {
    if (draft === null) return
    const text = draft.trim()
    if (text === '' && !saved?.searxngUrl) return
    if (!isWebAddress(text)) {
      setInvalid(true)
      return
    }
    setInvalid(false)
    if (text === saved?.searxngUrl && !waiting) {
      setDraft(null)
      return
    }
    setWaiting(false)
    save({ provider: 'searxng', searxngUrl: text })
  }

  return (
    <div className="flex flex-col">
      <div className="flex flex-col gap-0.5 pt-4 pb-1">
        <h3 className="text-sm font-medium">Web search</h3>
        <p className="text-[12.5px] text-muted-foreground">
          Search the web for a message when the globe is on
        </p>
      </div>
      {saved && (
        <>
          <SettingRow label="Provider" labelId={ids.provider} hint="Where the searches go">
            <SegmentedControl
              labelledBy={ids.provider}
              value={provider}
              options={providers}
              onChange={choose}
            />
          </SettingRow>
          {provider === 'searxng' && (
            <SettingRow
              label="SearXNG address"
              controlId={ids.address}
              hint={waiting ? 'Enter your SearXNG address to turn it on.' : 'Your own SearXNG server'}
            >
              <input
                id={ids.address}
                type="text"
                value={draft ?? saved?.searxngUrl ?? ''}
                placeholder="http://localhost:8888"
                autoComplete="off"
                spellCheck={false}
                aria-invalid={invalid || undefined}
                onChange={(event) => setDraft(event.target.value)}
                onBlur={commitAddress}
                onKeyDown={(event) => {
                  if (event.key === 'Enter') commitAddress()
                }}
                className="h-8 w-64 rounded-lg border border-border bg-background px-2.5 text-sm outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 aria-invalid:border-destructive"
              />
            </SettingRow>
          )}
        </>
      )}
      {invalid && (
        <p role="alert" className="pb-2 text-xs text-destructive">
          {addressError}
        </p>
      )}
      {failed && (
        <p role="alert" className="pb-2 text-xs text-destructive">
          {"Couldn't save. Try again."}
        </p>
      )}
    </div>
  )
}
