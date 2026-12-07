import { fireEvent, screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { useGetConfigSearchQuery, useGetSearchQuery } from '@app/core/generated'
import { updateSearchSettings } from '@app/features/settings/searchSettings'
import { useAppDispatch } from '@app/store/hooks'
import { coreWrites } from '../../../fakeCoreHttp'
import { exampleConnection, renderWithStore } from '../../../renderWithStore'

const ready = { status: 'ready', port: 53121, version: '1', connection: exampleConnection } as const

function Probe(): React.JSX.Element {
  const dispatch = useAppDispatch()
  useGetConfigSearchQuery()
  const { data } = useGetSearchQuery()
  return (
    <button type="button" onClick={() => void dispatch(updateSearchSettings({ provider: 'brave' }))}>
      Save {data?.provider ?? 'unknown'}
    </button>
  )
}

const searchReads = (http: ReturnType<typeof renderWithStore>['coreHttp']): number =>
  http.requests.filter((r) => r.method === 'GET' && new URL(r.url).pathname === '/api/search').length

describe('updateSearchSettings', () => {
  it('PUTs the last rev with the cached value merged with the change', async () => {
    const { coreHttp } = renderWithStore(<Probe />, {}, { coreState: ready })

    fireEvent.click(await screen.findByRole('button', { name: 'Save duckduckgo' }))

    await waitFor(() =>
      expect(coreWrites(coreHttp)).toEqual([
        {
          method: 'PUT',
          path: '/api/config/search',
          body: { rev: 1, value: { provider: 'brave', searxngUrl: null } }
        }
      ])
    )
  })

  it('asks GET /api/search again after the write', async () => {
    const { coreHttp } = renderWithStore(<Probe />, {}, { coreState: ready })

    fireEvent.click(await screen.findByRole('button', { name: 'Save duckduckgo' }))

    expect(await screen.findByRole('button', { name: 'Save brave' })).toBeInTheDocument()
    expect(searchReads(coreHttp)).toBe(2)
  })
})
