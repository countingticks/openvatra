import { afterEach, describe, expect, it, vi } from 'vitest'
import type { UnknownAction } from '@reduxjs/toolkit'
import { createApp } from '@app/createApp'
import { coreApi } from '@app/core/coreApi'
import type { Event } from '@app/core/generated'
import type { Route } from '@app/store/route'
import type { AppStore } from '@app/store/store'
import {
  navigated,
  paletteToggled,
  selectCanGoForward,
  selectRoute,
  settingsOpened,
  tabSelected,
  temporaryChatStarted,
  wentBack,
  wentForward
} from '@app/store/uiSlice'
import type { CoreState } from '@shared/core'
import { createFakeCoreHttp, type FakeCoreHttp } from '../../../fakeCoreHttp'
import { fakePlatform, type FakePlatform } from '../../../fakePlatform'

const ready = (token = 'a'): CoreState => ({
  status: 'ready',
  port: 53121,
  version: '1.0.0',
  connection: { baseUrl: 'http://127.0.0.1:53121', token: token.repeat(64) }
})

const temporary: Route = { tab: 'chat', chatId: 't', temporary: true }
const chat = (chatId: string): Route => ({ tab: 'chat', chatId })

interface Started {
  store: AppStore
  http: FakeCoreHttp
  fake: FakePlatform
  /** The paths of the DELETE requests so far, in order. */
  deleted(): string[]
  /** Holds requests of this method until the returned function is called. */
  hold(method: string): () => void
}

/** A window with a ready core, which has made its request for old temporary chats already. */
async function start(): Promise<Started> {
  const http = createFakeCoreHttp()
  const held = new Map<string, Promise<void>>()
  vi.stubGlobal('fetch', (async (input, init) => {
    const method = input instanceof Request ? input.method : (init?.method ?? 'GET')
    await held.get(method)
    return http.fetch(input, init)
  }) satisfies typeof fetch)
  http.respond('DELETE', '/api/chats/t', () => ({ status: 204 }))
  const fake = fakePlatform({ coreState: ready() })
  const store = createApp({ platform: fake.platform })
  const deleted = (): string[] =>
    http.requests.filter(({ method }) => method === 'DELETE').map(({ url }) => new URL(url).pathname)
  await vi.waitFor(() => expect(deleted()).toEqual(['/api/chats/temporary']))
  await vi.waitFor(() => expect(http.openStreams()).toBe(1))
  http.requests.length = 0
  return {
    store,
    http,
    fake,
    deleted,
    hold: (method) => {
      let release = (): void => {}
      held.set(method, new Promise((resolve) => (release = resolve)))
      return () => {
        held.delete(method)
        release()
      }
    }
  }
}

/** Opens chat `a`, then a temporary chat that has its first message. */
function openTemporary(store: AppStore): void {
  store.dispatch(navigated(chat('a')))
  store.dispatch(navigated({ tab: 'chat', temporary: true }))
  store.dispatch(temporaryChatStarted('t'))
  expect(selectRoute(store.getState())).toEqual(temporary)
}

/** Goes everywhere Back and Forward lead and returns those places. */
function reachable(store: AppStore): Route[] {
  const { back, forward, tabRoutes } = store.getState().ui
  return [...back, ...forward, tabRoutes.chat]
}

const save = (store: AppStore): Promise<unknown> =>
  store.dispatch(coreApi.endpoints.updateChat.initiate({ id: 't', body: { temporary: false } }))

const event = (type: string, seq: number, data: object): Event =>
  ({ type, stream: 'chat:t', seq, v: 1, time: 0, data }) as Event

