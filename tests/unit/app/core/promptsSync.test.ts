import { act } from '@testing-library/react'
import { createElement } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { coreApi } from '@app/core/coreApi'
import { renderWithStore } from '../../renderWithStore'

describe('followPrompts', () => {
  it('asks core nothing when the window gets the focus and nothing shows the list', async () => {
    const { store, coreHttp } = renderWithStore(createElement('div'))
    const asked = (): number =>
      coreHttp.requests.filter((request) => new URL(request.url).pathname === '/api/prompts').length
    // Asked once and let go, so there is a kept answer that a focus could refresh.
    await vi.waitFor(async () => {
      const query = store.dispatch(coreApi.endpoints.listPrompts.initiate(undefined, { forceRefetch: true }))
      query.unsubscribe()
      expect((await query).isSuccess).toBe(true)
    })
    const before = asked()

    act(() => void window.dispatchEvent(new Event('focus')))
    await act(() => new Promise((resolve) => setTimeout(resolve, 20)))

    expect(asked()).toBe(before)
  })
})
