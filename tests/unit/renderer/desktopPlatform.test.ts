import { afterEach, describe, expect, it, vi } from 'vitest'
import { desktopPlatform } from '../../../src/renderer/src/desktopPlatform'
import type { Api } from '@shared/ipc'
import type { CoreState } from '@shared/core'
import { defaultSettings } from '@shared/settings'

function buildApi(): Api {
  return {
    app: { quit: vi.fn().mockResolvedValue('quit'), apiKey: vi.fn().mockResolvedValue('the-key') },
    core: {
      getState: vi.fn().mockResolvedValue('state'),
      onState: vi.fn().mockReturnValue('off-state'),
      restart: vi.fn().mockResolvedValue('restart'),
      openLog: vi.fn().mockResolvedValue('log'),
      openCoreLog: vi.fn().mockResolvedValue('core-log')
    },
    settings: {
      get: vi.fn().mockResolvedValue(defaultSettings),
      update: vi.fn().mockResolvedValue(defaultSettings),
      onChange: vi.fn().mockReturnValue('off-change')
    },
    appWindow: {
      minimize: vi.fn().mockResolvedValue('min'),
      toggleMaximize: vi.fn().mockResolvedValue('toggle'),
      close: vi.fn().mockResolvedValue('close'),
      isMaximized: vi.fn().mockResolvedValue(true),
      onMaximizedChange: vi.fn().mockReturnValue('off-max'),
      edit: vi.fn().mockResolvedValue('edit')
    },
    files: {
      locations: vi.fn().mockResolvedValue('locations'),
      openFolder: vi.fn().mockResolvedValue('opened'),
      pick: vi.fn().mockResolvedValue(true),
      exportChat: vi.fn().mockResolvedValue(true),
      linkSource: vi.fn().mockResolvedValue(true),
      openFile: vi.fn().mockResolvedValue('file'),
      openInOwnApp: vi.fn().mockResolvedValue('own-app'),
      showInFolder: vi.fn().mockResolvedValue('shown')
    },
    browser: { open: vi.fn() },
    data: { backup: vi.fn() }
  } as unknown as Api
}

describe('desktopPlatform', () => {
  it('is the desktop kind', () => {
    expect(desktopPlatform(buildApi()).kind).toBe('desktop')
  })

  it('forwards each member to its window.api counterpart with the same arguments and result', async () => {
    const api = buildApi()
    const platform = desktopPlatform(api)
    const callback = vi.fn()
    const maxCallback = vi.fn()
    const changeCallback = vi.fn()

    expect(await platform.core.state()).toBe('state')
    expect(api.core.getState).toHaveBeenCalledWith()
    expect(platform.core.onState(callback)).toBe('off-state')
    expect(api.core.onState).toHaveBeenCalledWith(callback)
    expect(await platform.core.restart?.()).toBe('restart')
    expect(await platform.core.openLog?.()).toBe('log')
    expect(await platform.core.openCoreLog?.()).toBe('core-log')
    expect(api.core.openCoreLog).toHaveBeenCalledOnce()

    expect(platform.prefs.onChange(changeCallback)).toBe('off-change')
    expect(api.settings.onChange).toHaveBeenCalledWith(changeCallback)

    expect(await platform.window?.minimize()).toBe('min')
    expect(await platform.window?.toggleMaximize()).toBe('toggle')
    expect(await platform.window?.close()).toBe('close')
    expect(await platform.window?.isMaximized()).toBe(true)
    expect(platform.window?.onMaximizedChange(maxCallback)).toBe('off-max')
    expect(api.appWindow.onMaximizedChange).toHaveBeenCalledWith(maxCallback)
    expect(await platform.window?.edit('copy')).toBe('edit')
    expect(api.appWindow.edit).toHaveBeenCalledWith('copy')

    expect(await platform.files?.locations()).toBe('locations')
    expect(await platform.files?.openFolder('logs')).toBe('opened')
    expect(api.files.openFolder).toHaveBeenCalledWith('logs')
    expect(await platform.files?.pick('modelsDir')).toBe(true)
    expect(api.files.pick).toHaveBeenCalledWith('modelsDir')
    expect(await platform.files?.exportChat('c1')).toBe(true)
    expect(api.files.exportChat).toHaveBeenCalledWith('c1')
    const picked = new File(['a'], 'a.txt')
    expect(await platform.files?.linkSource('a1', picked, 'hash')).toBe(true)
    expect(api.files.linkSource).toHaveBeenCalledWith('a1', picked, 'hash')
    expect(await platform.files?.openFile()).toBe('file')
    expect(await platform.files?.openInOwnApp('a1')).toBe('own-app')
    expect(api.files.openInOwnApp).toHaveBeenCalledWith('a1')
    expect(await platform.files?.showInFolder('a1')).toBe('shown')
    expect(api.files.showInFolder).toHaveBeenCalledWith('a1')

    expect(await platform.quit?.()).toBe('quit')

    expect(await platform.apiKey?.('new')).toBe('the-key')
    expect(api.app.apiKey).toHaveBeenCalledWith('new')
  })

  it('hands out the settings api object itself as prefs, and the browser and data ones as they are', () => {
    const api = buildApi()
    expect(desktopPlatform(api).prefs).toBe(api.settings)
    expect(desktopPlatform(api).browser).toBe(api.browser)
    expect(desktopPlatform(api).data).toBe(api.data)
  })

  describe('storage', () => {
    afterEach(() => {
      localStorage.clear()
      vi.restoreAllMocks()
    })

    it('reads back what was set, and forgets a key set to null', () => {
      const { storage } = desktopPlatform(buildApi())

      storage.set('chat.draft:new', 'Hello')
      expect(storage.get('chat.draft:new')).toBe('Hello')

      storage.set('chat.draft:new', null)
      expect(storage.get('chat.draft:new')).toBeNull()
    })

    it('reads nothing and does not throw when localStorage does', () => {
      const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
      vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
        throw new Error('blocked')
      })
      vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
        throw new Error('blocked')
      })
      const { storage } = desktopPlatform(buildApi())

      expect(() => storage.set('chat.draft:new', 'Hello')).not.toThrow()
      expect(storage.get('chat.draft:new')).toBeNull()
      expect(warn).toHaveBeenCalledOnce()
      expect(warn).toHaveBeenCalledWith('storage unavailable')
    })
  })

  it('passes a core state through unchanged', async () => {
    const api = buildApi()
    const state: CoreState = { status: 'starting' } as CoreState
    vi.mocked(api.core.getState).mockResolvedValue(state)
    expect(await desktopPlatform(api).core.state()).toBe(state)
  })
})