// Listener effects and refused requests need a few turns; what must not happen gets the time to happen.
const settle = (): Promise<void> => new Promise((resolve) => setTimeout(resolve, 20))

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('leaving a temporary chat', () => {
  it.each<[string, UnknownAction]>([
    ['another chat', navigated(chat('b'))],
    ['a new chat', navigated({ tab: 'chat' })],
    ['another temporary chat', navigated({ tab: 'chat', temporary: true })],
    ["a project's page", navigated({ tab: 'chat', projectId: 'p' })],
    ["a project's new chat", navigated({ tab: 'chat', projectId: 'p', newChat: true })],
    ['Back', wentBack()]
  ])('for %s deletes it, and nothing leads back to it', async (_place, action) => {
    const { store, deleted } = await start()
    openTemporary(store)

    store.dispatch(action)

    await vi.waitFor(() => expect(deleted()).toEqual(['/api/chats/t']))
    expect(reachable(store)).not.toContainEqual(temporary)
    expect(selectCanGoForward(store.getState())).toBe(false)
  })

  it('by Forward deletes it', async () => {
    const { store, deleted } = await start()
    store.dispatch(navigated({ tab: 'chat', temporary: true }))
    store.dispatch(navigated(chat('b')))
    store.dispatch(wentBack())
    store.dispatch(temporaryChatStarted('t'))

    store.dispatch(wentForward())

    await vi.waitFor(() => expect(deleted()).toEqual(['/api/chats/t']))
    expect(selectRoute(store.getState())).toEqual(chat('b'))
    expect(reachable(store)).not.toContainEqual(temporary)
  })

  it('from another tab deletes it', async () => {
    const { store, deleted } = await start()
    openTemporary(store)
    store.dispatch(tabSelected('code'))

    store.dispatch(navigated(chat('b')))

    await vi.waitFor(() => expect(deleted()).toEqual(['/api/chats/t']))
  })

  it.each<[string, UnknownAction]>([
    ['the Code tab', tabSelected('code')],
    ['the Automations tab', tabSelected('automations')],
    ['Settings', settingsOpened()],
    ['Ctrl+K', paletteToggled()]
  ])("isn't what %s does", async (_place, action) => {
    const { store, deleted } = await start()
    openTemporary(store)

    store.dispatch(action)
    await settle()

    expect(deleted()).toEqual([])
    store.dispatch(tabSelected('chat'))
    await settle()
    expect(selectRoute(store.getState())).toEqual(temporary)
    expect(deleted()).toEqual([])
  })

  it('keeps it when its first message was sent and Back leads there from another tab', async () => {
    const { store, deleted } = await start()
    store.dispatch(navigated({ tab: 'chat', temporary: true }))
    store.dispatch(tabSelected('code'))
    store.dispatch(temporaryChatStarted('t'))
    expect(selectRoute(store.getState())).toEqual({ tab: 'code' })

    store.dispatch(wentBack())
    await settle()

    expect(selectRoute(store.getState())).toEqual(temporary)
    expect(deleted()).toEqual([])
  })

  it.each([
    [404, 'chat_not_found', 0],
    [500, 'internal', 1]
  ])('writes a %i (%s) to the console %i times', async (status, code, times) => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    const { store, http, deleted } = await start()
    http.respond('DELETE', '/api/chats/t', () => ({ status, body: { error: code, message: 'No.' } }))
    openTemporary(store)

    store.dispatch(navigated({ tab: 'chat' }))
    await vi.waitFor(() => expect(deleted()).toHaveLength(1))
    await settle()

    expect(error).toHaveBeenCalledTimes(times)
    if (times > 0) expect(error).toHaveBeenCalledWith('Could not delete a temporary chat', expect.anything())
  })
})

describe('keeping a temporary chat', () => {
  it('Save, then leaving, deletes nothing, and Back leads to it', async () => {
    const { store, http, fake, deleted } = await start()
    http.respond('PATCH', '/api/chats/t', () => ({ body: {} }))
    openTemporary(store)

    await save(store)

    expect(selectRoute(store.getState())).toEqual(chat('t'))
    await vi.waitFor(() => expect(fake.prefs.update).toHaveBeenLastCalledWith({ lastRoute: 'chat/t' }))
    store.dispatch(navigated(chat('b')))
    await settle()
    expect(deleted()).toEqual([])
    store.dispatch(wentBack())
    expect(selectRoute(store.getState())).toEqual(chat('t'))
  })

  it("core's event keeps it too, in the history and without showing the Chat tab", async () => {
    const { store, http, deleted } = await start()
    openTemporary(store)
    store.dispatch(tabSelected('code'))

    http.push({ data: event('chat.temporary', 5, { temporary: false }) })

    await vi.waitFor(() => expect(store.getState().ui.tabRoutes.chat).toEqual(chat('t')))
    expect(selectRoute(store.getState())).toEqual({ tab: 'code' })
    expect(store.getState().ui.back).toEqual([{ tab: 'chat' }, chat('a'), chat('t')])
    store.dispatch(navigated(chat('b')))
    await settle()
    expect(deleted()).toEqual([])
  })

  it('leaving while Save is on its way deletes nothing once it is saved', async () => {
    const { store, http, deleted, hold } = await start()
    http.respond('PATCH', '/api/chats/t', () => ({ body: {} }))
    openTemporary(store)
    const release = hold('PATCH')
    const saving = save(store)

    store.dispatch(navigated(chat('b')))
    await settle()
    expect(deleted()).toEqual([])
    release()
    await saving
    await settle()

    expect(deleted()).toEqual([])
    expect(selectRoute(store.getState())).toEqual(chat('b'))
  })

  it('leaving while Save is on its way deletes it when core refuses', async () => {
    const { store, http, deleted, hold } = await start()
    http.respond('PATCH', '/api/chats/t', () => ({
      status: 500,
      body: { error: 'internal', message: 'No.' }
    }))
    openTemporary(store)
    const release = hold('PATCH')
    const saving = save(store)
    store.dispatch(navigated(chat('b')))

    release()
    await saving

    await vi.waitFor(() => expect(deleted()).toEqual(['/api/chats/t']))
  })
})

describe('temporary chats of a window before this one', () => {
  it('are deleted once, when core is ready for the first time', async () => {
    const http = createFakeCoreHttp()
    vi.stubGlobal('fetch', http.fetch)
    const fake = fakePlatform()
    createApp({ platform: fake.platform })
    const asked = (): number => http.requests.filter(({ url }) => url.endsWith('/api/chats/temporary')).length
    fake.core.emit({ status: 'starting' } as CoreState)
    await settle()
    expect(asked()).toBe(0)

    fake.core.emit(ready())
    await vi.waitFor(() => expect(asked()).toBe(1))
    fake.core.emit({ status: 'starting' } as CoreState)
    fake.core.emit(ready('b'))
    await settle()

    expect(asked()).toBe(1)
  })
})
