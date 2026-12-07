import { useEffect, useId, useImperativeHandle, useRef, useState } from 'react'
import { ArrowUp, Paperclip, Plus, Square } from 'lucide-react'
import { usePlatform } from '@app/platform/usePlatform'
import type { Attachment, Quote } from '@app/core/generated'
import { QuoteCard } from './QuoteCard'
import { SlashMenu } from './SlashMenu'
import { commandReason, matchCommands, slashOptionId, slashQuery, type SlashCommand } from './slashCommands'
import { Hint } from '@app/ui/Hint'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger
} from '@app/ui/dropdown-menu'
import type { ChipWarning } from '@app/ui/AttachmentChip'
import { FileChip } from '@app/features/runs'
import { useComposerFiles } from './useComposerFiles'
import { composerReducer, sendErrorMessage, type ComposerEvent, type ComposerState } from './composerMachine'

const draftKey = (chatId: string | undefined): string => `chat.draft:${chatId || 'new'}`

const quotesKey = (chatId: string | undefined): string => `chat.quotes:${chatId || 'new'}`

/** One stored item: a quote, or a plain string (the first shape stored) read as a quote without a reply. */
function parseQuote(item: unknown): Quote | null {
  if (typeof item === 'string') return { text: item }
  if (typeof item !== 'object' || item === null || !('text' in item) || typeof item.text !== 'string') {
    return null
  }
  return 'reply' in item && typeof item.reply === 'string'
    ? { text: item.text, reply: item.reply }
    : { text: item.text }
}

/** A stored value that is not a list of quotes reads as no quotes. */
function parseQuotes(raw: string | null): Quote[] {
  if (raw === null) return []
  try {
    const list: unknown = JSON.parse(raw)
    if (!Array.isArray(list)) return []
    const quotes = list.map(parseQuote)
    return quotes.every((q) => q !== null) ? quotes : []
  } catch {
    return []
  }
}

const hasText = (text: string): boolean => /\S/.test(text)

const idle: ComposerState = { status: 'idle' }

interface KeyedState {
  /** The draft key of the chat this send cycle belongs to. */
  key: string
  state: ComposerState
}

export interface ComposerHandle {
  /** Replaces chatId's draft text and quotes with these, discarding what was there (decision 25). */
  fill(chatId: string, text: string, quotes?: Quote[], attachments?: Attachment[]): void
  /** Adds a quote (not when its text equals one there) and focuses the box at the end. */
  quote(chatId: string | undefined, quote: Quote): void
  /** Attaches files to the shown chat. */
  attach(files: File[]): void
}

interface ComposerProps {
  /** Items in the + menu after Attach files. */
  menuItems?: React.ReactNode
  /** Set when the chat's model can't see images: image chips show it and Send waits while one is attached. */
  imageWarning?: ChipWarning | null
  ref?: React.Ref<ComposerHandle>
  chatId: string | undefined
  /** The chat's active run is queued or running: the button stops it, and Enter queues the message. */
  answering: boolean
  onSend(text: string, requestId: string, quotes: Quote[], attachments: string[]): Promise<void>
  onStop(): void
  /** The row under the box: the model button and the context meter. */
  footer: React.ReactNode
  /** Slash commands offered when the draft starts with `/`. */
  commands?: SlashCommand[]
}

