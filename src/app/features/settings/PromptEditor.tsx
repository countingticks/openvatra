import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import {
  draftDropped,
  draftKept,
  draftKey,
  maxPersonaText,
  maxPromptText,
  selectPromptDrafts,
  textLength,
  type PromptDraft
} from './promptDrafts'
import { DeletePrompt } from './DeletePrompt'
import { refusal } from './refusal'
import { textField } from './textField'
import { rowAfter, useDeletePrompt } from './useDeletePrompt'
import { Button } from '@app/ui/button'
import { coreApi } from '@app/core/coreApi'
import { useCreatePromptMutation, useUpdatePromptMutation, type PromptItem } from '@app/core/generated'
import { useAppDispatch, useAppSelector } from '@app/store/hooks'
import type { PromptsPage } from '@app/store/uiSlice'
import { cn } from '@app/lib/utils'

const empty = { name: '', description: '', body: '' }
const label = 'mb-1.5 block text-[13.5px] font-medium'
const hint = 'mt-1.5 text-[12.5px] text-muted-foreground'
const problemText = 'mt-1.5 text-xs text-destructive select-text'

/** One prompt or persona: a saved one, or a new one. Name and text are only valid together, so Save saves. */
export function PromptEditor({
  page,
  prompts,
  onDone
}: {
  page: Exclude<PromptsPage, { page: 'list' }>
  prompts: readonly PromptItem[]
  /** Leaves the editor; `name`: the row that takes the focus, absent = the group's New. */
  onDone(focus: { name?: string; persona: boolean }): void
}): React.JSX.Element {
  const dispatch = useAppDispatch()
  const key = draftKey(page)
  const draft = useAppSelector(selectPromptDrafts)[key]
  const file = page.page === 'edit' ? prompts.find((prompt) => prompt.name === page.name) : undefined
  const values: PromptDraft = draft ??
    (file && {
      name: file.name,
      description: file.description,
      body: file.body,
      persona: file.persona
    }) ?? { ...empty, persona: page.page === 'new' && page.persona }
  const [createPrompt] = useCreatePromptMutation()
  const [updatePrompt] = useUpdatePromptMutation()
  const [saving, setSaving] = useState(false)
  const [nameProblem, setNameProblem] = useState<string>()
  const [failed, setFailed] = useState(false)
  const nameField = useRef<HTMLInputElement>(null)
  const deletion = useDeletePrompt(file?.name ?? '')
  const deleteButton = useRef<HTMLButtonElement>(null)
  // Keep gives the focus back to the button the question took the place of.
  const kept = useRef(false)
  useLayoutEffect(() => {
    if (deletion.asking || !kept.current) return
    kept.current = false
    deleteButton.current?.focus()
  }, [deletion.asking])
  const nameId = useId()
  const nameNoteId = useId()
  const descriptionId = useId()
  const bodyId = useId()
  const bodyNoteId = useId()

  const limit = values.persona ? maxPersonaText : maxPromptText
  const length = textLength(values.body)
  const tooLong = length > limit
  const canSave =
    draft !== undefined &&
    !saving &&
    !deletion.asking &&
    values.name.trim() !== '' &&
    values.body.trim() !== '' &&
    !tooLong

  // A save goes on after the editor is left, but then nothing may move.
  const shown = useRef(true)
  useEffect(() => {
    shown.current = true
    return () => {
      shown.current = false
    }
  }, [])

  const isNew = page.page === 'new'
  useLayoutEffect(() => {
    if (isNew) nameField.current?.focus({ preventScroll: true })
  }, [isNew])

  // Nothing typed and nothing to show: the file went, or can't be used any more.
  const lost = page.page === 'edit' && !draft && !saving && !deletion.deleting && (!file || !!file.problem)
  const persona = useRef(values.persona)
  useLayoutEffect(() => {
    if (lost) onDone({ name: page.page === 'edit' ? page.name : undefined, persona: persona.current })
    else persona.current = values.persona
  })

  function change(next: Partial<PromptDraft>): void {
    const edited = { ...values, ...next }
    const same = file
      ? edited.name === file.name && edited.description === file.description && edited.body === file.body
      : page.page === 'new' && !edited.name && !edited.description && !edited.body
    dispatch(same ? draftDropped(key) : draftKept({ key, draft: edited }))
    setNameProblem(undefined)
    setFailed(false)
    deletion.clear()
  }

  async function remove(): Promise<void> {
    if (!file) return
    const next = rowAfter(prompts, file)
    if ((await deletion.remove()) && shown.current) onDone(next)
  }

  async function save(): Promise<void> {
    if (!canSave) return
    const body = { ...values }
    const old = page.page === 'edit' ? page.name : undefined
    const create = (): Promise<PromptItem> => createPrompt({ createPrompt: body }).unwrap()
    setSaving(true)
    setNameProblem(undefined)
    setFailed(false)
    deletion.clear()
    try {
      const saved =
        old !== undefined && file
          ? await updatePrompt({ name: old, body })
              .unwrap()
              .catch((error: unknown) => {
                // The file went in between: what was typed makes it again.
                if (refusal(error)?.code !== 'prompt_not_found') throw error
                return create()
              })
          : await create()
      dispatch(
        coreApi.util.updateQueryData('listPrompts', undefined, (list) => {
          list.prompts = list.prompts.filter((item) => item.name !== old && item.name !== saved.name)
          list.prompts.push(saved)
          list.prompts.sort((a, b) => (a.name < b.name ? -1 : 1))
        })
      )
      dispatch(draftDropped(key))
      if (shown.current) onDone({ name: saved.name, persona: saved.persona })
    } catch (error) {
      setSaving(false)
      const refused = refusal(error)
      if (refused?.code === 'prompt_exists' || refused?.code === 'bad_prompt') {
        setNameProblem(refused.message)
        nameField.current?.focus()
      } else setFailed(true)
    }
  }

  // On the window, not on the fields: Back and the header are part of the page too.
  useEffect(() => {
    function onKey(event: KeyboardEvent): void {
      if (!event.ctrlKey || event.altKey || event.shiftKey || event.key.toLowerCase() !== 's') return
      event.preventDefault()
      if (!event.isComposing) void save()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })

  return (
    <div className="flex flex-col gap-4 pt-0.5">
      <div>
        <label htmlFor={nameId} className={label}>
          Name
        </label>
        <input
          ref={nameField}
          id={nameId}
          className={cn(textField, 'w-full')}
          value={values.name}
          readOnly={saving}
          spellCheck={false}
          autoComplete="off"
          aria-invalid={nameProblem !== undefined}
          aria-describedby={nameNoteId}
          onChange={(event) => change({ name: event.target.value })}
        />
        {nameProblem ? (
          <p id={nameNoteId} role="alert" className={problemText}>
            {nameProblem}
          </p>
        ) : (
          <p id={nameNoteId} className={hint}>
            Small letters, digits and hyphens
            {!values.persona && `. Typed as /${values.name || 'name'}`}
          </p>
        )}
      </div>

      <div>
        <label htmlFor={descriptionId} className={label}>
          Description
        </label>
        <input
          id={descriptionId}
          className={cn(textField, 'w-full')}
          value={values.description}
          readOnly={saving}
          maxLength={120}
          autoComplete="off"
          placeholder="Optional"
          onChange={(event) => change({ description: event.target.value })}
        />
      </div>

      <div>
        <label htmlFor={bodyId} className={label}>
          {values.persona ? 'Instructions' : 'Text'}
        </label>
        <textarea
          id={bodyId}
          className="block field-sizing-content max-h-[min(256px,calc((100vh-48px)*0.4))] min-h-[190px] w-full resize-none overflow-y-auto rounded-md border border-input bg-transparent px-2.5 py-2 text-[13px] outline-none aria-invalid:border-destructive"
          value={values.body}
          readOnly={saving}
          aria-invalid={tooLong}
          aria-describedby={bodyNoteId}
          onChange={(event) => change({ body: event.target.value })}
        />
        {tooLong ? (
          <p id={bodyNoteId} className={cn(problemText, 'tabular-nums')}>
            {length.toLocaleString('en-US')} of {limit.toLocaleString('en-US')} characters
          </p>
        ) : (
          <p id={bodyNoteId} className={hint}>
            {values.persona
              ? 'Added after the instructions of Settings and of the project'
              : 'Put {{text}} where the cursor, or what you type after the name, goes'}
          </p>
        )}
      </div>

      {file && deletion.asking ? (
        <DeletePrompt
          name={file.name}
          persona={file.persona}
          deleting={deletion.deleting}
          onDelete={() => void remove()}
          onKeep={() => {
            kept.current = true
            deletion.keep()
          }}
        />
      ) : (
        <div className="flex items-center justify-end gap-2">
          {file && (
            <Button
              ref={deleteButton}
              variant="ghost"
              size="sm"
              className="mr-auto -ml-2.5 text-destructive"
              disabled={saving}
              onClick={deletion.ask}
            >
              Delete…
            </Button>
          )}
          {(failed || deletion.problem) && (
            <p role="alert" className="text-xs text-destructive select-text">
              {failed ? "Couldn't save. Try again." : deletion.problem}
            </p>
          )}
          <Button
            variant="ghost"
            size="sm"
            disabled={saving}
            onClick={() => {
              dispatch(draftDropped(key))
              onDone({ name: file && page.page === 'edit' ? page.name : undefined, persona: values.persona })
            }}
          >
            Cancel
          </Button>
          <Button size="sm" disabled={!canSave} onClick={() => void save()}>
            Save
          </Button>
        </div>
      )}
    </div>
  )
}
