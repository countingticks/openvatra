import { useId, useState } from 'react'
import {
  useDeleteSearchKeyMutation,
  useGetConfigSearchQuery,
  useGetSearchQuery,
  useSetSearchKeyMutation,
  useTestSearchMutation,
  type SearchSettings
} from '@app/core/generated'
import { useAppDispatch } from '@app/store/hooks'
import { Button } from '@app/ui/button'
import { Dropdown, type DropdownOption } from '@app/ui/Dropdown'
import { SettingRow } from './SettingRow'
import { updateSearchSettings } from './searchSettings'

type Provider = SearchSettings['provider']
type KeyedProvider = Extract<Provider, 'brave' | 'google' | 'tavily'>

const providers: readonly DropdownOption<Provider>[] = [
  { value: 'none', label: 'None', hint: 'Web search is off' },
  { value: 'duckduckgo', label: 'DuckDuckGo', hint: 'No key needed; it may turn searches away at times' },
  { value: 'brave', label: 'Brave Search', hint: 'Needs a key from brave.com/search/api' },
  { value: 'google', label: 'Google (Serper)', hint: "Google's results; needs a key from serper.dev" },
  { value: 'tavily', label: 'Tavily', hint: 'Search made for AI; needs a key from tavily.com' },
  { value: 'searxng', label: 'SearXNG', hint: 'Your own SearXNG server' }
]

/** The key field's label for each provider that needs one. */
const keyLabels: Record<KeyedProvider, string> = {
  brave: 'Brave Search key',
  google: 'Serper key',
  tavily: 'Tavily key'
}

const isKeyed = (provider: Provider): provider is KeyedProvider => provider in keyLabels

const addressError = 'Enter an http:// or https:// address.'

function isWebAddress(text: string): boolean {
  try {
    const { protocol } = new URL(text)
    return protocol === 'http:' || protocol === 'https:'
  } catch {
    return false
  }
}

/** core's own sentence for a refused request, when it sent one. */
function coreMessage(error: unknown): string | undefined {
  const { status, data } = (error ?? {}) as { status?: unknown; data?: { message?: unknown } }
  return status === 400 && typeof data?.message === 'string' ? data.message : undefined
}

/** Settings › Chat › Web search: which search the globe uses, and the SearXNG address it needs. */
export function WebSearchSettings(): React.JSX.Element {
  const dispatch = useAppDispatch()
  const { data } = useGetConfigSearchQuery()
  const saved = data?.value
  const keySet = useGetSearchQuery().data?.keySet ?? false
  const [setKey] = useSetSearchKeyMutation()
  const [removeKey] = useDeleteSearchKeyMutation()
  const [runTest, { isLoading: testing }] = useTestSearchMutation()
  // SearXNG chosen with no address yet: shown, but not saved until there is an address to use.
  const [waiting, setWaiting] = useState(false)
  // The address as typed; null shows what core has.
  const [draft, setDraft] = useState<string | null>(null)
  const [invalid, setInvalid] = useState(false)
  const [failed, setFailed] = useState(false)
  // The key as typed: it lives only here and in the input, and is gone once core has it.
  const [keyDraft, setKeyDraft] = useState('')
  const [replacing, setReplacing] = useState(false)
  const [keyError, setKeyError] = useState<string | null>(null)
  // The answer to Test, with the setup it was for: it goes away when the setup changes.
  const [keyChanges, setKeyChanges] = useState(0)
  const [tested, setTested] = useState<{ setup: string; ok: boolean; message: string }>()
  const ids = { provider: useId(), address: useId(), key: useId() }

  const provider: Provider = waiting ? 'searxng' : (saved?.provider ?? 'none')
  const keyed = isKeyed(provider) ? provider : null

  const setup = `${saved?.provider}|${saved?.searxngUrl}|${keySet}|${keyChanges}`

  function saveKey(): void {
    if (keyed === null || keyDraft.trim() === '') return
    setKeyError(null)
    setKey({ provider: keyed, body: { key: keyDraft } })
      .unwrap()
      .then(
        () => {
          setKeyDraft('')
          setReplacing(false)
          setKeyChanges((count) => count + 1)
        },
        (error: unknown) => setKeyError(coreMessage(error) ?? "Couldn't save the key. Try again.")
      )
  }

  function deleteKey(): void {
    if (keyed === null) return
    setKeyError(null)
    removeKey({ provider: keyed })
      .unwrap()
      .then(
        () => {
          setReplacing(false)
          setKeyChanges((count) => count + 1)
        },
        () => setKeyError("Couldn't remove the key. Try again.")
      )
  }

  function test(): void {
    runTest()
      .unwrap()
      .then(
        (answer) => setTested({ setup, ...answer }),
        () => setTested({ setup, ok: false, message: "Couldn't reach core." })
      )
  }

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
    // A key typed for one provider never goes to another.
    setKeyDraft('')
    setReplacing(false)
    setKeyError(null)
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
            <Dropdown
              labelledBy={ids.provider}
              value={provider}
              options={providers}
              onChange={choose}
              className="w-48"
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
          {keyed !== null && (
            <SettingRow
              label={keyLabels[keyed]}
              controlId={keySet && !replacing ? undefined : ids.key}
              hint={keySet && !replacing ? 'Key saved' : 'Stored encrypted on this PC'}
            >
              {keySet && !replacing ? (
                <div className="flex gap-2">
                  <Button variant="outline" size="sm" onClick={() => setReplacing(true)}>
                    Replace
                  </Button>
                  <Button variant="outline" size="sm" onClick={deleteKey}>
                    Remove
                  </Button>
                </div>
              ) : (
                <div className="flex gap-2">
                  <input
                    id={ids.key}
                    type="password"
                    value={keyDraft}
                    autoComplete="off"
                    spellCheck={false}
                    aria-invalid={keyError !== null || undefined}
                    onChange={(event) => setKeyDraft(event.target.value)}
                    onKeyDown={(event) => {
                      if (event.key === 'Enter') saveKey()
                    }}
                    className="h-8 w-52 rounded-lg border border-border bg-background px-2.5 text-sm outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 aria-invalid:border-destructive"
                  />
                  <Button size="sm" disabled={keyDraft.trim() === ''} onClick={saveKey}>
                    Save
                  </Button>
                  {keySet && (
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => {
                        setReplacing(false)
                        setKeyDraft('')
                        setKeyError(null)
                      }}
                    >
                      Cancel
                    </Button>
                  )}
                </div>
              )}
            </SettingRow>
          )}
          {provider !== 'none' && (
            <SettingRow label="Test" hint="Try a search with this setup">
              <div className="flex items-center gap-3">
                {tested?.setup === setup && (
                  <p
                    role="status"
                    className={tested.ok ? 'text-xs text-muted-foreground' : 'text-xs text-destructive'}
                  >
                    {tested.message}
                  </p>
                )}
                <Button variant="outline" size="sm" disabled={testing} onClick={test}>
                  {testing ? 'Testing…' : 'Test'}
                </Button>
              </div>
            </SettingRow>
          )}
        </>
      )}
      {keyError && (
        <p role="alert" className="pb-2 text-xs text-destructive">
          {keyError}
        </p>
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