/** The message box: a growing textarea with Send (or Stop while answering), its draft kept per chat. */
export function Composer({
  ref,
  chatId,
  answering,
  imageWarning,
  onSend,
  onStop,
  menuItems,
  footer,
  commands = []
}: ComposerProps): React.JSX.Element {
  const { storage } = usePlatform()
  const key = draftKey(chatId)
  const [text, setText] = useState(() => storage.get(key) ?? '')
  const [quotes, setQuotes] = useState(() => parseQuotes(storage.get(quotesKey(chatId))))
  const [shownKey, setShownKey] = useState(key)
  // The send cycle belongs to the chat it started in: another chat starts idle.
  const [machine, setMachine] = useState<KeyedState>({ key, state: idle })
  // The state as of the last event, read by handlers that run before React re-renders (two quick Enters).
  const current = useRef(machine)
  const field = useRef<HTMLTextAreaElement>(null)
  const picker = useRef<HTMLInputElement>(null)
  const composerFiles = useComposerFiles(chatId)
  const { files } = composerFiles

  // The slash menu: open while the draft is just `/letters` and a command matches. Esc closes it for
  // this text, any edit reopens it; the active row restarts at the first one whenever the query changes.
  const menuId = useId()
  const [closedFor, setClosedFor] = useState<string | null>(null)
  const [picked, setPicked] = useState({ query: '', index: 0 })
  const query = slashQuery(text)
  const matches = query === null ? [] : matchCommands(commands, query)
  const menuOpen = matches.length > 0 && closedFor !== text
  const active = picked.query === (query?.name ?? '') ? picked.index : 0

  /** Moves the send cycle of `forKey`'s chat; an event for a chat no longer shown starts from idle there too. */
  const fire = (forKey: string, event: ComposerEvent): ComposerState => {
    const from = current.current.key === forKey ? current.current.state : idle
    current.current = { key: forKey, state: composerReducer(from, event) }
    setMachine(current.current)
    return current.current.state
  }
  const status = (forKey: string): ComposerState =>
    current.current.key === forKey ? current.current.state : idle

  // Another chat: its own draft. Done while rendering, so the old text never shows there.
  if (shownKey !== key) {
    setShownKey(key)
    setText(storage.get(key) ?? '')
    setQuotes(parseQuotes(storage.get(quotesKey(chatId))))
  }
  const shown = machine.key === key ? machine.state : idle

  // The chat shown now, for a send that finishes after the user moved on.
  const shownNow = useRef(key)
  useEffect(() => {
    shownNow.current = key
  }, [key])

  useEffect(() => {
    field.current?.focus()
  }, [chatId])

  function change(next: string): void {
    setText(next)
    setClosedFor(null)
    storage.set(key, next === '' ? null : next)
    fire(key, { type: 'edited' })
  }

  // Bumped by fill: focus the box with the cursor at the end, after the render that shows the new text.
  const [focusEnd, setFocusEnd] = useState(0)
  useEffect(() => {
    const el = field.current
    if (focusEnd === 0 || !el) return
    el.focus()
    el.setSelectionRange(el.value.length, el.value.length)
  }, [focusEnd])

  /** Stored lists are written at once, so storage always holds what the shown chat's chips show. */
  const storedQuotes = (forChatId: string | undefined): Quote[] =>
    parseQuotes(storage.get(quotesKey(forChatId)))

  function changeQuotes(forChatId: string | undefined, next: Quote[]): void {
    storage.set(quotesKey(forChatId), next.length === 0 ? null : JSON.stringify(next))
    if (draftKey(forChatId) === shownNow.current) setQuotes(next)
  }

  useImperativeHandle(ref, () => ({
    fill(forChatId, filled, filledQuotes, filledFiles) {
      const forKey = draftKey(forChatId)
      if (forKey !== shownNow.current) {
        storage.set(forKey, filled)
        changeQuotes(forChatId, filledQuotes ?? [])
        composerFiles.fill(forChatId, filledFiles ?? [])
        return
      }
      change(filled)
      changeQuotes(forChatId, filledQuotes ?? [])
      composerFiles.fill(forChatId, filledFiles ?? [])
      setFocusEnd((n) => n + 1)
    },
    quote(forChatId, quoted) {
      const held = storedQuotes(forChatId)
      if (!held.some((q) => q.text === quoted.text)) {
        changeQuotes(forChatId, [...held, quoted])
      }
      if (draftKey(forChatId) === shownNow.current) setFocusEnd((n) => n + 1)
    },
    attach: attachFiles
  }))

  function attachFiles(added: File[]): void {
    composerFiles.add(added)
    fire(key, { type: 'edited' })
  }

  function removeFile(fileKey: string): void {
    composerFiles.remove(fileKey)
    fire(key, { type: 'edited' })
    field.current?.focus()
  }

  // A replied quote is a message on its own; so is a file that is uploading or done.
  const hasReply = quotes.some((quote) => quote.reply)
  const sendable = hasText(text) || hasReply || files.some((file) => file.status !== 'error')

  // A model without vision can't take a picture: Send waits until the picture goes or the model changes.
  const blocked = !!imageWarning && files.some((file) => file.image && file.status !== 'error')

  async function send(): Promise<void> {
    const sentKey = key
    const sentChatId = chatId
    if (blocked || !sendable || status(sentKey).status === 'sending') return
    const sending = fire(sentKey, { type: 'send', requestId: crypto.randomUUID() })
    if (sending.status !== 'sending') return
    try {
      const attached = await composerFiles.settled()
      if (!hasText(text) && !hasReply && attached.length === 0) {
        fire(sentKey, { type: 'failed', message: 'No file could be attached.' })
        return
      }
      await onSend(
        text,
        sending.requestId,
        quotes,
        attached.map((a) => a.id)
      )
    } catch (error) {
      fire(sentKey, { type: 'failed', message: sendErrorMessage(error) })
      return
    }
    fire(sentKey, { type: 'sent' })
    storage.set(sentKey, null)
    // A new chat has its id by now and shows that chat's (empty) draft; elsewhere the sent text goes.
    if (shownNow.current === sentKey) setText('')
    changeQuotes(sentChatId, [])
    composerFiles.clear(sentChatId)
  }

  function runCommand(command: SlashCommand): void {
    const args = query?.args ?? null
    if (commandReason(command, args) !== null) return
    command.run(args?.trim() ?? '')
    change('')
  }

  function onKeyDown(event: React.KeyboardEvent<HTMLTextAreaElement>): void {
    if (event.nativeEvent.isComposing) return
    if (menuOpen) {
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        event.preventDefault()
        const step = event.key === 'ArrowDown' ? 1 : -1
        setPicked({ query: query?.name ?? '', index: (active + step + matches.length) % matches.length })
        return
      }
      if (event.key === 'Enter' && !event.shiftKey) {
        event.preventDefault()
        runCommand(matches[active])
        return
      }
      if (event.key === 'Escape') {
        event.preventDefault()
        setClosedFor(text)
        return
      }
    }
    if (event.key === 'Enter' && !event.shiftKey) {
      event.preventDefault()
      void send()
    } else if (event.key === 'Escape' && answering) {
      event.preventDefault()
      onStop()
    }
  }

  const sending = shown.status === 'sending'
  return (
    <div className="relative flex flex-col gap-2">
      {menuOpen && (
        <SlashMenu
          id={menuId}
          commands={matches}
          active={active}
          args={query?.args ?? null}
          onPick={runCommand}
        />
      )}
      <div className="flex flex-col gap-1.5 rounded-[18px] border bg-popover p-2 shadow-[0_1px_2px_rgba(24,24,27,0.06)]">
        {files.length > 0 && (
          <ul aria-label="Attached files" className="flex gap-1.5 overflow-x-auto pb-1">
            {files.map((file) => (
              <li key={file.key} className="shrink-0">
                <FileChip
                  name={file.name}
                  status={file.status}
                  image={file.image}
                  attachment={file.attachment}
                  error={file.error}
                  warning={imageWarning && file.image ? imageWarning : undefined}
                  onRemove={() => removeFile(file.key)}
                />
              </li>
            ))}
          </ul>
        )}
        {quotes.length > 0 && (
          <div className="flex max-h-[148px] flex-col gap-1 overflow-y-auto">
            {quotes.map((quote, index) => (
              <QuoteCard
                key={index}
                quote={quote}
                onRemove={() => {
                  changeQuotes(
                    chatId,
                    quotes.filter((_, at) => at !== index)
                  )
                  field.current?.focus()
                }}
              />
            ))}
          </div>
        )}
        <div className="flex items-end gap-1.5">
          <input
            ref={picker}
            type="file"
            multiple
            hidden
            onChange={(event) => {
              attachFiles(Array.from(event.target.files ?? []))
              event.target.value = ''
            }}
          />
          {/* Not modal, like the model and context popovers: a click on another button opens it at once. */}
          <DropdownMenu modal={false}>
            <Hint label="Add files and tools">
              <DropdownMenuTrigger
                aria-label="Add files and tools"
                className="grid size-[34px] shrink-0 place-items-center rounded-[10px] text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring data-popup-open:bg-accent data-popup-open:text-foreground"
              >
                <Plus aria-hidden className="size-[18px]" />
              </DropdownMenuTrigger>
            </Hint>
            <DropdownMenuContent side="top" className="w-72">
              <DropdownMenuItem onClick={() => picker.current?.click()}>
                <Paperclip aria-hidden />
                Attach files
              </DropdownMenuItem>
              {menuItems}
            </DropdownMenuContent>
          </DropdownMenu>
          <label htmlFor="chat-message" className="sr-only">
            Message
          </label>
          <textarea
            id="chat-message"
            ref={field}
            rows={1}
            value={text}
            placeholder={chatId === undefined || chatId === '' ? 'Ask anything…' : 'Reply…'}
            onChange={(event) => change(event.target.value)}
            onKeyDown={onKeyDown}
            onPaste={(event) => {
              const pasted = Array.from(event.clipboardData.files)
              if (pasted.length === 0) return
              event.preventDefault()
              attachFiles(pasted)
            }}
            aria-autocomplete="list"
            aria-controls={menuOpen ? menuId : undefined}
            aria-activedescendant={menuOpen ? slashOptionId(menuId, active) : undefined}
            // Grows with its text up to 8 lines (22 px each, plus padding), then scrolls.
            className="field-sizing-content max-h-[188px] min-w-0 flex-1 resize-none overflow-y-auto bg-transparent px-1 py-1.5 text-[15px] leading-[22px] outline-none placeholder:text-muted-foreground"
          />
          {answering ? (
            <Hint label="Stop" shortcut="Escape">
              <button
                type="button"
                aria-label="Stop (Esc)"
                onClick={onStop}
                className="grid size-[34px] shrink-0 place-items-center rounded-[10px] text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
              >
                <Square aria-hidden className="size-4 fill-current" />
              </button>
            </Hint>
          ) : (
            sendable && (
              <Hint
                label={blocked ? "This model can't see images" : 'Send'}
                shortcut={blocked ? undefined : 'Enter'}
              >
                <button
                  type="button"
                  aria-label={blocked ? 'Send' : 'Send (Enter)'}
                  aria-disabled={blocked ? true : undefined}
                  disabled={sending}
                  onClick={() => void send()}
                  className="grid size-[34px] shrink-0 place-items-center rounded-[10px] text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50 aria-disabled:opacity-50"
                >
                  <ArrowUp aria-hidden className="size-5" strokeWidth={2.4} />
                </button>
              </Hint>
            )
          )}
        </div>
      </div>
      {shown.status === 'failed' && (
        <p role="alert" className="px-1.5 text-sm text-destructive">
          {shown.message}
        </p>
      )}
      {footer}
    </div>
  )
}
