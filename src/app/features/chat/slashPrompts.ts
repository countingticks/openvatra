import type { PromptItem } from '@app/core/generated'
import type { SlashQuery } from './slashCommands'

const marker = '{{text}}'

/** The draft as the name of a prompt and what follows it, which may have several lines; null for anything else. */
export function promptQuery(text: string): SlashQuery | null {
  // NFC: a letter typed with a combining mark is the same letter as in the file's name.
  const found = /^\/([\p{L}\p{M}\p{N}-]*)(?:[ \n]([\s\S]*))?$/u.exec(text.normalize('NFC'))
  return found === null ? null : { name: found[1].toLowerCase(), args: found[2] ?? null }
}

/** By name: those that start with it, then those that hold it; only the exact one once text follows. */
export function matchPrompts(prompts: readonly PromptItem[], query: SlashQuery): PromptItem[] {
  if (query.args !== null) return prompts.filter((prompt) => prompt.name === query.name)
  return [
    ...prompts.filter((prompt) => prompt.name.startsWith(query.name)),
    ...prompts.filter((prompt) => !prompt.name.startsWith(query.name) && prompt.name.includes(query.name))
  ]
}

/** The prompt's text with `typed` in it, and where the caret goes. */
export function fillPrompt(body: string, typed: string): { text: string; caret: number } {
  const added = typed.trim()
  // Not String.replace: `$&` in the typed text would mean something there.
  const parts = body.split(marker)
  if (parts.length > 1) return { text: parts.join(added), caret: parts[0].length + added.length }
  const text = added === '' ? body : `${body}\n\n${added}`
  return { text, caret: text.length }
}
