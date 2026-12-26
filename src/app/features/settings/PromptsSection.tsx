import { useLayoutEffect, useRef, useState } from 'react'
import { Plus } from 'lucide-react'
import { PromptEditor } from './PromptEditor'
import { draftKey, selectPromptDrafts, type PromptDraft } from './promptDrafts'
import { PromptRow } from './PromptRow'
import { rowAfter } from './useDeletePrompt'
import { Button } from '@app/ui/button'
import { SettingGroup } from '@app/ui/SettingGroup'
import { SettingRow } from '@app/ui/SettingRow'
import { useListPromptsQuery, type PromptItem } from '@app/core/generated'
import { usePlatform } from '@app/platform/usePlatform'
import { useAppDispatch, useAppSelector } from '@app/store/hooks'
import { promptsPageOpened, selectPromptsPage } from '@app/store/uiSlice'
import { cn } from '@app/lib/utils'

const groups = [
  {
    persona: false,
    title: 'Prompts',
    add: 'New prompt',
    hint: 'Type / in the message box to use one',
    none: 'No prompts yet'
  },
  {
    persona: true,
    title: 'Personas',
    add: 'New persona',
    hint: 'Instructions a chat can take, chosen in the model menu',
    none: 'No personas yet'
  }
]

type Drafts = ReturnType<typeof selectPromptDrafts>

/** The files, and in their places the drafts whose file is gone, so they stay within reach. */
function withLostDrafts(prompts: PromptItem[], drafts: Drafts): PromptItem[] {
  const all = [...prompts]
  for (const [key, draft] of Object.entries(drafts) as [string, PromptDraft][]) {
    if (!key.startsWith('edit:')) continue
    const name = key.slice('edit:'.length)
    if (prompts.some((prompt) => prompt.name === name)) continue
    const at = all.findIndex((prompt) => prompt.name > name)
    all.splice(at < 0 ? all.length : at, 0, { ...draft, name, updatedAt: 0 })
  }
  return all
}

/** Settings → Prompts: the saved prompts and personas, which are files of the user's. */
export function PromptsSection(): React.JSX.Element {
  const dispatch = useAppDispatch()
  const page = useAppSelector(selectPromptsPage)
  // Files change outside the app, so a kept answer is only what to show while core is asked again.
  const { data, isError, refetch } = useListPromptsQuery(undefined, { refetchOnMountOrArgChange: true })
  // Which way the page last moved; null for the page the section first shows, which only fades in with the section.
  const [seen, setSeen] = useState<{ page: typeof page; slide: 'right' | 'left' | null }>({
    page,
    slide: null
  })
  if (seen.page !== page) setSeen({ page, slide: page.page === 'list' ? 'left' : 'right' })
  const drafts = useAppSelector(selectPromptDrafts)
  const prompts = withLostDrafts(data?.prompts ?? [], drafts)

  // Back from the editor the list takes the focus on the row it was about, or on its group's New. Through the nav
  // the focus stays where it is.
  const list = useRef<HTMLDivElement>(null)
  const last = useRef(page)
  const done = useRef<{ name?: string; persona: boolean } | null>(null)
  /** The row, or else its group's New, takes the focus. */
  function focusRow({ name, persona }: { name?: string; persona: boolean }): void {
    const buttons = [...(list.current?.querySelectorAll('button') ?? [])]
    const target =
      buttons.find((button) => name !== undefined && button.dataset.prompt === name) ??
      buttons.find((button) => button.dataset.new === String(persona))
    target?.focus({ preventScroll: true })
  }
  // A row deleted in the list: state, so the focus moves once the row is gone from the page.
  const [afterDelete, setAfterDelete] = useState<{ name?: string; persona: boolean }>()
  useLayoutEffect(() => {
    if (afterDelete) focusRow(afterDelete)
  }, [afterDelete])
  useLayoutEffect(() => {
    const from = last.current
    last.current = page
    const asked = done.current
    done.current = null
    if (page.page !== 'list' || from.page === 'list') return
    const active = document.activeElement
    if (!asked && active && active !== document.body) return
    const name = asked ? asked.name : from.page === 'edit' ? from.name : undefined
    const persona =
      asked?.persona ??
      (from.page === 'new' ? from.persona : !!prompts.find((prompt) => prompt.name === name)?.persona)
    focusRow({ name, persona })
  })

  const slide =
    seen.slide === 'right'
      ? 'animate-in duration-180 ease-(--panel-ease) fade-in-0 slide-in-from-right-3'
      : seen.slide === 'left'
        ? 'animate-in duration-180 ease-(--panel-ease) fade-in-0 slide-in-from-left-3'
        : undefined

  // A saved file's editor needs the list; a new one doesn't.
  if (page.page === 'new' || (page.page === 'edit' && data)) {
    return (
      <div key="editor" className={cn('flex flex-col', slide)}>
        <PromptEditor
          key={draftKey(page)}
          page={page}
          prompts={data?.prompts ?? []}
          onDone={(focus) => {
            done.current = focus
            dispatch(promptsPageOpened({ page: 'list' }))
          }}
        />
      </div>
    )
  }

  // Nothing while the first answer is on its way: empty groups would say there are no prompts.
  if (!data && !isError) return <div className="flex flex-col" />

  return (
    <div key="list" ref={list} className={cn('flex flex-col', slide)}>
      {data ? (
        groups.map((group) => (
          <PromptGroup
            key={group.title}
            {...group}
            prompts={prompts.filter((prompt) => prompt.persona === group.persona)}
            drafts={drafts}
            onDeleted={(gone) => setAfterDelete(rowAfter(prompts, gone))}
            onNew={() => dispatch(promptsPageOpened({ page: 'new', persona: group.persona }))}
            onOpen={(name) => dispatch(promptsPageOpened({ page: 'edit', name }))}
          />
        ))
      ) : (
        <div role="alert" className="flex items-center justify-center gap-2 py-6 text-sm">
          <span className="text-muted-foreground">Prompts couldn&apos;t be loaded</span>
          <Button variant="outline" size="sm" onClick={() => void refetch()}>
            Try again
          </Button>
        </div>
      )}
      <PromptFiles />
    </div>
  )
}

