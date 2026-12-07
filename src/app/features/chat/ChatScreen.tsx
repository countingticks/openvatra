import { useCallback, useEffect, useRef, useState } from 'react'
import { ArrowDown } from 'lucide-react'
import {
  useBranchChatMutation,
  useCompactChatMutation,
  useGetChatQuery,
  useResumeRunMutation,
  useRewindChatMutation,
  useStartRunMutation,
  useStopRunMutation,
  type ContextUse,
  type Quote,
  type RunSnapshot
} from '@app/core/generated'
import { ModelButton, WelcomeCard, useModels } from '@app/features/models'
import { useCoreState } from '@app/core/useCoreState'
import {
  answerState,
  FindBar,
  lastAnswerSeq,
  Transcript,
  useLiveAnswer,
  useRunView,
  type FindBarHandle,
  type RunView
} from '@app/features/runs'
import { usePlatform } from '@app/platform/usePlatform'
import { useAppDispatch, useAppSelector } from '@app/store/hooks'
import { navigated, routeReplaced, selectRoute, selectSidebarOpen, settingsOpened } from '@app/store/uiSlice'
import { Button } from '@app/ui/button'
import { useRegisterCommands, type Command } from '@app/ui/commands'
import { Ember } from '@app/ui/Ember'
import { Hint } from '@app/ui/Hint'
import { OverlayScroll } from '@app/ui/OverlayScroll'
import { PixelBackdrop } from '@app/ui/PixelBackdrop'
import { AnswerOptions } from './AnswerOptions'
import { BranchedFrom } from './BranchedFrom'
import type { ChipWarning } from '@app/ui/AttachmentChip'
import { Composer, type ComposerHandle } from './Composer'
import { WebSearchItem } from './WebSearchItem'
import { QuoteButton } from './QuoteButton'
import { compactDescription, compactReason, compactState } from './compactState'
import { ContextPopover } from './ContextPopover'
import { withLive } from './contextRows'
import { useAnnouncer } from './useAnnouncer'
import { useChatModel } from './useChatModel'
import { newChatOptionsKey, parseChatOptions } from './chatOptions'
import { useFollowEnd } from './useFollowEnd'

// Text fades in under the title row and out above the composer, where Ember sits.
const fade =
  'linear-gradient(to bottom, transparent 0, #000 44px, #000 calc(100% - 65px), rgba(0,0,0,.35) calc(100% - 42px), rgba(0,0,0,.08) calc(100% - 22px), transparent calc(100% - 10px))'

/** The polite status region: one sentence when an answer finishes or fails, never word by word. */
function Announcer({ view }: { view: RunView | null }): React.JSX.Element {
  return (
    <div role="status" className="sr-only">
      {useAnnouncer(view)}
    </div>
  )
}

// The live answer changes every frame: only these two read it, so the transcript does not re-render with it.
function LiveEmber({
  activeRun,
  hasLiveEntry
}: {
  activeRun: RunSnapshot | null
  hasLiveEntry: boolean
}): React.JSX.Element {
  const live = useLiveAnswer(activeRun?.id)
  return <Ember state={answerState(activeRun, live, hasLiveEntry)} scale={2} />
}

function LiveContextPopover({
  context,
  activeRun
}: {
  context: ContextUse | null
  activeRun: RunSnapshot | null
}): React.JSX.Element {
  const live = useLiveAnswer(activeRun?.id)
  return (
    <ContextPopover context={context && activeRun?.state === 'running' ? withLive(context, live) : context} />
  )
}

/** The Chat tab: one chat's transcript and its message box. The welcome card replaces it while no chat model is installed. */
export function ChatScreen({ showWelcome }: { showWelcome: boolean }): React.JSX.Element {
  const dispatch = useAppDispatch()
  if (!showWelcome) return <ChatView />
  return (
    <div className="relative h-full overflow-hidden">
      <PixelBackdrop />
      <div className="relative flex h-full items-center justify-center p-8">
        <WelcomeCard onSeeOtherModels={() => dispatch(settingsOpened({ section: 'models', tab: 'more' }))} />
      </div>
    </div>
  )
}

