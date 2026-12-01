export interface SlashCommand {
  name: string
  description: string
  /** Shown after the name while arguments are typed, e.g. '[focus]'. */
  hint?: string
  /** Why it can't run now, or null when it can. */
  disabled: string | null
  /** Why these arguments can't run, or null; absent = any arguments run. */
  checkArgs?(args: string): string | null
  run(args: string): void
}

export interface SlashQuery {
  name: string
  /** The text after the first space; null while only the name is typed. */
  args: string | null
}

/** The draft as a command: `/letters`, or `/letters <rest>` on one line; null for anything else. */
export function slashQuery(text: string): SlashQuery | null {
  const found = /^\/([a-z]*)(?: ([^\r\n]*))?$/i.exec(text)
  return found === null ? null : { name: found[1].toLowerCase(), args: found[2] ?? null }
}

/** The commands the draft names: by prefix while only the name is typed, only the exact name once arguments follow. */
export function matchCommands(commands: SlashCommand[], query: SlashQuery): SlashCommand[] {
  return commands.filter((command) =>
    query.args === null ? command.name.startsWith(query.name) : command.name === query.name
  )
}

/** Why a row can't run: its own reason, or, while arguments are typed, what is wrong with them; else null. */
export function commandReason(command: SlashCommand, args: string | null): string | null {
  return command.disabled ?? (args === null ? null : (command.checkArgs?.(args) ?? null))
}

/** The DOM id of a menu row, for the box's `aria-activedescendant`. */
export const slashOptionId = (menuId: string, index: number): string => `${menuId}-${index}`
