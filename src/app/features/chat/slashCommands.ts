export interface SlashCommand {
  name: string
  description: string
  /** Why it can't run now, or null when it can. */
  disabled: string | null
  run(): void
}

/** The letters after a leading `/`, lowercased, when the whole draft is just that; else null. */
export function slashQuery(text: string): string | null {
  return /^\/[a-z]*$/i.test(text) ? text.slice(1).toLowerCase() : null
}

export function matchCommands(commands: SlashCommand[], query: string): SlashCommand[] {
  return commands.filter((command) => command.name.startsWith(query))
}

/** The DOM id of a menu row, for the box's `aria-activedescendant`. */
export const slashOptionId = (menuId: string, index: number): string => `${menuId}-${index}`
