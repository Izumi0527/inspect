import React from 'react'
import { render, screen, waitFor, within } from '@testing-library/react'

import { MonitoringDashboard } from '@/features/settings/components/monitoring/MonitoringDashboard'
import { SettingsShellProvider } from '@/features/settings/context/SettingsShellContext'
import type { SystemMetrics } from '@/features/settings/types/monitoring.types'

const mockUseSystemMonitoring = jest.fn()

jest.mock('@/features/settings/hooks/useSystemMonitoring', () => ({
  useSystemMonitoring: (...args: unknown[]) => mockUseSystemMonitoring(...args),
}))

const GIB = 1024 ** 3

const createMetrics = (disk: SystemMetrics['disk']): SystemMetrics => ({
  cpu: { usage: 18.5, cores: 8 },
  memory: { usage: 50.0, used: 8 * GIB, free: 8 * GIB, total: 16 * GIB },
  disk,
  network: {
    bytesReceived: 1024,
    bytesSent: 2048,
    packetsReceived: 10,
    packetsSent: 20,
  },
})

const renderDashboard = (disk: SystemMetrics['disk']) => {
  mockUseSystemMonitoring.mockReturnValue({
    metrics: createMetrics(disk),
    services: [],
    system: {
      hostname: 'inspect-prod',
      platform: 'Ubuntu',
      osVersion: '24.04 LTS',
      nodeVersion: 'go1.23.5',
      uptime: 7200,
      processUptime: 120,
    },
    history: undefined,
    timestamp: 1710000000,
    isLoading: false,
    error: null,
    refetch: jest.fn(),
  })

  return render(
    <SettingsShellProvider activeTabKey="monitoring">
      <MonitoringDashboard />
    </SettingsShellProvider>
  )
}

