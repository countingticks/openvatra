/** Only http(s) leaves the app (main enforces the same); anything else is shown as plain text. */
export const isWebUrl = (url: string | undefined): url is string => !!url && /^https?:\/\//i.test(url)
