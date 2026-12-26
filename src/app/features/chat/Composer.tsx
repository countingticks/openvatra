import { useEffect, useId, useImperativeHandle, useRef, useState } from 'react'
import { ArrowUp, Paperclip, Plus, Square } from 'lucide-react'
import type { Attachment, PromptItem, Quote } from '@app/core/generated'
import { QuoteCard } from './QuoteCard'
import { SlashMenu, type SlashRow } from './SlashMenu'
import { commandReason, matchCommands, slashOptionId, slashQuery, type SlashCommand } from './slashCommands'
import { fillPrompt, matchPrompts, promptQuery } from './slashPrompts'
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
import { draftKey, isLeft, quotesKey, sameBox, useComposerStorage, type Box } from './composerStorage'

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

const rowKey = (row: SlashRow): string =>
  row.kind === 'command'
    ? `command:${row.command.name}`
    : row.kind === 'prompt'
      ? `prompt:${row.prompt.name}`
      : 'new'

/** Puts the caret at `at` and brings it into view: setting the selection doesn't scroll, taking the focus does. */
function showCaret(el: HTMLTextAreaElement, at: number): void {
  el.setSelectionRange(at, at)
  el.blur()
  el.focus()
}

const idle: ComposerState = { status: 'idle' }

interface BoxState {
  /** The draft of the chat this send cycle belongs to. */
  box: Box
  state: ComposerState
}

export interface ComposerHandle {
  /** Replaces chatId's draft text and quotes with these, discarding what was there (decision 25). */
  fill(chatId: string, text: string, quotes?: Quote[], attachments?: Attachment[]): void
  /** Adds a quote (not when its text equals one there) and focuses the box at the end. */
  quote(chatId: string | undefined, quote: Quote): void
  /** Attaches files to the shown chat. */
  attach(files: File[]): void
  /** Puts the focus in the box, at the end of its text. */
  focus(): void
}

interface ComposerProps {
  /** Items in the + menu after Attach files. */
  menuItems?: React.ReactNode
  /** Set when the chat's model can't see images: image chips show it and Send waits while one is attached. */
  imageWarning?: ChipWarning | null
  ref?: React.Ref<ComposerHandle>
  chatId: string | undefined
  /** The project of a new chat: going to another one is going to another new chat, which takes the focus too. */
  projectId?: string
  /** The chat is a temporary one: nothing in the box is written to disk. */
  temporary?: boolean
  /** The chat's active run is queued or running: the button stops it, and Enter queues the message. */
  answering: boolean
  onSend(text: string, requestId: string, quotes: Quote[], attachments: string[]): Promise<void>
  onStop(): void
  /** The row under the box: the model button and the context meter. */
  footer: React.ReactNode
  /** An error of something other than sending, shown where a send's is. */
  problem?: string
  /** Stands left in the row under the box while no send error does. */
  notice?: React.ReactNode
  /** Slash commands offered when the draft starts with `/`. */
  commands?: SlashCommand[]
  /** Saved prompts for the slash menu; undefined while they aren't known. */
  prompts?: readonly PromptItem[]
  /** *New prompt…* was picked. */
  onNewPrompt?(): void
  /** The draft has just become a `/…`: a moment to read the prompts again. */
  onSlash?(): void
  /** Told when a send starts, its wait for uploads included, and when it ends. */
  onSending?(sending: boolean): void
  /** On mount, take the focus only when nothing else has it. Default false: take it, as a chat opening does. */
  yieldFocus?: boolean
}

