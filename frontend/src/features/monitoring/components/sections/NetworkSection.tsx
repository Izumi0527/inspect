'use client'

import { useEffect, useMemo, useState, type Ref } from 'react'
import { Info } from 'lucide-react'
import type { UseQueryResult } from '@tanstack/react-query'
import { Card, CardHeader, CardTitle, CardContent } from '@/components/atoms'
import { Select, SelectTrigger, SelectValue, SelectContent, SelectItem } from '@/components/ui/select'
import { SectionFailureContent } from '../shared'
import { InterfaceTrafficChartWrapper, TrafficSeriesLegend, ChartSkeleton } from '../charts'
import { useMonitoringDevices } from '../../hooks/useMonitoringDevices'
import { useDeviceInterfaceTraffic } from '../../hooks/useDeviceInterfaceTraffic'
import type { DeviceInterfaceTraffic, MonitoringDataEnvelope, MonitoringDataV2 } from '../../types'

interface NetworkSectionProps {
  sectionRef: Ref<HTMLDivElement>
  networkInView: boolean
  deviceIds: number[]
  activeGroupName?: string | null
  timeRange: string
  pageVisible: boolean
  sectionNetworkTraffic: MonitoringDataEnvelope['sections']['networkTraffic'] | undefined
  networkTrafficHistory: MonitoringDataV2['networkTrafficHistory']
  onRetry: () => void
  chartHeight?: number
  compact?: boolean
}

function AggregateScopeHint() {
  return (
    <div className="flex flex-wrap items-center gap-2">
      <span
        data-slot="traffic-aggregate-scope-hint"
        className="inline-flex items-center gap-1 rounded-md border border-border/70 bg-surface-2 px-2 py-0.5 text-xs text-muted-foreground"
        title="数据来源：当前范围内活跃设备的物理接口总吞吐（采集时已剔除 Eth-Trunk 等聚合口、Vlanif / LoopBack / 子接口，避免与成员物理口重复累加；同一设备 5 分钟桶内取均值，跨设备求和。多台互联设备会同时统计两端端口流量）"
      >
        <Info className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <span>活跃设备物理口聚合总吞吐</span>
      </span>
      <span className="text-xs text-muted-foreground">勾选单台设备可查看各接口流量</span>
    </div>
  )
}

function InterfaceTrafficBody({
  interfaceTraffic,
  timeRange,
  chartHeight,
  compact,
}: {
  interfaceTraffic: UseQueryResult<DeviceInterfaceTraffic, Error>
  timeRange: string
  chartHeight: number
  compact: boolean
}) {
  if (interfaceTraffic.error) {
    return (
      <SectionFailureContent
        title="接口流量"
        message={interfaceTraffic.error.message || '接口流量数据加载失败'}
        onRetry={() => void interfaceTraffic.refetch()}
        className={compact ? 'h-40' : 'h-48'}
      />
    )
  }
  if (interfaceTraffic.isPending || !interfaceTraffic.data) return <ChartSkeleton height={chartHeight} />
  const upInterfaces = interfaceTraffic.data.interfaces ?? []
  if (upInterfaces.length === 0) {
    return (
      <div className={`flex items-center justify-center ${compact ? 'h-40' : 'h-48'}`}>
        <p className="text-sm text-muted-foreground">该设备当前没有 UP 状态的物理或聚合接口</p>
      </div>
    )
  }
  return (
    <InterfaceTrafficChartWrapper
      data={interfaceTraffic.data.points}
      height={chartHeight}
      timeRange={timeRange}
      className={interfaceTraffic.isPlaceholderData ? 'opacity-60 transition-opacity' : 'transition-opacity'}
    />
  )
}

