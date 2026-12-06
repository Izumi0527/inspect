'use client'

import { useEffect, useState, type Ref } from 'react'
import { MonitorOff, RefreshCw } from 'lucide-react'
import { Button } from '@/components/atoms'
import type { UseMonitoringPageFullResult } from '../hooks/useMonitoringPage'
import { useKioskTopology } from '../hooks/useKioskTopology'
import { resolveActiveAlertCount } from '../utils/monitoring'
import { EngineHealthPopover } from './EngineHealthPopover'
import { KioskTopologyStage } from './kiosk/KioskTopologyStage'
import { PerformanceSection, NetworkSection } from './sections'
import {
  SyncedCrosshairProvider,
  HealthDistributionBar,
  GroupHealthStrip,
  TopNRankingCard,
  ActiveProblemsCard,
} from './overview'

interface KioskMonitoringViewProps {
  page: UseMonitoringPageFullResult
  chartsRef: Ref<HTMLDivElement>
  chartsInView: boolean
  networkRef: Ref<HTMLDivElement>
  networkInView: boolean
}

function formatLocalClock(date: Date): string {
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

function KioskHeader({
  page,
  clockLabel,
  onRefreshAll,
}: {
  page: UseMonitoringPageFullResult
  clockLabel: string
  onRefreshAll: () => void
}) {
  return (
    <header className="flex shrink-0 flex-wrap items-center justify-between gap-2.5 rounded-xl border border-border bg-card px-3.5 py-2.5">
      <div className="flex flex-wrap items-center gap-2.5">
        <span className="relative flex h-2.5 w-2.5" aria-hidden="true">
          <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-success opacity-75" />
          <span className="relative inline-flex h-2.5 w-2.5 rounded-full bg-success" />
        </span>
        <h1 className="text-base font-semibold text-foreground xl:text-lg">
          监控中心 · 值班投屏模式
        </h1>
        <span className="rounded-md border border-border bg-surface-2 px-2 py-0.5 text-xs font-medium text-foreground">
          {page.timeRangeLabel}
        </span>
        <span
          data-testid="kiosk-live-clock"
          className="rounded-md bg-surface-2 px-2 py-0.5 font-mono text-xs text-foreground tabular-nums"
        >
          {clockLabel || '--:--:--'}
        </span>
        <span className="rounded-md bg-surface-2 px-2 py-0.5 text-xs text-muted-foreground tabular-nums">
          {page.kioskCountdownSec}s 后自动刷新
        </span>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <EngineHealthPopover onSelectHost={(id) => page.setSelectedHostId(id)} />
        <Button variant="outline" size="sm" onClick={onRefreshAll} disabled={page.isRefetching}>
          <RefreshCw className={`mr-1.5 h-3.5 w-3.5 ${page.isRefetching ? 'animate-spin' : ''}`} />
          立即刷新
        </Button>
        <Button variant="outline" size="sm" onClick={() => page.setIsKioskMode(false)}>
          <MonitorOff className="mr-1.5 h-3.5 w-3.5" />
          退出投屏 (Esc)
        </Button>
      </div>
    </header>
  )
}

function KioskLeftWing({ page }: { page: UseMonitoringPageFullResult }) {
  const data = page.data
  if (!data) return null
  const activeAlertCount = resolveActiveAlertCount(data)
  const hasGroupSummaries = Boolean(data.groupSummaries && data.groupSummaries.length > 0)

  return (
    <div className="order-2 flex min-h-0 flex-col gap-3 xl:order-1 xl:col-span-3 xl:overflow-y-auto xl:pr-0.5">
      <HealthDistributionBar
        compact
        distribution={data.healthDistribution}
        activeAlertCount={activeAlertCount}
        canReadAlerts={page.canReadAlerts}
        onSelectBucket={(status) => {
          page.setIsKioskMode(false)
          page.navigateToHostsWithStatus(status)
        }}
      />
      {hasGroupSummaries && (
        <div className="rounded-xl border border-border bg-card p-3">
          <GroupHealthStrip
            compact
            groups={data.groupSummaries}
            activeGroupId={page.activeGroupId}
            onSelectGroup={(gid) => page.setActiveGroupId(gid)}
          />
        </div>
      )}
      <TopNRankingCard
        groupId={page.activeGroupId}
        deviceIds={page.deviceIds}
        thresholds={data.thresholds}
        onSelectHost={(id) => page.setSelectedHostId(id)}
      />
      <ActiveProblemsCard
        problems={data.activeProblems}
        canReadAlerts={page.canReadAlerts}
        canUpdateAlerts={page.canUpdateAlerts}
        onSelectHost={(id) => page.setSelectedHostId(id)}
        onActionSuccess={() => void page.refetch()}
      />
    </div>
  )
}

function KioskRightWing({ page, chartsRef, chartsInView, networkRef, networkInView }: KioskMonitoringViewProps) {
  const data = page.data
  if (!data) return null
  const activeGroupName =
    page.activeGroupId !== null && page.activeGroupId > 0
      ? (data.groupSummaries?.find((g) => g.group_id === page.activeGroupId)?.group_name ?? `分组 #${page.activeGroupId}`)
      : null

  return (
    <div className="order-3 flex min-h-0 flex-col gap-3 xl:order-3 xl:col-span-3 xl:overflow-y-auto xl:pr-0.5">
      <PerformanceSection
        sectionRef={chartsRef} chartsInView={chartsInView}
        sectionSystemPerformance={page.envelope?.sections.systemPerformance}
        sectionTemperature={page.envelope?.sections.temperature}
        systemPerformance={data.systemPerformance} temperatureHistory={data.temperatureHistory}
        timeRange={page.timeRange} onRetry={page.refetch} thresholds={data.thresholds}
        aggregateTrends={data.aggregateTrends} yesterdayBaseline={data.yesterdayBaseline}
        annotations={data.annotations} canReadAlerts={page.canReadAlerts}
        compareYesterday={page.compareYesterday} onToggleCompareYesterday={page.setCompareYesterday}
        onSelectHost={(id) => page.setSelectedHostId(id)}
        filterResetKey={`${page.activeGroupId ?? 'all'}:${page.deviceIds.join(',')}`}
        layout="stacked" chartHeight={155} compact
      />
      <NetworkSection
        sectionRef={networkRef} networkInView={networkInView} deviceIds={page.deviceIds}
        activeGroupName={activeGroupName} timeRange={page.timeRange} pageVisible={page.pageVisible}
        sectionNetworkTraffic={page.envelope?.sections.networkTraffic}
        networkTrafficHistory={data.networkTrafficHistory} onRetry={page.refetch}
        chartHeight={155} compact
      />
    </div>
  )
}

export function KioskMonitoringView({
  page,
  chartsRef,
  chartsInView,
  networkRef,
  networkInView,
}: KioskMonitoringViewProps) {
  const { topology, isLoading: isTopologyLoading, canReadDevices, refetchTopology } = useKioskTopology()
  const [clockLabel, setClockLabel] = useState('')

  useEffect(() => {
    const updateClock = () => setClockLabel(formatLocalClock(new Date()))
    updateClock()
    const timer = setInterval(updateClock, 1000)
    return () => clearInterval(timer)
  }, [])

  const handleRefreshAll = () => {
    void page.refetch()
    if (canReadDevices) void refetchTopology()
  }

  return (
    <div
      data-testid="monitoring-kiosk-view"
      className="fixed inset-0 z-40 flex flex-col overflow-y-auto bg-background p-3 xl:overflow-hidden xl:p-4"
    >
      <div className="flex min-h-0 flex-1 flex-col gap-3">
        <KioskHeader page={page} clockLabel={clockLabel} onRefreshAll={handleRefreshAll} />
        {page.data && (
          <SyncedCrosshairProvider>
            <div className="grid min-h-0 flex-1 grid-cols-1 gap-3.5 xl:grid-cols-12">
              <div className="order-1 flex min-h-[440px] flex-col xl:order-2 xl:col-span-6 xl:min-h-0">
                <KioskTopologyStage
                  topology={topology}
                  isLoading={isTopologyLoading}
                  canReadDevices={canReadDevices}
                  onSelectHost={(id) => page.setSelectedHostId(id)}
                />
              </div>
              <KioskLeftWing page={page} />
              <KioskRightWing
                page={page}
                chartsRef={chartsRef}
                chartsInView={chartsInView}
                networkRef={networkRef}
                networkInView={networkInView}
              />
            </div>
          </SyncedCrosshairProvider>
        )}
      </div>
    </div>
  )
}
