// Where the window is: a tab, plus the thing open inside it. A Route is the typed form; its path form
// ("chat/<id>") is what gets saved, so the app reopens where it was left.
import type { TabId } from '@shared/settings'

export type Route =
  /** A chat, or a project's page, or with `newChat` a new chat in that project. Never a chat and a project. */
  /** `temporary`: the chat, or the new chat, is deleted when it is left. Never with a project. */
  | { tab: 'chat'; chatId?: string; projectId?: string; newChat?: true; temporary?: true }
  | { tab: 'code'; project?: string; runId?: string }
  | { tab: 'automations'; triggerId?: string }

// A new tab id must get a route variant before the app compiles again: these fail if the unions differ.
type Assert<T extends true> = T
type _RouteCoversTabs = Assert<TabId extends Route['tab'] ? true : false>
type _TabsCoverRoute = Assert<Route['tab'] extends TabId ? true : false>
export type RouteTabsMatch = [_RouteCoversTabs, _TabsCoverRoute]

/** What stands in a chat path where a chat's id would. Ids are UUIDs, so none is called this. */
const projectSegment = 'project'
const temporarySegment = 'temporary'
const newSegment = 'new'

/** The route as a path: `chat`, `chat/<chatId>`, `chat/temporary[/<chatId>]`, `chat/project/<projectId>[/new]`, `code/<project>/<runId>`. Ids are URI-encoded; '' counts as absent. */
export function routePath(route: Route): string {
  let ids: (string | undefined)[]
  switch (route.tab) {
    case 'chat':
      if (route.temporary) {
        ids = [temporarySegment, route.chatId]
        break
      }
      // An open chat says by itself which project it is in.
      ids =
        route.chatId || !route.projectId
          ? [route.chatId]
          : [projectSegment, route.projectId, route.newChat ? newSegment : undefined]
      break
    case 'code':
      // A run belongs to a project, so one without it has nowhere to go.
      ids = [route.project, route.project ? route.runId : undefined]
      break
    case 'automations':
      ids = [route.triggerId]
      break
  }
  const parts: string[] = [route.tab]
  for (const id of ids) {
    if (!id) break
    parts.push(encodeURIComponent(id))
  }
  return parts.join('/')
}

const maxSegments = { chat: 4, code: 3, automations: 2 } as const

/** The route a path names, or null when it names none. Never throws. */
export function parseRoute(path: string): Route | null {
  const segments = path.split('/')
  if (segments.some((segment) => segment === '')) return null
  const [tab, ...rest] = segments
  if (tab !== 'chat' && tab !== 'code' && tab !== 'automations') return null
  if (segments.length > maxSegments[tab]) return null
  let ids: string[]
  try {
    ids = rest.map(decodeURIComponent)
  } catch {
    return null
  }
  // Only the keys present, so toEqual and round trips hold without `undefined` entries.
  switch (tab) {
    case 'chat': {
      const [first, projectId, last] = ids
      if (first === undefined) return { tab }
      if (first === temporarySegment) {
        if (ids.length > 2) return null
        return ids.length === 1 ? { tab, temporary: true } : { tab, chatId: ids[1], temporary: true }
      }
      if (first !== projectSegment) return ids.length === 1 ? { tab, chatId: first } : null
      if (projectId === undefined) return null
      if (last === undefined) return { tab, projectId }
      return last === newSegment ? { tab, projectId, newChat: true } : null
    }
    case 'automations':
      return ids[0] === undefined ? { tab } : { tab, triggerId: ids[0] }
    case 'code': {
      const route: Route = { tab }
      if (ids[0] !== undefined) route.project = ids[0]
      if (ids[1] !== undefined) route.runId = ids[1]
      return route
    }
  }
}

/** The route to open the app on when it was closed on this one: a temporary chat isn't kept, so not even named. */
export function savedRoute(route: Route): Route {
  return route.tab === 'chat' && route.temporary ? { tab: 'chat' } : route
}

export function sameRoute(a: Route, b: Route): boolean {
  return routePath(a) === routePath(b)
}