function NetworkHeaderControls({
  singleDeviceId,
  activeInterface,
  onSelectInterface,
  upInterfaces,
  compact,
}: {
  singleDeviceId: number | null
  activeInterface: string
  onSelectInterface: (value: string) => void
  upInterfaces: Array<{ name: string; label: string; description?: string }>
  compact: boolean
}) {
  if (singleDeviceId === null) return compact ? null : <AggregateScopeHint />
  return (
    <Select value={activeInterface} onValueChange={onSelectInterface}>
      <SelectTrigger className="h-9 w-auto min-w-40 max-w-64 gap-2 text-sm" aria-label="接口选择">
        <SelectValue placeholder="选择接口" />
      </SelectTrigger>
      <SelectContent className="max-w-[min(32rem,calc(100vw-2rem))]">
        {upInterfaces.map((item) => (
          <SelectItem key={item.name} value={item.name} description={item.description}>
            {item.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

function resolveScopeLabel(
  singleDeviceId: number | null,
  deviceIds: number[],
  devices: Array<{ id: number; name: string; ipAddress?: string }>,
  activeGroupName?: string | null
): string {
  if (singleDeviceId !== null) {
    const device = devices.find((item) => item.id === singleDeviceId)
    if (!device) return `设备 #${singleDeviceId}`
    return device.ipAddress ? `${device.name} · ${device.ipAddress}` : device.name
  }
  if (deviceIds.length > 1) return `已选 ${deviceIds.length} 台`
  const groupName = activeGroupName?.trim()
  return groupName ? `分组 · ${groupName}` : '全部设备'
}

export function NetworkSection({
  sectionRef,
  networkInView,
  deviceIds,
  activeGroupName,
  timeRange,
  pageVisible,
  sectionNetworkTraffic,
  networkTrafficHistory,
  onRetry,
  chartHeight = 260,
  compact = false,
}: NetworkSectionProps) {
  const singleDeviceId = deviceIds.length === 1 ? deviceIds[0] : null
  const { data: devices = [] } = useMonitoringDevices()
  const [selectedInterface, setSelectedInterface] = useState('')

  useEffect(() => { setSelectedInterface('') }, [singleDeviceId])

  const interfaceTraffic = useDeviceInterfaceTraffic({
    deviceId: networkInView ? singleDeviceId : null,
    timeRange,
    interfaceName: selectedInterface,
    enablePolling: pageVisible,
  })
  const upInterfaces = useMemo(() => interfaceTraffic.data?.interfaces ?? [], [interfaceTraffic.data])

  useEffect(() => {
    if (selectedInterface === '' || !interfaceTraffic.data) return
    if (!upInterfaces.some((item) => item.name === selectedInterface)) setSelectedInterface('')
  }, [interfaceTraffic.data, selectedInterface, upInterfaces])

  const activeInterface = selectedInterface !== '' ? selectedInterface : (interfaceTraffic.data?.interface ?? '')
  const scopeLabel = useMemo(
    () => resolveScopeLabel(singleDeviceId, deviceIds, devices, activeGroupName),
    [activeGroupName, deviceIds, devices, singleDeviceId]
  )

  return (
    <section ref={sectionRef}>
      <Card>
        <CardHeader className={compact ? 'px-3 pt-3 pb-1.5' : 'pb-2'}>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
            <CardTitle className={compact ? 'text-sm' : 'text-base'}>流量监控</CardTitle>
            <span className={`truncate text-muted-foreground ${compact ? 'text-xs' : 'text-sm'}`}>{scopeLabel}</span>
            <NetworkHeaderControls
              singleDeviceId={singleDeviceId} activeInterface={activeInterface}
              onSelectInterface={setSelectedInterface} upInterfaces={upInterfaces} compact={compact}
            />
            <div className="ml-auto"><TrafficSeriesLegend /></div>
          </div>
        </CardHeader>
        <CardContent className={compact ? 'px-3 pb-3 pt-0' : undefined}>
          {!networkInView ? (
            <ChartSkeleton height={chartHeight} />
          ) : singleDeviceId !== null ? (
            <InterfaceTrafficBody interfaceTraffic={interfaceTraffic} timeRange={timeRange} chartHeight={chartHeight} compact={compact} />
          ) : sectionNetworkTraffic?.ok === false ? (
            <SectionFailureContent
              title="流量监控"
              message={sectionNetworkTraffic?.message ?? '网络流量数据加载失败'}
              onRetry={onRetry}
              className={compact ? 'h-40' : 'h-48'}
            />
          ) : (
            <InterfaceTrafficChartWrapper data={networkTrafficHistory ?? []} height={chartHeight} timeRange={timeRange} />
          )}
        </CardContent>
      </Card>
    </section>
  )
}
