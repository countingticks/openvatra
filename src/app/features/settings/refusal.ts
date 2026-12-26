/** Core's code and words for a request it refused; undefined for any other failure. */
export function refusal(error: unknown): { code: string; message: string } | undefined {
  if (typeof error !== 'object' || error === null || !('data' in error)) return undefined
  const { data } = error
  if (typeof data !== 'object' || data === null) return undefined
  const { error: code, message } = data as Record<string, unknown>
  return typeof code === 'string' && typeof message === 'string' ? { code, message } : undefined
}