function PromptGroup({
  title,
  add,
  hint,
  none,
  persona,
  prompts,
  drafts,
  onNew,
  onOpen,
  onDeleted
}: {
  title: string
  add: string
  hint: string
  none: string
  persona: boolean
  prompts: PromptItem[]
  drafts: Drafts
  onNew: () => void
  onOpen: (name: string) => void
  onDeleted: (prompt: PromptItem) => void
}): React.JSX.Element {
  return (
    <SettingGroup
      title={title}
      action={
        <Button
          variant="ghost"
          size="sm"
          className="-mr-2.5 text-muted-foreground"
          data-new={persona}
          onClick={onNew}
        >
          <Plus aria-hidden />
          {add}
        </Button>
      }
    >
      <p className="mb-1 text-[12.5px] text-muted-foreground">{hint}</p>
      {prompts.length > 0 ? (
        <ul className="flex flex-col">
          {prompts.map((prompt) => (
            <PromptRow
              key={prompt.name}
              prompt={prompt}
              unsaved={drafts[`edit:${prompt.name}`] !== undefined}
              onOpen={() => onOpen(prompt.name)}
              onDeleted={() => onDeleted(prompt)}
            />
          ))}
        </ul>
      ) : (
        <p className="py-3 text-[13px] text-muted-foreground">{none}</p>
      )}
    </SettingGroup>
  )
}

/** The way to the folder, where there is one to open. */
function PromptFiles(): React.JSX.Element | null {
  const { files } = usePlatform()
  const [failed, setFailed] = useState(false)
  if (!files) return null

  async function open(): Promise<void> {
    setFailed(false)
    try {
      await files?.openFolder('prompts')
    } catch {
      setFailed(true)
    }
  }

  return (
    <SettingGroup title="Files">
      <SettingRow
        label="Folder"
        hint="Each prompt is a Markdown file that other editors can change too"
        message={
          failed
            ? { text: 'That folder could not be opened.', role: 'alert', tone: 'destructive' }
            : undefined
        }
      >
        <Button variant="outline" size="sm" aria-label="Open the prompts folder" onClick={() => void open()}>
          Open folder
        </Button>
      </SettingRow>
    </SettingGroup>
  )
}