/** The open chat (or a new one). Its own component, so the conversation's scroll hooks mount with their element. */
function ChatView(): React.JSX.Element {
  const dispatch = useAppDispatch()
  const route = useAppSelector(selectRoute)
  const sidebarOpen = useAppSelector(selectSidebarOpen)
  const scroller = useRef<HTMLDivElement>(null)
  const chatId = route.tab === 'chat' && route.chatId ? route.chatId : undefined
  const { view, context, status } = useRunView(chatId)
  const { currentData: chat } = useGetChatQuery({ id: chatId ?? '' }, { skip: chatId === undefined })
  const { model, loading, pick } = useChatModel(chatId)
  const activeRun = view?.activeRun ?? null
  const answering = activeRun !== null && (activeRun.state === 'queued' || activeRun.state === 'running')
  const hasLiveEntry = view?.entries.some((entry) => entry.kind === 'live') ?? false
  const [startRun] = useStartRunMutation()
  const [stopRun] = useStopRunMutation()
  const [resumeRun] = useResumeRunMutation()
  const [compactChat] = useCompactChatMutation()
  const [rewindChat] = useRewindChatMutation()
  const [branchChat] = useBranchChatMutation()
  const composer = useRef<ComposerHandle>(null)
  // Files dragged over the chat: the depth counts enters minus leaves, as children fire their own.
  const dragDepth = useRef(0)
  const [dropping, setDropping] = useState(false)
  const { storage } = usePlatform()
  const { showLatest, jumpToLatest } = useFollowEnd(scroller, chatId)

  // Find belongs to the chat it was opened in: another chat closes it (focus stays where the switch put it).
  const [find, setFind] = useState<{ chatId: string | undefined } | null>(null)
  const [reveal, setReveal] = useState<string | null>(null)
  if (find !== null && find.chatId !== chatId) {
    setFind(null)
    setReveal(null)
  }
  const findBar = useRef<FindBarHandle>(null)
  const beforeFind = useRef<Element | null>(null)
  const findOpen = find !== null
  const hasView = view !== null

  // Shared by Ctrl+F and the command palette (which runs it once focus is back where it was).
  const openFind = useCallback((): void => {
    if (findOpen) findBar.current?.focus()
    else {
      beforeFind.current = document.activeElement
      setFind({ chatId })
    }
  }, [chatId, findOpen])

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent): void => {
      if (!event.ctrlKey || event.altKey || event.shiftKey || event.metaKey) return
      if (event.key.toLowerCase() !== 'f' || !hasView) return
      if (event.target instanceof Element && event.target.closest('[role="dialog"]')) return
      event.preventDefault()
      openFind()
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [hasView, openFind])

  function closeFind(): void {
    setFind(null)
    setReveal(null)
    const back = beforeFind.current
    if (back instanceof HTMLElement && back.isConnected) back.focus()
  }

  // A saved route to a chat that is gone (deleted elsewhere): open a new chat in its place.
  useEffect(() => {
    if (status === 'notFound') dispatch(routeReplaced({ tab: 'chat' }))
  }, [status, dispatch])

  async function send(
    text: string,
    requestId: string,
    quotes: Quote[],
    attachments: string[]
  ): Promise<void> {
    // A new chat carries the options it was given; a saved chat's are core's.
    const options = chatId ? null : parseChatOptions(storage.get(newChatOptionsKey))
    const ref = await startRun({
      // A new chat names the model it shows, so what is shown is what answers.
      startRun: {
        requestId,
        text,
        ...(chatId ? { chatId } : model ? { model } : {}),
        ...(options ? { options } : {}),
        ...(quotes.length > 0 ? { quotes } : {}),
        ...(attachments.length > 0 ? { attachments } : {})
      }
    }).unwrap()
    if (!chatId) storage.set(newChatOptionsKey, null)
    if (chatId === undefined) dispatch(routeReplaced({ tab: 'chat', chatId: ref.chatId }))
  }

  function stop(): void {
    if (activeRun === null) return
    stopRun({ id: activeRun.id })
      .unwrap()
      .catch((error: unknown) => console.error('Could not stop the answer', error))
  }

  function regenerate(): void {
    if (chatId === undefined) return
    startRun({ startRun: { requestId: crypto.randomUUID(), chatId, replace: 'last' } })
      .unwrap()
      .catch((error: unknown) => console.error('Could not regenerate the answer', error))
  }

  async function edit(runId: string, text: string, quotes: Quote[], attachments: string[]): Promise<void> {
    if (chatId === undefined) return
    try {
      await startRun({
        startRun: {
          requestId: crypto.randomUUID(),
          chatId,
          text,
          replaceFrom: runId,
          ...(quotes.length > 0 ? { quotes } : {}),
          ...(attachments.length > 0 ? { attachments } : {})
        }
      }).unwrap()
    } catch (error) {
      console.error('Could not send the edited message', error)
      throw error
    }
  }

  function compact(focus: string): void {
    if (chatId === undefined) return
    compactChat({ id: chatId, body: focus === '' ? {} : { focus } })
      .unwrap()
      .catch((error: unknown) => console.error('Could not compact the chat', error))
  }

  // The palette's rows for this chat. The registry only tells the palette when a label, reason or mark changes,
  // so rebuilding the list each render costs nothing.
  const chatModels = useModels().filter((entry) => entry.kind === 'chat')
  const coreReady = useCoreState()?.status === 'ready'
  const current = chatModels.find((entry) => entry.id === model)
  const seer = chatModels.find((entry) => entry.vision && entry.state !== 'error')
  const imageWarning: ChipWarning | null =
    current === undefined || current.vision
      ? null
      : {
          text: "This model can't see images",
          action: seer
            ? {
                label: `Switch to ${seer.name}`,
                onClick: () => {
                  pick(seer.id).catch((error: unknown) => console.error('Could not switch the model', error))
                }
              }
            : {
                label: 'Get a vision model…',
                onClick: () => dispatch(settingsOpened({ section: 'models', tab: 'more' }))
              }
        }
  const commands: Command[] = []
  if (view !== null) {
    // run() fires from an event, never during render, so the find bar ref that openFind reads is safe.
    // eslint-disable-next-line react-hooks/refs
    commands.push({
      id: 'find',
      group: 'actions',
      label: 'Find in chat',
      shortcut: 'Control+F',
      disabled: null,
      run: () => openFind()
    })
    if (chatId !== undefined) {
      commands.push({
        id: 'compact',
        group: 'actions',
        label: 'Compact now',
        disabled: compactReason(compactState(view)),
        run: () => compact('')
      })
    }
  }
  if (coreReady) {
    for (const entry of chatModels) {
      commands.push({
        id: `model:${entry.id}`,
        group: 'models',
        label: entry.name,
        current: entry.id === model,
        disabled: null,
        run: () => {
          pick(entry.id).catch((error: unknown) => console.error('Could not switch the model', error))
        }
      })
    }
  }
  useRegisterCommands(commands)

  async function rewind(runId: string): Promise<void> {
    if (chatId === undefined) return
    try {
      const result = await rewindChat({ id: chatId, body: { runId } }).unwrap()
      composer.current?.fill(chatId, result.text, result.quotes, result.attachments ?? [])
    } catch (error) {
      console.error('Could not rewind the chat', error)
    }
  }

  async function branch(seq: number): Promise<void> {
    if (chatId === undefined) return
    try {
      const result = await branchChat({ id: chatId, body: { seq } }).unwrap()
      dispatch(navigated({ tab: 'chat', chatId: result.chatId }))
    } catch (error) {
      console.error('Could not branch the chat', error)
    }
  }

  function resume(runId: string): void {
    resumeRun({ id: runId })
      .unwrap()
      .catch((error: unknown) => console.error('Could not continue the answer', error))
  }

  const carriesFiles = (event: React.DragEvent): boolean => event.dataTransfer.types.includes('Files')
  function dragOver(event: React.DragEvent): void {
    if (!carriesFiles(event)) return
    event.preventDefault()
    event.dataTransfer.dropEffect = 'copy'
    setDropping(true)
  }

  // The backdrop belongs to the conversation area only (design decision), under the content.
  return (
    <div
      className="relative h-full overflow-hidden"
      onDragEnter={(event) => {
        if (!carriesFiles(event)) return
        dragDepth.current += 1
        dragOver(event)
      }}
      onDragOver={dragOver}
      onDragLeave={(event) => {
        if (!carriesFiles(event)) return
        dragDepth.current = Math.max(0, dragDepth.current - 1)
        if (dragDepth.current === 0) setDropping(false)
      }}
      onDrop={(event) => {
        if (!carriesFiles(event)) return
        event.preventDefault()
        dragDepth.current = 0
        setDropping(false)
        composer.current?.attach(Array.from(event.dataTransfer.files))
      }}
    >
      <PixelBackdrop />
      {find !== null && view !== null && (
        <div className="absolute top-11 right-7 z-10">
          <FindBar
            ref={findBar}
            entries={view.entries}
            scroller={scroller}
            onReveal={setReveal}
            onClose={closeFind}
          />
        </div>
      )}
      <QuoteButton container={scroller} onQuote={(quote) => composer.current?.quote(chatId, quote)} />
      <div className="relative flex h-full flex-col">
        {/* A div, not <header>: the title bar is the window's one banner landmark, and it keeps the drag region. */}
        <div
          data-sidebar={sidebarOpen ? 'open' : 'closed'}
          className="flex h-10 shrink-0 items-center pr-40 pl-5 transition-[padding-left] duration-240 ease-[var(--panel-ease)] data-[sidebar=closed]:pl-[150px]"
        >
          <h1 className="truncate text-sm font-medium">
            {chatId === undefined ? 'New chat' : (chat?.chat.title ?? '')}
          </h1>
        </div>
        <OverlayScroll
          className="min-h-0 flex-1"
          insetTop={44}
          insetBottom={72}
          viewport={{
            ref: scroller,
            role: 'log',
            'aria-label': 'Conversation',
            'aria-live': 'off',
            className: 'h-full px-7 pt-9 pb-[65px]',
            style: { maskImage: fade, WebkitMaskImage: fade }
          }}
          overlay={
            showLatest && (
              <Hint label="Scroll to latest">
                <Button
                  variant="outline"
                  size="icon"
                  aria-label="Scroll to latest"
                  onClick={jumpToLatest}
                  className="absolute bottom-3.5 left-1/2 size-[34px] -translate-x-1/2 animate-in rounded-full bg-background dark:bg-background duration-160 fade-in slide-in-from-bottom-1"
                >
                  <ArrowDown aria-hidden className="size-4" />
                </Button>
              </Hint>
            )
          }
        >
          {/* Always there: useFollowEnd watches this one element grow. */}
          <div>
            {view !== null && (
              // Keyed by chat: another chat opens at its latest messages again.
              <Transcript
                key={chatId ?? 'new'}
                scroller={scroller}
                reveal={reveal}
                view={view}
                model={model ?? ''}
                modelLoading={loading}
                onContinue={resume}
                onOpenModelSettings={() => dispatch(settingsOpened({ section: 'models' }))}
                onRegenerate={regenerate}
                onEdit={edit}
                onRewind={rewind}
                onBranch={(seq) => void branch(seq)}
                header={
                  chat?.chat.branchedFrom ? <BranchedFrom source={chat.chat.branchedFrom} /> : undefined
                }
              />
            )}
          </div>
        </OverlayScroll>
        <Announcer key={chatId ?? 'new'} view={view} />
        <div className="px-7 pb-4">
          <div className="relative mx-auto w-full max-w-[720px]">
            <div className="absolute -top-[30px] left-[18px]">
              <LiveEmber activeRun={activeRun} hasLiveEntry={hasLiveEntry} />
            </div>
            <Composer
              ref={composer}
              chatId={chatId}
              answering={answering}
              imageWarning={imageWarning}
              onSend={send}
              onStop={stop}
              menuItems={<WebSearchItem chatId={chatId} />}
              commands={
                chatId !== undefined && view !== null
                  ? [
                      {
                        name: 'compact',
                        description: compactDescription(compactState(view)),
                        hint: '[focus]',
                        disabled: compactReason(compactState(view)),
                        checkArgs: (args) =>
                          Array.from(args.trim()).length > 1000 ? 'Focus is too long' : null,
                        run: (args) => compact(args)
                      },
                      {
                        name: 'branch',
                        description: 'Continue in a new chat from the last answer',
                        disabled: lastAnswerSeq(view) === null ? 'No answer to branch from yet' : null,
                        checkArgs: (args) => (args.trim() !== '' ? 'Takes no text' : null),
                        run: () => {
                          const seq = lastAnswerSeq(view)
                          if (seq !== null) void branch(seq)
                        }
                      }
                    ]
                  : undefined
              }
              footer={
                <div className="flex items-center justify-end gap-1 px-1.5">
                  <ModelButton
                    model={model}
                    onPick={pick}
                    options={<AnswerOptions chatId={chatId} model={model} />}
                  />
                  <LiveContextPopover context={context} activeRun={activeRun} />
                </div>
              }
            />
          </div>
        </div>
      </div>
      {dropping && (
        // Inset from the edges so no side is clipped by the window or the sidebar: one even, solid outline.
        <div className="pointer-events-none absolute inset-0 z-20 bg-background/80 p-3">
          <div className="grid size-full place-items-center rounded-xl border-2 border-ring text-sm font-medium">
            Drop to attach
          </div>
        </div>
      )}
    </div>
  )
}
