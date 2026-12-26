import { registerConfigSync } from './core/configSync'
import { registerDataSync } from './core/dataSync'
import { followCoreState } from './core/followCoreState'
import { followPrompts } from './core/promptsSync'
import { followCoreStream } from './core/stream'
import {
  registerChatList,
  registerProjectFiles,
  registerProjects,
  registerProjectUploads,
  registerTemporaryChat
} from './features/chat'
import { registerModels } from './features/models'
import { followPages, registerPanel } from './features/panel'
import { registerRuns } from './features/runs'
import { registerPromptDrafts } from './features/settings'
import { createAppStore, type AppStore, type AppStoreOptions } from './store/store'

/** Builds what the app runs on. Features register their slices and listeners here, as they gain them. */
export function createApp(options: AppStoreOptions): AppStore {
  const { store, startListening } = createAppStore(options)
  // Listeners first, so no frame arrives before the one that applies it. The stream before core's state, so the
  // first ready state opens it. Like the settings subscription, both live as long as the window.
  registerConfigSync(startListening)
  registerDataSync(startListening)
  registerModels(startListening)
  registerRuns(startListening)
  registerPanel(startListening)
  registerChatList(startListening)
  registerProjects(startListening)
  registerProjectFiles(startListening)
  registerProjectUploads(startListening)
  registerTemporaryChat(startListening)
  registerPromptDrafts()
  followCoreStream({ dispatch: store.dispatch, getState: store.getState, subscribe: store.subscribe })
  followCoreState(options.platform.core, store.dispatch)
  followPages(options.platform, store)
  followPrompts(store.dispatch)
  return store
}
