import React, { StrictMode } from 'react'
import { render, screen, waitFor } from '@testing-library/react'
import type { DashboardData } from '@/features/dashboard/types'
import { useDashboardData } from '@/features/dashboard/hooks/useDashboard'
import { fetchDashboardData, searchDevices } from '@/features/dashboard/api/dashboard.api'

jest.mock('@/features/dashboard/api/dashboard.api', () => ({
  fetchDashboardData: jest.fn(),
  searchDevices: jest.fn(),
}))

const mockedFetchDashboardData = jest.mocked(fetchDashboardData)
const mockedSearchDevices = jest.mocked(searchDevices)

function DashboardHookProbe() {
  const { data, isInitialLoading, error } = useDashboardData()

  if (error) {
    return <div>{error}</div>
  }

  if (isInitialLoading || !data) {
    return <div>loading</div>
  }

  return <div>{data.activeAlerts[0]?.device ?? 'done'}</div>
}

describe('useDashboardData', () => {
  it('在严格模式下复用同一轮总览请求，避免开发环境重复拉取', async () => {
    let resolveRequest: ((value: DashboardData) => void) | undefined
    mockedSearchDevices.mockResolvedValue([])
    mockedFetchDashboardData.mockReturnValue(
      new Promise<DashboardData>((resolve) => {
        resolveRequest = resolve
      })
    )

    render(
      <StrictMode>
        <DashboardHookProbe />
      </StrictMode>
    )

    await waitFor(() => {
      expect(mockedFetchDashboardData).toHaveBeenCalledTimes(1)
    })

    resolveRequest?.({
      activeAlerts: [
        {
          id: 1,
          device: 'core-sw-01',
          message: 'CPU 过高',
          severity: 'high',
          time: '2026-04-27T08:10:00.000Z',
        },
      ],
      activeAlertsTotal: 1,
      networkOverview: [],
      networkTopology: { nodes: [], links: [] },
      lastUpdated: new Date('2026-04-27T08:10:00.000Z'),
      sections: {
        stats: { ok: true },
        activeAlerts: { ok: true },
        networkOverview: { ok: true },
      },
      permissions: {
        devices: true,
        alerts: true,
        monitoring: true,
        inspections: true,
      },
    })

    expect(await screen.findByText('core-sw-01')).toBeInTheDocument()
  })
})