describe('MonitoringDashboard 磁盘存储分区展示', () => {
  beforeEach(() => {
    mockUseSystemMonitoring.mockReset()
  })

  it('同时存在系统盘(89.0%)与数据盘(2.0%)时清晰区分角色、告警色与容量', async () => {
    renderDashboard({
      total: 1000 * GIB,
      used: 109 * GIB,
      free: 891 * GIB,
      usage: 10.9,
      partitions: [
        {
          mountpoint: '/',
          device: '/dev/sda1',
          fsType: 'ext4',
          role: 'system',
          label: '系统盘',
          total: 100 * GIB,
          used: 89 * GIB,
          free: 11 * GIB,
          usage: 89.0,
        },
        {
          mountpoint: '/data',
          device: '/dev/sdb1',
          fsType: 'xfs',
          role: 'data',
          label: '数据盘',
          total: 900 * GIB,
          used: 18 * GIB,
          free: 882 * GIB,
          usage: 2.0,
        },
      ],
    })

    await waitFor(() => {
      expect(screen.getByText('磁盘存储')).toBeInTheDocument()
    })

    expect(screen.getByText('系统盘 1')).toBeInTheDocument()
    expect(screen.getByText('数据盘 1')).toBeInTheDocument()

    const sysCard = within(screen.getByTestId('disk-partition-/'))
    expect(sysCard.getByText('系统盘')).toBeInTheDocument()
    expect(sysCard.getByText('/')).toBeInTheDocument()
    expect(sysCard.getByText('ext4')).toBeInTheDocument()
    const sysPct = sysCard.getByText('89.0%')
    expect(sysPct).toHaveClass('text-red-600')
    expect(sysCard.getByText('已用: 89.00 GB')).toBeInTheDocument()
    expect(sysCard.getByText('可用: 11.00 GB')).toBeInTheDocument()
    expect(sysCard.getByText('总计: 100.00 GB')).toBeInTheDocument()

    const dataCard = within(screen.getByTestId('disk-partition-/data'))
    expect(dataCard.getByText('数据盘')).toBeInTheDocument()
    expect(dataCard.getByText('/data')).toBeInTheDocument()
    expect(dataCard.getByText('xfs')).toBeInTheDocument()
    const dataPct = dataCard.getByText('2.0%')
    expect(dataPct).toHaveClass('text-sky-600')
    expect(dataCard.getByText('已用: 18.00 GB')).toBeInTheDocument()
    expect(dataCard.getByText('可用: 882.00 GB')).toBeInTheDocument()
    expect(dataCard.getByText('总计: 900.00 GB')).toBeInTheDocument()
  })

  it('旧版接口未返回 partitions 时优雅回退展示默认系统盘', async () => {
    renderDashboard({
      total: 200 * GIB,
      used: 100 * GIB,
      free: 100 * GIB,
      usage: 50.0,
    })

    await waitFor(() => {
      expect(screen.getByText('磁盘存储')).toBeInTheDocument()
    })

    expect(screen.getByText('系统盘 1')).toBeInTheDocument()
    expect(screen.getByText('未检测到独立数据盘')).toBeInTheDocument()

    const sysCard = within(screen.getByTestId('disk-partition-/'))
    expect(sysCard.getByText('系统盘')).toBeInTheDocument()
    expect(sysCard.getByText('/')).toBeInTheDocument()
    expect(sysCard.getByText('50.0%')).toHaveClass('text-purple-600')
    expect(sysCard.getByText('已用: 100.00 GB')).toBeInTheDocument()
    expect(sysCard.getByText('可用: 100.00 GB')).toBeInTheDocument()
    expect(sysCard.getByText('总计: 200.00 GB')).toBeInTheDocument()
  })

  it('多块数据盘(>=3分区)与 0 B / 负值边界渲染正常且不产生 NaN', async () => {
    renderDashboard({
      total: 300 * GIB,
      used: 65 * GIB,
      free: 235 * GIB,
      usage: 21.7,
      partitions: [
        {
          mountpoint: '/',
          device: '/dev/sda1',
          fsType: 'ext4',
          role: 'system',
          label: '系统盘',
          total: 100 * GIB,
          used: 65 * GIB,
          free: 35 * GIB,
          usage: 65.0,
        },
        {
          mountpoint: '/data1',
          device: '/dev/sdb1',
          fsType: 'xfs',
          role: 'data',
          label: '数据盘 1',
          total: 0,
          used: 0.5,
          free: -128,
          usage: 0,
        },
        {
          mountpoint: '/data2',
          device: '/dev/sdc1',
          fsType: 'ext4',
          role: 'data',
          label: '数据盘 2',
          total: 200 * GIB,
          used: 200 * GIB,
          free: 0,
          usage: 120.5,
        },
      ],
    })

    await waitFor(() => {
      expect(screen.getByText('系统盘 1')).toBeInTheDocument()
    })

    expect(screen.getAllByText('数据盘 2')).toHaveLength(2)

    const sysCard = within(screen.getByTestId('disk-partition-/'))
    expect(sysCard.getByText('65.0%')).toBeInTheDocument()

    const data1Card = within(screen.getByTestId('disk-partition-/data1'))
    expect(data1Card.getByText('数据盘 1')).toBeInTheDocument()
    expect(data1Card.getByText('0.0%')).toBeInTheDocument()
    expect(data1Card.getByText('已用: 0.50 B')).toBeInTheDocument()
    expect(data1Card.getByText('可用: 0 B')).toBeInTheDocument()
    expect(data1Card.getByText('总计: 0 B')).toBeInTheDocument()

    const data2Card = within(screen.getByTestId('disk-partition-/data2'))
    expect(data2Card.getByText('数据盘 2')).toBeInTheDocument()
    expect(data2Card.getByText('120.5%')).toHaveClass('text-red-600')
    expect(data2Card.getByText('可用: 0 B')).toBeInTheDocument()
  })

  it('CPU、内存、磁盘存储位于同一三列网格容器，且数据盘在前时仍保持系统盘在上、数据盘在下', async () => {
    const { container } = renderDashboard({
      total: 1000 * GIB,
      used: 109 * GIB,
      free: 891 * GIB,
      usage: 10.9,
      partitions: [
        {
          mountpoint: '/data',
          device: '/dev/sdb1',
          fsType: 'xfs',
          role: 'data',
          label: '数据盘',
          total: 900 * GIB,
          used: 18 * GIB,
          free: 882 * GIB,
          usage: 2.0,
        },
        {
          mountpoint: '/',
          device: '/dev/sda1',
          fsType: 'ext4',
          role: 'system',
          label: '系统盘',
          total: 100 * GIB,
          used: 89 * GIB,
          free: 11 * GIB,
          usage: 89.0,
        },
      ],
    })

    await waitFor(() => {
      expect(screen.getByText('磁盘存储')).toBeInTheDocument()
    })

    const grid = container.querySelector('.md\\:grid-cols-3')
    expect(grid).not.toBeNull()
    expect(within(grid as HTMLElement).getByText('CPU')).toBeInTheDocument()
    expect(within(grid as HTMLElement).getByText('内存')).toBeInTheDocument()
    expect(within(grid as HTMLElement).getByText('磁盘存储')).toBeInTheDocument()

    const partitionNodes = Array.from(
      container.querySelectorAll('[data-testid^="disk-partition-"]')
    )
    expect(partitionNodes.map((node) => node.getAttribute('data-testid'))).toEqual([
      'disk-partition-/',
      'disk-partition-/data',
    ])
  })
})
