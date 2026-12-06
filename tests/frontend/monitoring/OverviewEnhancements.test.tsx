import React, { createRef } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import {
  SyncedCrosshairProvider,
  HealthDistributionBar,
  GroupHealthStrip,
  TopNRankingCard,
  ActiveProblemsCard,
} from '@/features/monitoring/components/overview'
import { PerformanceSection } from '@/features/monitoring/components/sections/PerformanceSection'
import { TemperatureChart } from '@/features/monitoring/components/charts/TemperatureChart'
import { getMonitoringTopN } from '@/features/monitoring/api/monitoring-hosts.api'
import {
  acknowledgeAlert,
  snoozeAlert,
  unsnoozeAlert,
} from '@/features/monitoring/api/monitoring-config.api'
import type { SystemPerformanceDataPoint, TemperatureDataPoint } from '@/features/monitoring/types'
import type {
  ActiveProblemItem,
  AggregateTrendPoint,
  DashboardAnnotation,
  ThresholdSummary,
} from '@/features/monitoring/types/zabbix-monitoring.types'

jest.mock('@/features/monitoring/api/monitoring-hosts.api', () => ({
  getMonitoringTopN: jest.fn(),
}))

jest.mock('@/features/monitoring/api/monitoring-config.api', () => ({
  acknowledgeAlert: jest.fn(),
  snoozeAlert: jest.fn(),
  unsnoozeAlert: jest.fn(),
}))

beforeAll(() => {
  Object.defineProperty(SVGElement.prototype, 'getComputedTextLength', {
    configurable: true,
    value: () => 40,
  })
})

function renderWithQuery(ui: React.ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(<QueryClientProvider client={queryClient}>{ui}</QueryClientProvider>)
}