/** The message box: a growing textarea with Send (or Stop while answering), its draft kept per chat. */
export function Composer({
  ref,
  chatId,
  projectId,
  temporary = false,
  answering,
  imageWarning,
  onSend,
  onStop,
  menuItems,
  footer,
  problem,
  notice,
  commands = [],
  prompts,
  onNewPrompt,
  onSlash,
  onSending,
  yieldFocus = false
}: ComposerProps): React.JSX.Element {
  const storage = useComposerStorage(temporary)
  const key = draftKey(chatId)
  const box: Box = { key, storage }
  const [text, setText] = useState(() => storage.get(key) ?? '')
  const [quotes, setQuotes] = useState(() => parseQuotes(storage.get(quotesKey(chatId))))
  const [shownBox, setShownBox] = useState(box)
  // The send cycle belongs to the chat it started in: another chat starts idle.
  const [machine, setMachine] = useState<BoxState>({ box, state: idle })
  // The state as of the last event, read by handlers that run before React re-renders (two quick Enters).
  const current = useRef(machine)
  const field = useRef<HTMLTextAreaElement>(null)
  const picker = useRef<HTMLInputElement>(null)
  const composerFiles = useComposerFiles(chatId, storage)
  const { files } = composerFiles

  // The slash menu: open while the draft is a `/name` that a command or a prompt matches. Esc closes it for this
  // text, any edit reopens it; the active row restarts at the first one whenever the name changes.
  const menuId = useId()
  const [closedFor, setClosedFor] = useState<string | null>(null)
  const [picked, setPicked] = useState<{ query: string; key: string } | null>(null)
  const asCommand = slashQuery(text)
  const asPrompt = promptQuery(text)
  const rows: SlashRow[] = [
    ...(asCommand === null ? [] : matchCommands(commands, asCommand)).map((command): SlashRow => ({
      kind: 'command',
      command
    })),
    ...(asPrompt === null ? [] : matchPrompts(prompts ?? [], asPrompt)).map((prompt): SlashRow => ({
      kind: 'prompt',
      prompt
    })),
    ...(text === '/' && prompts?.length === 0 && onNewPrompt ? [{ kind: 'new' } as const] : [])
  ]
  const args = asPrompt?.args ?? null
  const menuOpen = rows.length > 0 && closedFor !== text
  const queried = asPrompt?.name ?? ''
  const at = picked?.query === queried ? rows.findIndex((row) => rowKey(row) === picked.key) : -1
  const active = Math.max(at, 0)
  // The active row is remembered by what it is, so that a list read again doesn't move the choice.
  const activeKey = rows.length > 0 ? rowKey(rows[active]) : null
  if (activeKey === null ? picked !== null : picked?.query !== queried || picked.key !== activeKey) {
    setPicked(activeKey === null ? null : { query: queried, key: activeKey })
  }
  // While an input method composes, a click on a row does nothing, as no key does.
  const composing = useRef(false)

  const status = (of: Box): ComposerState => (sameBox(current.current.box, of) ? current.current.state : idle)
  /** Moves the send cycle of this box; an event for a chat no longer shown starts from idle there too. */
  const fire = (of: Box, event: ComposerEvent): ComposerState => {
    current.current = { box: of, state: composerReducer(status(of), event) }
    setMachine(current.current)
    return current.current.state
  }

  // Another chat: its own draft. Done while rendering, so the old text never shows there.
  if (!sameBox(shownBox, box)) {
    setShownBox(box)
    setText(storage.get(key) ?? '')
    setQuotes(parseQuotes(storage.get(quotesKey(chatId))))
  }
  const shown = sameBox(machine.box, box) ? machine.state : idle
  const isSending = shown.status === 'sending'
  const error = shown.status === 'failed' ? shown.message : problem
  useEffect(() => onSending?.(isSending), [isSending, onSending])

  // The chat shown now, for a send that finishes after the user moved on.
  const shownNow = useRef(box)
  useEffect(() => {
    shownNow.current = { key, storage }
  }, [key, storage])

  // Only the first mount may yield: a change of chat focuses the field as always.
  const [yieldsAtMount] = useState(yieldFocus)
  const mounted = useRef(false)
  useEffect(() => {
    const first = !mounted.current
    mounted.current = true
    const { activeElement } = document
    if (first && yieldsAtMount && activeElement !== null && activeElement !== document.body) return
    field.current?.focus()
  }, [chatId, projectId, yieldsAtMount])

  function change(next: string): void {
    if (next.startsWith('/') && !text.startsWith('/')) onSlash?.()
    setText(next)
    setClosedFor(null)
    storage.set(key, next === '' ? null : next)
    fire(box, { type: 'edited' })
  }

  // Bumped by fill: focus the box with the cursor at the end, after the render that shows the new text.
  const [focusEnd, setFocusEnd] = useState(0)
  useEffect(() => {
    const el = field.current
    if (focusEnd === 0 || !el) return
    el.focus()
    el.setSelectionRange(el.value.length, el.value.length)
  }, [focusEnd])

  // Where a prompt's text put the caret, after the render that shows the text.
  const [caretAt, setCaretAt] = useState<{ at: number } | null>(null)
  useEffect(() => {
    if (caretAt !== null && field.current) showCaret(field.current, caretAt.at)
  }, [caretAt])

  /** Stored lists are written at once, so storage always holds what the shown chat's chips show. */
  const storedQuotes = (forChatId: string | undefined): Quote[] =>
    parseQuotes(storage.get(quotesKey(forChatId)))

  const isShown = (forChatId: string | undefined): boolean =>
    sameBox({ key: draftKey(forChatId), storage }, shownNow.current)

  function changeQuotes(forChatId: string | undefined, next: Quote[]): void {
    storage.set(quotesKey(forChatId), next.length === 0 ? null : JSON.stringify(next))
    if (isShown(forChatId)) setQuotes(next)
  }

  useImperativeHandle(ref, () => ({
    fill(forChatId, filled, filledQuotes, filledFiles) {
      if (!isShown(forChatId)) {
        storage.set(draftKey(forChatId), filled)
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
      if (isShown(forChatId)) setFocusEnd((n) => n + 1)
    },
    attach: attachFiles,
    focus: () => setFocusEnd((n) => n + 1)
  }))

  function attachFiles(added: File[]): void {
    composerFiles.add(added)
    fire(box, { type: 'edited' })
  }

  function removeFile(fileKey: string): void {
    composerFiles.remove(fileKey)
    fire(box, { type: 'edited' })
    field.current?.focus()
  }

  // A replied quote is a message on its own; so is a file that is uploading or done.
  const hasReply = quotes.some((quote) => quote.reply)
  const sendable = hasText(text) || hasReply || files.some((file) => file.status !== 'error')

  // A model without vision can't take a picture: Send waits until the picture goes or the model changes.
  const blocked = !!imageWarning && files.some((file) => file.image && file.status !== 'error')

  async function send(): Promise<void> {
    const sentBox = box
    const sentChatId = chatId
    if (blocked || !sendable || status(sentBox).status === 'sending') return
    const sending = fire(sentBox, { type: 'send', requestId: crypto.randomUUID() })
    if (sending.status !== 'sending') return
    try {
      const attached = await composerFiles.settled()
      // A temporary chat left while its files were uploading: the message is gone with it.
      if (isLeft(storage)) return
      if (attached === null) {
        // Those files were dropped with the switch. The message stays in its box instead of going without them.
        const now = status(sentBox)
        if (now.status === 'sending' && now.requestId === sending.requestId) {
          fire(sentBox, {
            type: 'failed',
            message: 'Not sent: you left this chat while a file was uploading. Attach it again.'
          })
        }
        return
      }
      if (!hasText(text) && !hasReply && attached.length === 0) {
        fire(sentBox, { type: 'failed', message: 'No file could be attached.' })
        return
      }
      await onSend(
        text,
        sending.requestId,
        quotes,
        attached.map((a) => a.id)
      )
    } catch (error) {
      fire(sentBox, { type: 'failed', message: sendErrorMessage(error) })
      return
    }
    fire(sentBox, { type: 'sent' })
    storage.set(sentBox.key, null)
    // A new chat has its id by now and shows that chat's (empty) draft; elsewhere the sent text goes.
    if (isShown(sentChatId)) setText('')
    changeQuotes(sentChatId, [])
    composerFiles.clear(sentChatId)
  }

  /** Replaces the draft with a prompt's text. */
  function insert(filled: string, caret: number): void {
    const el = field.current
    // Through the browser where it can, so that Ctrl+Z gives the draft back; over 200 line breaks that takes seconds.
    if (el && filled.split('\n').length <= 201) {
      el.focus()
      el.select()
      // The input event it fires goes through `change`.
      if (document.execCommand?.('insertText', false, filled)) {
        showCaret(el, caret)
        return
      }
    }
    change(filled)
    setCaretAt({ at: caret })
  }

  function pick(row: SlashRow): void {
    if (composing.current) return
    if (row.kind === 'prompt') {
      const filled = fillPrompt(row.prompt.body, args ?? '')
      insert(filled.text, filled.caret)
      // A text that starts with a `/` itself must not open the menu again: the next Enter sends it.
      setClosedFor(filled.text)
    } else if (row.kind === 'new') {
      change('')
      onNewPrompt?.()
    } else {
      const commandArgs = asCommand?.args ?? null
      if (commandReason(row.command, commandArgs) !== null) return
      row.command.run(commandArgs?.trim() ?? '')
      change('')
    }
  }

  function onKeyDown(event: React.KeyboardEvent<HTMLTextAreaElement>): void {
    if (event.nativeEvent.isComposing) return
    if (menuOpen) {
      // With one row the arrows stay the caret's: the text after a name may have several lines.
      if (rows.length > 1 && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) {
        event.preventDefault()
        const step = event.key === 'ArrowDown' ? 1 : -1
        setPicked({ query: queried, key: rowKey(rows[(active + step + rows.length) % rows.length]) })
        return
      }
      if (event.key === 'Enter' && !event.shiftKey) {
        event.preventDefault()
        pick(rows[active])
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
      {menuOpen && <SlashMenu id={menuId} rows={rows} active={active} args={args} onPick={pick} />}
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
                  note={file.note}
                  warning={
                    imageWarning && file.image
                      ? imageWarning
                      : file.warning
                        ? { text: file.warning }
                        : undefined
                  }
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
                className="grid size-[34px] shrink-0 place-items-center rounded-[10px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:bg-focus-fill focus-visible:text-foreground focus-visible:outline-hidden data-popup-open:bg-accent data-popup-open:text-foreground focus-visible:data-popup-open:bg-focus-fill"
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
            onCompositionStart={() => (composing.current = true)}
            onCompositionEnd={() => (composing.current = false)}
            onPaste={(event) => {
              const pasted = Array.from(event.clipboardData.files)
              if (pasted.length === 0) return
              event.preventDefault()
              attachFiles(pasted)
            }}
            aria-autocomplete="list"
            aria-controls={menuOpen ? menuId : undefined}
            aria-activedescendant={menuOpen ? slashOptionId(menuId, active) : undefined}
            // Grows with its text up to 8 lines of 24 px (plus padding), then scrolls. One line is 34 px, as high as the buttons beside it.
            className="field-sizing-content max-h-[204px] min-w-0 flex-1 resize-none overflow-y-auto bg-transparent px-1 py-[5px] text-[15px] leading-6 outline-none placeholder:text-muted-foreground"
          />
          {answering ? (
            <Hint label="Stop" shortcut="Escape">
              <button
                type="button"
                aria-label="Stop (Esc)"
                onClick={onStop}
                className="grid size-[34px] shrink-0 place-items-center rounded-[10px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:bg-focus-fill focus-visible:text-foreground focus-visible:outline-hidden"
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
                  className="grid size-[34px] shrink-0 place-items-center rounded-[10px] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:bg-focus-fill focus-visible:text-foreground focus-visible:outline-hidden disabled:opacity-50 aria-disabled:opacity-50"
                >
                  <ArrowUp aria-hidden className="size-5" strokeWidth={2.4} />
                </button>
              </Hint>
            )
          )}
        </div>
      </div>
      {/* An error shares the footer's row, so it never moves the model button; a long one is cut, whole in its hint. */}
      <div className="flex items-center gap-2">
        {error !== undefined ? (
          <Hint label={error}>
            <p role="alert" className="min-w-0 truncate pl-2 text-xs text-destructive">
              {error}
            </p>
          </Hint>
        ) : (
          notice
        )}
        <div className="ml-auto shrink-0">{footer}</div>
      </div>
    </div>
  )
}
