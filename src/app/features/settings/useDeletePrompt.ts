import { useState } from 'react'
import { draftDropped } from './promptDrafts'
import { refusal } from './refusal'
import { coreApi } from '@app/core/coreApi'
import { useDeletePromptMutation, type PromptItem } from '@app/core/generated'
import { useAppDispatch } from '@app/store/hooks'

/** Where the focus goes when a file's row is gone: the next row of its group, else the previous one, else New. */
export function rowAfter(
  prompts: readonly PromptItem[],
  gone: PromptItem
): { name?: string; persona: boolean } {
  const group = prompts.filter((prompt) => prompt.persona === gone.persona)
  const at = group.findIndex((prompt) => prompt.name === gone.name)
  return { name: (group[at + 1] ?? group[at - 1])?.name, persona: gone.persona }
}

/** Deleting a prompt: the question, and the request after it. A refusal is kept in `problem`. */
export function useDeletePrompt(name: string): {
  asking: boolean
  ask(): void
  keep(): void
  /** Resolves to whether the file is gone. */
  remove(): Promise<boolean>
  deleting: boolean
  problem: string | undefined
  /** Forgets the last refusal, when something else is used. */
  clear(): void
} {
  const dispatch = useAppDispatch()
  const [deletePrompt] = useDeletePromptMutation()
  const [asking, setAsking] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [problem, setProblem] = useState<string>()

  async function remove(): Promise<boolean> {
    setDeleting(true)
    try {
      await deletePrompt({ name }).unwrap()
    } catch (error) {
      const refused = refusal(error)
      // A file that is gone already is what was asked for.
      if (refused?.code !== 'prompt_not_found') {
        setDeleting(false)
        setAsking(false)
        setProblem(refused?.message ?? "Couldn't delete. Try again.")
        return false
      }
    }
    dispatch(
      coreApi.util.updateQueryData('listPrompts', undefined, (list) => {
        list.prompts = list.prompts.filter((item) => item.name !== name)
      })
    )
    dispatch(draftDropped(`edit:${name}`))
    return true
  }

  return {
    asking,
    ask: () => {
      setProblem(undefined)
      setAsking(true)
    },
    keep: () => setAsking(false),
    remove,
    deleting,
    problem,
    clear: () => setProblem(undefined)
  }
}