describe('总览大屏大规模降维升级 (Task 9)', () => {
  beforeEach(() => {
    jest.spyOn(Date, 'now').mockReturnValue(new Date('2026-11-20T12:15:00Z').getTime())
  })

  afterEach(() => {
    jest.restoreAllMocks()
  })

  it('HealthDistributionBar 渲染健康率、5 档微指标砖及色段按钮下钻设备监控', async () => {
    const user = userEvent.setup()
    const onSelectBucket = jest.fn()
    render(
      <HealthDistributionBar
        distribution={{ normal: 10, elevated: 3, overloaded: 2, offline: 1, maintenance: 1 }}
        activeAlertCount={2}
        canReadAlerts
        onSelectBucket={onSelectBucket}
      />
    )

    expect(screen.getByText('全网健康与负载分布')).toBeInTheDocument()
    expect(screen.getByText('纳管 17 台')).toBeInTheDocument()
    expect(screen.getByText('59%')).toBeInTheDocument()
    expect(screen.getByText('健康率')).toBeInTheDocument()
    expect(screen.getByText('活跃告警 2')).toBeInTheDocument()
    expect(screen.queryByText(/点击色段下钻设备监控/)).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: '过载 2 台' }))
    expect(onSelectBucket).toHaveBeenCalledWith('critical')

    await user.click(screen.getByRole('button', { name: '离线 1 台' }))
    expect(onSelectBucket).toHaveBeenCalledWith('offline')

    await user.click(screen.getByText('负载偏高'))
    expect(onSelectBucket).toHaveBeenCalledWith('warning')
  })

  it('HealthDistributionBar 在单台设备与 compact 模式下渲染 5 档等宽微指标砖', () => {
    render(
      <HealthDistributionBar
        distribution={{ normal: 1, elevated: 0, overloaded: 0, offline: 0, maintenance: 0 }}
        compact
      />
    )

    expect(screen.getByText('纳管 1 台')).toBeInTheDocument()
    expect(screen.getAllByText('100%')).toHaveLength(2)
    for (const label of ['正常', '负载偏高', '过载', '离线', '维护中']) {
      expect(screen.getByText(label)).toBeInTheDocument()
    }
  })

  it('GroupHealthStrip 支持单分组全宽指标卡、多分组聚焦/重置及 compact 胶囊模式', async () => {
    const user = userEvent.setup()
    const onSelectGroup = jest.fn()
    const singleGroup = [
      {
        group_id: 7,
        group_name: '核心骨干网',
        total_devices: 8,
        online_devices: 7,
        offline_devices: 1,
        warning_devices: 0,
        max_cpu: 72.5,
        max_memory: 64.0,
      },
    ]

    const { rerender } = render(
      <GroupHealthStrip
        activeGroupId={null}
        onSelectGroup={onSelectGroup}
        groups={singleGroup}
      />
    )

    expect(screen.getByText('分组健康速览')).toBeInTheDocument()
    expect(screen.getByText('1 组')).toBeInTheDocument()
    expect(screen.getByText('在线 7/8')).toBeInTheDocument()
    expect(screen.getByText('离线 1')).toBeInTheDocument()
    expect(screen.getByText('峰值 CPU')).toBeInTheDocument()
    expect(screen.getByText('72.5%')).toBeInTheDocument()
    expect(screen.getByText('内存')).toBeInTheDocument()
    expect(screen.getByText('64.0%')).toBeInTheDocument()

    await user.click(screen.getByText('核心骨干网'))
    expect(onSelectGroup).toHaveBeenCalledWith(7)

    rerender(
      <GroupHealthStrip
        activeGroupId={7}
        onSelectGroup={onSelectGroup}
        groups={[
          ...singleGroup,
          {
            group_id: 8,
            group_name: '汇聚接入层',
            total_devices: 4,
            online_devices: 4,
            offline_devices: 0,
            warning_devices: 0,
            max_cpu: 35.0,
            max_memory: 42.0,
          },
        ]}
      />
    )

    expect(screen.getByText('2 组')).toBeInTheDocument()
    expect(screen.getByText('汇聚接入层')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '重置为全部分组' }))
    expect(onSelectGroup).toHaveBeenCalledWith(null)

    rerender(
      <GroupHealthStrip
        activeGroupId={7}
        onSelectGroup={onSelectGroup}
        groups={singleGroup}
        compact
      />
    )
    expect(screen.getByText('分组速览')).toBeInTheDocument()
    expect(screen.getByText('7/8')).toBeInTheDocument()
    await user.click(screen.getByText('核心骨干网'))
    expect(onSelectGroup).toHaveBeenCalledWith(null)
  })

  it('设备 >5 台默认展示全网聚合态势(Mean/P95/Max)，支持对比昨日同期与切换精选设备对比', async () => {
    const user = userEvent.setup()
    const onToggleCompareYesterday = jest.fn()

    const devices: SystemPerformanceDataPoint['devices'] = {}
    for (let i = 1; i <= 6; i++) {
      devices[`SW-0${i}`] = { cpu: 20 + i * 5, memory: 40 + i * 3 }
    }
    const perf: SystemPerformanceDataPoint[] = [
      { timestamp: '2026-11-20T12:00:00Z', devices },
      { timestamp: '2026-11-20T12:05:00Z', devices },
    ]
    const agg: AggregateTrendPoint[] = [
      {
        timestamp: '2026-11-20T12:00:00Z',
        mean_cpu: 37.5,
        p95_cpu: 50,
        max_cpu: 50,
        mean_memory: 50.5,
        p95_memory: 58,
        max_memory: 58,
        peak_device_id: 6,
        peak_device_name: 'SW-06',
      },
      {
        timestamp: '2026-11-20T12:05:00Z',
        mean_cpu: 40,
        p95_cpu: 52,
        max_cpu: 52,
        mean_memory: 52,
        p95_memory: 60,
        max_memory: 60,
        peak_device_id: 6,
        peak_device_name: 'SW-06',
      },
    ]
    const yesterday: SystemPerformanceDataPoint[] = [
      { timestamp: '2026-11-20T12:00:00Z', devices: { 'SW-01': { cpu: 25, memory: 35 } } },
      { timestamp: '2026-11-20T12:05:00Z', devices: { 'SW-01': { cpu: 28, memory: 38 } } },
    ]
    const annotations: DashboardAnnotation[] = [
      { timestamp: '2026-11-20T12:05:00Z', type: 'reboot', title: 'SW-06 重启' },
      { timestamp: '2026-11-20T12:05:00Z', type: 'alert', title: 'CPU 超限告警' },
    ]

    const { container } = render(
      <SyncedCrosshairProvider>
        <PerformanceSection
          sectionRef={createRef<HTMLDivElement>()}
          chartsInView
          sectionSystemPerformance={{ ok: true }}
          sectionTemperature={{ ok: true }}
          systemPerformance={perf}
          temperatureHistory={[]}
          timeRange="1h"
          onRetry={jest.fn()}
          aggregateTrends={agg}
          yesterdayBaseline={yesterday}
          annotations={annotations}
          compareYesterday
          canReadAlerts
          onToggleCompareYesterday={onToggleCompareYesterday}
        />
      </SyncedCrosshairProvider>
    )

    expect(await screen.findByLabelText('全网聚合态势图')).toBeInTheDocument()
    expect(container.querySelector('[data-series="aggregate:cpu-mean"]')).toBeInTheDocument()
    expect(container.querySelector('[data-series="aggregate:cpu-p95"]')).toBeInTheDocument()
    expect(container.querySelector('[data-series="aggregate:cpu-envelope"]')).toBeInTheDocument()
    expect(container.querySelector('[data-series="aggregate:memory-envelope"]')).toBeInTheDocument()
    expect(container.querySelector('[data-series="aggregate:yesterday-cpu"]')).toBeInTheDocument()
    expect(container.querySelector('[data-annotation-type="reboot"]')).toBeInTheDocument()
    expect(container.querySelector('[data-annotation-type="alert"]')).toBeInTheDocument()

    await user.click(screen.getByRole('switch', { name: '对比昨日同期' }))
    expect(onToggleCompareYesterday).toHaveBeenCalledWith(false)

    await user.click(screen.getByRole('button', { name: '精选设备对比' }))
    expect(await screen.findByLabelText('系统性能趋势图')).toBeInTheDocument()
  })

  it('全网聚合态势支持单点兜底、内存峰值设备下钻及注解圆点交互，且不渲染阈值参考线', async () => {
    const user = userEvent.setup()
    const onSelectHost = jest.fn()
    const agg: AggregateTrendPoint[] = [
      {
        timestamp: '2026-11-20T12:05:00Z',
        mean_cpu: 42,
        p95_cpu: 58,
        max_cpu: 66,
        mean_memory: 55,
        p95_memory: 70,
        max_memory: 82,
        peak_device_id: 6,
        peak_device_name: 'SW-06',
        peak_memory_device_id: 9,
        peak_memory_device_name: 'MEM-09',
      },
    ]
    const thresholds: ThresholdSummary = {
      cpu: { warn: 80, crit: 90 },
      memory: { warn: 80, crit: 90 },
      temperature: { warn: 70, crit: 85 },
    }
    const annotations: DashboardAnnotation[] = [
      {
        timestamp: '2026-11-20T12:05:00Z',
        type: 'maintenance',
        title: '核心交换机割接',
        device_id: 12,
        device_name: 'CORE-12',
      },
    ]

    const { container } = render(
      <SyncedCrosshairProvider>
        <PerformanceSection
          sectionRef={createRef<HTMLDivElement>()}
          chartsInView
          sectionSystemPerformance={{ ok: true }}
          sectionTemperature={{ ok: true }}
          systemPerformance={[]}
          temperatureHistory={[]}
          timeRange="1h"
          onRetry={jest.fn()}
          aggregateTrends={agg}
          thresholds={thresholds}
          annotations={annotations}
          onSelectHost={onSelectHost}
        />
      </SyncedCrosshairProvider>
    )

    expect(await screen.findByLabelText('全网聚合态势图')).toBeInTheDocument()
    expect(container.querySelector('circle[data-series="aggregate:cpu-mean"]')).toBeInTheDocument()
    expect(container.querySelector('circle[data-series="aggregate:memory-mean"]')).toBeInTheDocument()
    expect(container.querySelector('[data-reference-line]')).toBeNull()
    expect(screen.queryByText(/警告|严重/)).not.toBeInTheDocument()

    // 隐藏 CPU，仅看内存时点击交互层使用 peakMemoryDeviceId
    await user.click(screen.getByRole('button', { name: 'CPU' }))
    const overlay = container.querySelector('svg rect[fill="transparent"]')!
    fireEvent.mouseMove(overlay, { clientX: 659, clientY: 50 })
    expect(screen.getByText('内存峰值设备：MEM-09')).toBeInTheDocument()
    expect(screen.getByText('点击查看峰值设备详情')).toBeInTheDocument()
    fireEvent.click(overlay)
    expect(onSelectHost).toHaveBeenCalledWith(9)

    // 注解圆点悬停与点击
    const annDot = container.querySelector('circle[data-annotation-type="maintenance"]')!
    fireEvent.mouseEnter(annDot)
    expect(screen.getByText('核心交换机割接')).toBeInTheDocument()
    fireEvent.click(annDot)
    expect(onSelectHost).toHaveBeenCalledWith(12)

    // 全部指标隐藏时展示「已隐藏全部指标」
    await user.click(screen.getByRole('button', { name: '内存' }))
    expect(screen.getByText('已隐藏全部指标')).toBeInTheDocument()
    expect(container.querySelector('svg[aria-label="全网聚合态势图"]')).toBeNull()
  })

  it('TemperatureChart 消费动态 Warn/Crit 阈值展示底部说明与标注，图内不绘制参考虚线且多图十字游标联动', () => {
    const tempData: TemperatureDataPoint[] = [
      { timestamp: '2026-11-20T12:00:00Z', devices: { 'SW-01': 68 } },
      { timestamp: '2026-11-20T12:05:00Z', devices: { 'SW-01': 72 } },
    ]
    const thresholds: ThresholdSummary = {
      cpu: { warn: 80, crit: 90 },
      memory: { warn: 80, crit: 90 },
      temperature: { warn: 65, crit: 82 },
    }
    const annotations: DashboardAnnotation[] = [
      { timestamp: '2026-11-20T12:05:00Z', type: 'maintenance', title: '割接窗口' },
      { timestamp: '2026-11-20T12:05:00Z', type: 'alert', title: '高温告警' },
    ]

    const { container } = render(
      <SyncedCrosshairProvider>
        <TemperatureChart
          data={tempData}
          timeRange="1h"
          warnThreshold={thresholds.temperature.warn}
          critThreshold={thresholds.temperature.crit}
          annotations={annotations}
          canReadAlerts={false}
        />
        <TemperatureChart
          data={tempData}
          timeRange="1h"
          warnThreshold={thresholds.temperature.warn}
          critThreshold={thresholds.temperature.crit}
        />
      </SyncedCrosshairProvider>
    )

    expect(screen.queryByText('75°C')).not.toBeInTheDocument()
    expect(screen.getAllByText('65°C').length).toBeGreaterThan(0)
    expect(screen.getAllByText('82°C').length).toBeGreaterThan(0)
    expect(container.querySelector('[data-reference-line="temp-warn"]')).toBeNull()
    expect(container.querySelector('[data-reference-line="temp-crit"]')).toBeNull()
    expect(container.querySelector('[data-reference-line]')).toBeNull()
    // 缺 alerts:read 时仅展示维护标注，不渲染 alert 标注
    expect(container.querySelector('[data-annotation-type="maintenance"]')).toBeInTheDocument()
    expect(container.querySelector('[data-annotation-type="alert"]')).not.toBeInTheDocument()

    // 悬停第一张图时，第二张图同步渲染十字虚线
    const overlays = container.querySelectorAll('svg rect[fill="transparent"]')
    fireEvent.mouseMove(overlays[0], { clientX: 659, clientY: 100 })
    expect(container.querySelectorAll('[data-testid="synced-crosshair-line"]').length).toBe(2)
  })

  it('TopNRankingCard 支持指标切换与点击行下钻主机抽屉', async () => {
    const user = userEvent.setup()
    const onSelectHost = jest.fn()
    ;(getMonitoringTopN as jest.Mock).mockResolvedValue({
      metric: 'cpu',
      unit: '%',
      items: [
        {
          device_id: 18,
          device_name: 'Core-SW-18',
          ip_address: '10.0.0.18',
          status: 'online',
          value: 88.5,
          unit: '%',
        },
      ],
    })

    renderWithQuery(<TopNRankingCard groupId={null} onSelectHost={onSelectHost} />)

    expect(await screen.findByText('Core-SW-18')).toBeInTheDocument()
    await user.click(screen.getByText('Core-SW-18'))
    expect(onSelectHost).toHaveBeenCalledWith(18)

    await user.click(screen.getByRole('button', { name: '温度' }))
    await waitFor(() => {
      expect(getMonitoringTopN).toHaveBeenCalledWith('temperature', 5, null)
    })
  })

  it('ActiveProblemsCard 支持接手确认、单条临时静默 (2h/8h/24h) 与取消静默', async () => {
    const user = userEvent.setup()
    const futureSnoozeUntil = new Date(Date.now() + 8 * 3600 * 1000).toISOString()
    ;(acknowledgeAlert as jest.Mock).mockResolvedValue({ success: true })
    ;(snoozeAlert as jest.Mock).mockResolvedValue({
      success: true,
      alert_id: '501',
      snoozed_until: futureSnoozeUntil,
      snoozed_by: 'admin',
      snooze_reason: '等待备件',
    })
    ;(unsnoozeAlert as jest.Mock).mockResolvedValue({ success: true, alert_id: '501' })

    const problems: ActiveProblemItem[] = [
      {
        alert_id: 501,
        device_id: 18,
        device_name: 'Core-SW-18',
        title: '温度过高告警',
        severity: 'critical',
        status: 'active',
        current_value: 86,
        threshold_value: 80,
      },
    ]

    render(
      <ActiveProblemsCard
        problems={problems}
        canReadAlerts
        canUpdateAlerts
      />
    )

    expect(screen.getByRole('link', { name: '详情' })).toHaveAttribute(
      'href',
      '/alerts?id=501'
    )

    // 接手确认
    await user.click(screen.getByRole('button', { name: '接手确认' }))
    await user.click(screen.getByRole('button', { name: '确认接手' }))
    await waitFor(() => {
      expect(acknowledgeAlert).toHaveBeenCalledWith(501, {})
    })
    expect(screen.getByText('已接手')).toBeInTheDocument()

    // 单条临时静默 (8h)
    await user.click(screen.getByRole('button', { name: '临时静默' }))
    expect(screen.getByText(/仅静默当前这一条告警，不影响本机其他告警/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '8h' }))
    await user.type(screen.getByPlaceholderText(/光模块备件/), '等待备件')
    await user.click(screen.getByRole('button', { name: '静默 8h' }))

    await waitFor(() => {
      expect(snoozeAlert).toHaveBeenCalledWith(501, {
        duration_hours: 8,
        reason: '等待备件',
      })
    })
    expect(screen.getByText('已静默')).toBeInTheDocument()

    // 取消静默
    await user.click(screen.getByRole('button', { name: '取消静默' }))
    await waitFor(() => {
      expect(unsnoozeAlert).toHaveBeenCalledWith(501)
    })
  })
})
