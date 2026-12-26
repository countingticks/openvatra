import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createSelector } from '@reduxjs/toolkit'
import { flushSync } from 'react-dom'
import { ArrowDown } from 'lucide-react'
import {
  useBranchChatMutation,
  useCompactChatMutation,
  useGetChatQuery,
  useGetSearchQuery,
  useListProjectFilesQuery,
  useListProjectsQuery,
  useListPromptsQuery,
  useResumeRunMutation,
  useRewindChatMutation,
  useStartRunMutation,
  useStopRunMutation,
  useUpdateChatMutation,
  type ContextUse,
  type ProjectFile,
  type ProjectFiles,
  type Quote,
  type RunSnapshot
} from '@app/core/generated'
import { ModelButton, WelcomePage, useHeldWelcome, useModels } from '@app/features/models'
import { useCoreState } from '@app/core/useCoreState'
import { newChatKey, panelMoved, useShowFile, useShowPage } from '@app/features/panel'
import {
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
import {
  navigated,
  routeReplaced,
  selectRoute,
  settingsOpened,
  temporaryChatStarted
} from '@app/store/uiSlice'
import { Button } from '@app/ui/button'
import { useRegisterCommands, type Command } from '@app/ui/commands'
import { Hint } from '@app/ui/Hint'
import { createParticles } from '@app/ui/mascot/effects'
import { cn } from '@app/lib/utils'
import { OverlayScroll } from '@app/ui/OverlayScroll'
import { setOverPanel } from '@app/ui/overPanel'
import { AnswerOptions } from './AnswerOptions'
import { CustomStyleDialog } from './CustomStyleDialog'
import { BranchedFrom } from './BranchedFrom'
import type { ChipWarning } from '@app/ui/AttachmentChip'
import { ChatTitle } from './ChatTitle'
import { ProjectPage } from './ProjectPage'
import { Composer, type ComposerHandle } from './Composer'
import { PersonaGone } from './PersonaGone'
import { WebSearchItem } from './WebSearchItem'
import { QuoteButton } from './QuoteButton'
import { compactDescription, compactReason, compactState } from './compactState'
import { ContextPopover } from './ContextPopover'
import { DropFrame } from './DropFrame'
import { withLive } from './contextRows'
import { isLeft, isOpen, useComposerStorage } from './composerStorage'
import { deleteTemporaryChat, deleteUploads, setTemporary } from './temporaryChat'
import { TemporaryToggle } from './TemporaryToggle'
import { useAnnouncer } from './useAnnouncer'
import { useChatModel } from './useChatModel'
import { effortLabels, newChatOptionsKey, parseChatOptions, shownEffort } from './chatOptions'
import { useChatOptions } from './useChatOptions'
import { ChatFades } from './ChatFades'
import { Greeting } from './Greeting'
import { LiveEmber } from './LiveEmber'
import { useFollowEnd } from './useFollowEnd'
import { useSendSlide } from './useSendSlide'

const noFiles: readonly ProjectFile[] = []

/**
 * A project's files; the same array while their ids and names are the same, so the index of one going on doesn't draw
 * the transcript again.
 */
const selectFiles = createSelector(
  [(list: ProjectFiles | undefined) => list?.files ?? noFiles],
  (files) => files,
  {
    memoizeOptions: {
      resultEqualityCheck: (a: readonly ProjectFile[], b: readonly ProjectFile[]) =>
        a.length === b.length && a.every(({ id, name }, i) => id === b[i].id && name === b[i].name)
    },
    // It gives its input back on purpose: what counts is the check above.
    devModeChecks: { identityFunctionCheck: 'never' }
  }
)

/** The polite status region: one sentence when an answer finishes or fails, never word by word. */
function Announcer({ view }: { view: RunView | null }): React.JSX.Element {
  return (
    <div role="status" className="sr-only">
      {useAnnouncer(view)}
    </div>
  )
}

// The live answer changes every frame: only LiveEmber and this read it, so the transcript does not re-render with it.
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

/** Core's own words. It refuses a new chat with them, but would take a saved chat's send and fail the answer. */
const noChatModel = 'No chat model is installed.'
const noModelError = (): Error => Object.assign(new Error(noChatModel), { data: { message: noChatModel } })

/**
 * The Chat tab: one chat's transcript and its message box, or a project's page. While no chat model is installed the
 * welcome page replaces a new chat and a project's page; a saved chat can be read.
 */
export function ChatScreen({ showWelcome }: { showWelcome: boolean }): React.JSX.Element {
  const dispatch = useAppDispatch()
  const route = useAppSelector(selectRoute)
  const projectId =
    route.tab === 'chat' && !route.chatId && !route.newChat ? route.projectId || undefined : undefined
  const saved = route.tab === 'chat' && !!route.chatId
  const { shown, finished } = useHeldWelcome(showWelcome && !saved)
  // The chat that takes the page's place fades its greeting and message box in; one that was there from the start doesn't.
  const [wasShown, setWasShown] = useState(shown)
  const [afterWelcome, setAfterWelcome] = useState(false)
  if (shown !== wasShown) {
    setWasShown(shown)
    setAfterWelcome(!shown && !saved)
  }
  // A chat opened from a project's page comes after that page, not after the welcome page.
  if (afterWelcome && projectId !== undefined) setAfterWelcome(false)
  // A saved chat opened while the page's end plays is shown at once.
  if (shown && !saved)
    return (
      <WelcomePage
        finished={finished}
        onSeeOtherModels={() => dispatch(settingsOpened({ section: 'models', page: 'more' }))}
      />
    )
  // Keyed: another project starts with its first chats, at the top.
  if (projectId !== undefined) return <ProjectPage key={projectId} projectId={projectId} />
  return <ChatView afterWelcome={afterWelcome} noModel={showWelcome} />
}

/** The open chat (or a new one). Its own component, so the conversation's scroll hooks mount with their element. */
function ChatView({
  afterWelcome,
  noModel
}: {
  afterWelcome: boolean
  /** No chat model is installed: the chat can only be read. */
  noModel: boolean
}): React.JSX.Element {
  const dispatch = useAppDispatch()
  const route = useAppSelector(selectRoute)
  const scroller = useRef<HTMLDivElement>(null)
  const chatId = route.tab === 'chat' && route.chatId ? route.chatId : undefined
  // The project a new chat will be in.
  const newIn =
    route.tab === 'chat' && !route.chatId && route.newChat ? route.projectId || undefined : undefined
  const temporary = route.tab === 'chat' && route.temporary === true
  const projects = useListProjectsQuery()
  const showFile = useShowFile(chatId)
  const showPage = useShowPage(chatId)
  const { view, context, status } = useRunView(chatId)
  const { currentData: chat } = useGetChatQuery({ id: chatId ?? '' }, { skip: chatId === undefined })
  const inProject = chatId === undefined ? newIn : chat?.chat.projectId
  const project = projects.data?.projects.find((item) => item.id === inProject)
  // Of a saved chat only: a new one has no answer with links yet.
  const chatProject = chat?.chat.projectId
  const { projectFiles } = useListProjectFilesQuery(
    { id: chatProject ?? '' },
    {
      skip: !chatProject,
      selectFromResult: ({ currentData }) => ({ projectFiles: selectFiles(currentData) })
    }
  )
  // Not in the list, and no newer list on its way: there is no such project to make a chat in.
  const noProject =
    newIn !== undefined && projects.data !== undefined && !projects.isFetching && project === undefined
  useEffect(() => {
    if (noProject) dispatch(routeReplaced({ tab: 'chat' }))
  }, [noProject, dispatch])
  const { model, loading, pick: pickModel } = useChatModel(chatId)
  const { options: chatOptions, modelPicked } = useChatOptions(chatId, model)
  const modelEffort = shownEffort(useModels().find((entry) => entry.id === model)?.thinking, chatOptions)
  async function pick(id: string): Promise<void> {
    if (id !== model) modelPicked(id)
    await pickModel(id)
  }
  const [customOpen, setCustomOpen] = useState(false)
  const activeRun = view?.activeRun ?? null
  const answering = activeRun !== null && (activeRun.state === 'queued' || activeRun.state === 'running')
  const [startRun] = useStartRunMutation()
  const canSearch = useGetSearchQuery().data?.ready === true
  const [stopRun] = useStopRunMutation()
  const [resumeRun] = useResumeRunMutation()
  const [compactChat] = useCompactChatMutation()
  // Only the list is watched: reading it again must not draw the transcript.
  const { saved, refetch: readPrompts } = useListPromptsQuery(undefined, {
    selectFromResult: ({ data }) => ({ saved: data?.prompts })
  })
  const [rewindChat] = useRewindChatMutation()
  const [branchChat] = useBranchChatMutation()
  const [updateChat] = useUpdateChatMutation()
  const composer = useRef<ComposerHandle>(null)
  // The first new chat after the welcome page fades in once; opening a chat ends it, so later new chats don't.
  const [fading, setFading] = useState(afterWelcome)
  if (fading && chatId !== undefined) setFading(false)
  const fadeIn = fading ? 'animate-in duration-150 fade-in-0' : undefined
  // Ember's dust and sparks, painted on one canvas over the chat.
  const [particles] = useState(createParticles)
  const dustCanvas = useRef<HTMLCanvasElement>(null)
  // Dragging Ember: it stands on the message box's column and can roam over the whole chat.
  const area = useRef<HTMLDivElement>(null)
  const ground = useRef<HTMLDivElement>(null)
  const [away, setAway] = useState(false)
  const [roam] = useState(() => ({ area, ground, onAway: setAway }))
  // Before the paint: a web page in the side panel goes under Ember.
  useLayoutEffect(() => {
    if (!away) return
    setOverPanel(true)
    return () => setOverPanel(false)
  }, [away])
  const { storage } = usePlatform()
  const boxStorage = useComposerStorage(temporary)
  const [sending, setSending] = useState(false)
  const { showLatest, jumpToLatest, followLatest } = useFollowEnd(scroller, chatId)
  const { dock, ember, greeting, start: startSlide } = useSendSlide(chatId)

  // Find belongs to the chat it was opened in: another chat closes it (focus stays where the switch put it).
  const [find, setFind] = useState<{ chatId: string | undefined } | null>(null)
  const [reveal, setReveal] = useState<string | null>(null)
  if (find !== null && find.chatId !== chatId) {
    setFind(null)
    setReveal(null)
  }
  // Inputs after this seq were sent from this box just now: their bubbles rise in. Only for the chat they were sent in.
  const [sent, setSent] = useState<{ chatId: string | undefined; after: number } | null>(null)
  if (sent !== null && sent.chatId !== chatId) setSent(null)
  // The chat whose answer was asked again, or message edited, with no model to do it.
  const [refused, setRefused] = useState<string | null>(null)
  if (refused !== null && (refused !== chatId || !noModel)) setRefused(null)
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
    // The message stays in its box.
    if (noModel) throw noModelError()
    // A new chat carries the options it was given; a saved chat's are core's.
    const options = chatId ? null : parseChatOptions(boxStorage.get(newChatOptionsKey))
    // Before the request: the message's event can arrive before core's answer.
    setSent(chatId === undefined ? { chatId, after: 0 } : view === null ? null : { chatId, after: view.seq })
    // Sending goes to the end even from further up: the message and its answer appear there.
    followLatest()
    const ref = await startRun({
      // A new chat names the model it shows, so what is shown is what answers.
      startRun: {
        requestId,
        text,
        ...(chatId ? { chatId } : model ? { model } : {}),
        ...(newIn ? { projectId: newIn } : {}),
        ...(temporary && !chatId ? { temporary } : {}),
        ...(options ? { options } : {}),
        ...(quotes.length > 0 ? { quotes } : {}),
        ...(attachments.length > 0 ? { attachments } : {})
      }
    })
      .unwrap()
      .catch((error: unknown) => {
        setSent(null)
        throw error
      })
    if (chatId === undefined && temporary && !isOpen(boxStorage, storage)) {
      // Left while core was making it, so leaving had no chat to delete yet.
      setSent(null)
      deleteTemporaryChat(ref.chatId, dispatch)
      return
    }
    if (!chatId) boxStorage.set(newChatOptionsKey, null)
    if (chatId === undefined) {
      startSlide()
      // Together, so no render sees the new chat with the old mark (which would clear it) or without its side panel.
      flushSync(() => {
        setSent({ chatId: ref.chatId, after: 0 })
        dispatch(panelMoved({ to: ref.chatId }))
        dispatch(
          temporary ? temporaryChatStarted(ref.chatId) : routeReplaced({ tab: 'chat', chatId: ref.chatId })
        )
      })
    }
  }

  function stop(): void {
    if (activeRun === null) return
    stopRun({ id: activeRun.id })
      .unwrap()
      .catch((error: unknown) => console.error('Could not stop the answer', error))
  }

  function regenerate(search?: 'always'): void {
    if (chatId === undefined) return
    // Core would take it, and the answer there is would give way to a failed one.
    if (noModel) return setRefused(chatId)
    setSent(null)
    followLatest()
    startRun({
      startRun: { requestId: crypto.randomUUID(), chatId, replace: 'last', ...(search ? { search } : {}) }
    })
      .unwrap()
      .catch((error: unknown) => console.error('Could not regenerate the answer', error))
  }

  async function edit(runId: string, text: string, quotes: Quote[], attachments: string[]): Promise<void> {
    if (chatId === undefined) return
    if (noModel) {
      setRefused(chatId)
      // Keeps the editor open with its text.
      throw noModelError()
    }
    setSent(null)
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
                onClick: () => dispatch(settingsOpened({ section: 'models', page: 'more' }))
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
      if (isLeft(boxStorage)) {
        // A temporary chat that was left meanwhile: its message must not land in the storage of the one shown now.
        deleteUploads(
          (result.attachments ?? []).map((file) => file.id),
          dispatch
        )
        return
      }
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

  function unarchive(): void {
    if (chatId === undefined) return
    updateChat({ id: chatId, body: { archived: false } })
      .unwrap()
      // The button goes away, so the focus would be lost with it.
      .then(() => composer.current?.focus())
      .catch((error: unknown) => console.error('Could not unarchive the chat', error))
  }

  function resume(runId: string): void {
    resumeRun({ id: runId })
      .unwrap()
      .catch((error: unknown) => console.error('Could not continue the answer', error))
  }

  return (
    <DropFrame
      ref={area}
      label="Drop to attach"
      onDrop={(files) => composer.current?.attach(files)}
      // Away from home Ember shows over the sidebar and the window's edge, so the root lets it out.
      className={cn('relative h-full', away ? 'overflow-visible' : 'overflow-hidden')}
    >
      {find !== null && view !== null && (
        <div data-glide="" className="absolute top-11 right-7 z-10">
          <FindBar
            ref={findBar}
            entries={view.entries}
            scroller={scroller}
            onReveal={setReveal}
            onClose={closeFind}
          />
        </div>
      )}
      <canvas
        ref={dustCanvas}
        aria-hidden="true"
        className="pointer-events-none absolute inset-0 z-[5] size-full"
      />
      <QuoteButton container={scroller} onQuote={(quote) => composer.current?.quote(chatId, quote)} />
      <div className="relative flex h-full flex-col">
        {/* Keyed: another chat's title is simply there, only the slides ease its sides. */}
        <ChatTitle
          key={`title ${chatId ?? newChatKey}`}
          panel={chatId ?? newChatKey}
          title={chatId === undefined ? null : (chat?.chat.title ?? '')}
          project={project}
          temporary={
            temporary && chatId !== undefined
              ? { chatId, onSaved: () => composer.current?.focus() }
              : undefined
          }
          // A chat in a project is always a saved one.
          toggle={
            chatId === undefined && newIn === undefined ? (
              <TemporaryToggle
                on={temporary}
                disabled={sending}
                onChange={(on) => setTemporary(on, storage, dispatch)}
              />
            ) : undefined
          }
          onUnarchive={chat?.chat.archivedAt === undefined ? undefined : unarchive}
        />
        <OverlayScroll
          // A new chat: the conversation is empty, so its share sets where the message box starts (42%) and
          // gives way when the box grows.
          className={cn(
            'min-h-0',
            chatId === undefined ? 'invisible shrink grow-0 basis-[calc(42%-40px)]' : 'flex-1'
          )}
          insetTop={44}
          insetBottom={72}
          viewport={{
            ref: scroller,
            role: 'log',
            'aria-label': 'Conversation',
            'aria-live': 'off',
            className: 'h-full px-7 pt-9 pb-[65px]'
          }}
          overlay={
            <>
              <ChatFades />
              {showLatest && (
                <Hint label="Scroll to latest">
                  <Button
                    variant="outline"
                    size="icon"
                    aria-label="Scroll to latest"
                    data-glide=""
                    onClick={jumpToLatest}
                    className="absolute bottom-3.5 left-1/2 size-[34px] -translate-x-1/2 animate-in rounded-full bg-background dark:bg-background duration-160 fade-in slide-in-from-bottom-1"
                  >
                    <ArrowDown aria-hidden className="size-4" />
                  </Button>
                </Hint>
              )}
            </>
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
                risingAfter={sent?.after ?? null}
                view={view}
                model={model ?? ''}
                modelLoading={loading}
                onContinue={resume}
                onOpenModelSettings={() => dispatch(settingsOpened({ section: 'models' }))}
                // Not passed as it is: a button's click event would arrive as its `search`.
                onRegenerate={() => regenerate()}
                onSearchWeb={canSearch ? () => regenerate('always') : undefined}
                onEdit={edit}
                onRewind={rewind}
                onBranch={temporary ? undefined : (seq) => void branch(seq)}
                onOpenFile={showFile}
                onOpenPage={showPage}
                projectFiles={projectFiles}
                header={
                  chat?.chat.branchedFrom ? <BranchedFrom source={chat.chat.branchedFrom} /> : undefined
                }
              />
            )}
          </div>
        </OverlayScroll>
        <CustomStyleDialog chatId={chatId} model={model} open={customOpen} onOpenChange={setCustomOpen} />
        <Announcer key={chatId ?? 'new'} view={view} />
        <div ref={dock} className="px-7 pb-4">
          <div ref={ground} data-glide="" className="relative mx-auto w-full max-w-[720px]">
            {chatId === undefined && (
              <div className={cn('absolute inset-x-0 bottom-full mb-[52px]', fadeIn)}>
                <Greeting ref={greeting} />
                {temporary && (
                  // Out of the flow, so the greeting stays where it is.
                  <p className="absolute inset-x-0 top-full mt-2.5 text-center text-[13px] text-muted-foreground">
                    Temporary chat. Not saved. Deleted when you leave it.
                  </p>
                )}
              </div>
            )}
            <div
              ref={ember}
              data-over-panel={away || undefined}
              className={cn(
                'absolute left-[18px]',
                // While it is away, over everything of the page: the sidebar, the side panel, the title bar (z-20).
                away ? 'z-[21]' : 'z-[6]',
                chatId === undefined ? '-top-[45px]' : '-top-[30px]'
              )}
            >
              <LiveEmber
                chatId={chatId}
                view={view}
                modelLoading={loading}
                scale={chatId === undefined ? 3 : 2}
                layer={{ particles, canvas: dustCanvas }}
                roam={chatId === undefined ? roam : undefined}
              />
            </div>
            <div className={fadeIn}>
              <Composer
                yieldFocus={afterWelcome}
                ref={composer}
                chatId={chatId}
                projectId={newIn}
                temporary={temporary}
                answering={answering}
                imageWarning={imageWarning}
                problem={refused === null ? undefined : noChatModel}
                onSend={send}
                onStop={stop}
                onSending={setSending}
                menuItems={<WebSearchItem chatId={chatId} model={model} />}
                prompts={saved?.filter((prompt) => !prompt.persona && !prompt.problem)}
                onSlash={() => void readPrompts()}
                onNewPrompt={() =>
                  dispatch(settingsOpened({ section: 'prompts', page: { page: 'new', persona: false } }))
                }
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
                        ...(temporary
                          ? []
                          : [
                              {
                                name: 'branch',
                                description: 'Continue in a new chat from the last answer',
                                disabled:
                                  lastAnswerSeq(view) === null ? 'No answer to branch from yet' : null,
                                checkArgs: (args: string) => (args.trim() !== '' ? 'Takes no text' : null),
                                run: () => {
                                  const seq = lastAnswerSeq(view)
                                  if (seq !== null) void branch(seq)
                                }
                              }
                            ])
                      ]
                    : undefined
                }
                notice={
                  <PersonaGone
                    // Keyed: a refused Remove belongs to its chat.
                    key={chatId ?? newChatKey}
                    chatId={chatId}
                    model={model}
                    onRemoved={() => composer.current?.focus()}
                  />
                }
                footer={
                  <div className="flex items-center justify-end px-1.5">
                    <ModelButton
                      model={noModel ? null : model}
                      onPick={pick}
                      effort={modelEffort === null ? undefined : effortLabels[modelEffort]}
                      options={(close) => (
                        <AnswerOptions
                          chatId={chatId}
                          model={model}
                          onCustom={() => {
                            close()
                            setCustomOpen(true)
                          }}
                          onPersonas={(create) => {
                            close()
                            const page = create
                              ? ({ page: 'new', persona: true } as const)
                              : ({ page: 'list' } as const)
                            dispatch(settingsOpened({ section: 'prompts', page }))
                          }}
                        />
                      )}
                    />
                    <LiveContextPopover context={context} activeRun={activeRun} />
                  </div>
                }
              />
            </div>
          </div>
        </div>
      </div>
    </DropFrame>
  )
}
