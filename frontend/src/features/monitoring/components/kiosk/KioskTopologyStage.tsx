'use client'

import { GitFork, Lock, Network } from 'lucide-react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/atoms'
import { NetworkTopologyGraph } from '@/features/dashboard/components/topology/NetworkTopologyGraph'
import type { NetworkTopology } from '@/features/dashboard/types'

interface KioskTopologyStageProps {
  topology: NetworkTopology
  isLoading: boolean
  canReadDevices: boolean
  onSelectHost?: (deviceId: number) => void
}

function TopologySummaryBadges({ topology }: { topology: NetworkTopology }) {
  const onlineCount = topology.nodes.filter((n) => n.status === 'online').length
  const offlineCount = topology.nodes.filter((n) => n.status === 'offline').length
  const warningCount = topology.nodes.filter((n) => n.status === 'warning').length
  const abnormalCount = offlineCount + warningCount

  return (
    <div className="flex items-center gap-1.5">
      <span
        title={`在线设备 ${onlineCount} 台`}
        className="inline-flex items-center gap-1.5 rounded-full border border-border bg-surface-2 px-2 py-0.5 text-xs font-medium text-foreground tabular-nums"
      >
        <span className="h-2 w-2 rounded-full bg-success" aria-hidden="true" />
        <span>{onlineCount}</span>
      </span>
      {abnormalCount > 0 && (
        <span
          title={`异常设备 ${abnormalCount} 台`}
          className="inline-flex items-center gap-1.5 rounded-full border border-border bg-surface-2 px-2 py-0.5 text-xs font-medium text-foreground tabular-nums"
        >
          <span
            className={`h-2 w-2 rounded-full ${offlineCount > 0 ? 'bg-danger' : 'bg-warning'}`}
            aria-hidden="true"
          />
          <span>{abnormalCount}</span>
        </span>
      )}
      <span
        title={`拓扑链路 ${topology.links.length} 条`}
        className="inline-flex items-center gap-1 rounded-full border border-border bg-surface-2 px-2 py-0.5 text-xs font-medium text-muted-foreground tabular-nums"
      >
        <GitFork className="h-3 w-3" aria-hidden="true" />
        <span>{topology.links.length}</span>
      </span>
    </div>
  )
}

function StageEmptyNotice({ icon, message }: { icon: 'lock' | 'network'; message: string }) {
  const Icon = icon === 'lock' ? Lock : Network
  return (
    <div className="flex flex-1 flex-col items-center justify-center gap-2.5 text-center">
      <div className="flex h-12 w-12 items-center justify-center rounded-full bg-surface-2 text-muted-foreground/80">
        <Icon className="h-5 w-5" aria-hidden="true" />
      </div>
      <p className="text-sm text-muted-foreground">{message}</p>
    </div>
  )
}

function StageBody({ topology, isLoading, canReadDevices, onSelectHost }: KioskTopologyStageProps) {
  if (!canReadDevices) {
    return <StageEmptyNotice icon="lock" message="无拓扑查看权限" />
  }
  if (isLoading) {
    return <div className="min-h-[320px] flex-1 animate-pulse rounded-lg bg-surface-2" />
  }
  if (topology.nodes.length === 0) {
    return <StageEmptyNotice icon="network" message="暂无拓扑节点" />
  }
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <NetworkTopologyGraph
        topology={topology}
        canEditLayout={false}
        minimal
        onSelectNode={onSelectHost}
      />
    </div>
  )
}

export function KioskTopologyStage({
  topology,
  isLoading,
  canReadDevices,
  onSelectHost,
}: KioskTopologyStageProps) {
  const showSummary = canReadDevices && !isLoading && topology.nodes.length > 0

  return (
    <Card
      data-testid="kiosk-topology-stage"
      className="flex h-full min-h-[440px] w-full flex-col overflow-hidden xl:min-h-0"
    >
      <CardHeader className="shrink-0 px-4 py-3">
        <div className="flex items-center justify-between gap-2">
          <CardTitle className="flex items-center gap-2 text-sm font-semibold">
            <Network className="h-4 w-4 text-primary" aria-hidden="true" />
            <span>网络拓扑</span>
          </CardTitle>
          {showSummary && <TopologySummaryBadges topology={topology} />}
        </div>
      </CardHeader>
      <CardContent className="flex min-h-0 flex-1 flex-col p-3 pt-0">
        <StageBody
          topology={topology}
          isLoading={isLoading}
          canReadDevices={canReadDevices}
          onSelectHost={onSelectHost}
        />
      </CardContent>
    </Card>
  )
}
