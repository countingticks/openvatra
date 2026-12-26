/** An IPC error's own words: Electron puts "Error invoking remote method '…': Error: " in front of main's message. */
export function ipcErrorText(error: unknown): string {
  const message = error instanceof Error ? error.message : String(error)
  return message.replace(/^Error invoking remote method '[^']*': (?:Error: )?/, '')
}
