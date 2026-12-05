'use client'

import { Card } from '@/components/ui/card'
import { Badge } from '@/components/ui/badge'
import { HardDrive } from 'lucide-react'
import type { DiskPartitionMetrics, SystemMetrics } from '../../types/monitoring.types'

interface DiskStorageCardProps {
  disk: SystemMetrics['disk']
  formatBytes: (bytes: number) => string
}

interface DiskPartitionItemProps {
  partition: DiskPartitionMetrics
  index: number
  formatBytes: (bytes: number) => string
}

function getUsageTone(usage: number, role: DiskPartitionMetrics['role']) {
  if (usage > 80) {
    return { text: 'text-red-600', bar: 'bg-red-600' }
  }
  if (usage > 60) {
    return { text: 'text-yellow-600 dark:text-yellow-500', bar: 'bg-yellow-500' }
  }
  if (role === 'data') {
    return { text: 'text-sky-600', bar: 'bg-sky-600' }
  }
  return { text: 'text-purple-600', bar: 'bg-purple-600' }
}

function sortPartitions(partitions: DiskPartitionMetrics[]): DiskPartitionMetrics[] {
  return [...partitions].sort((a, b) => {
    const rankA = a.role === 'system' ? 0 : 1
    const rankB = b.role === 'system' ? 0 : 1
    return rankA - rankB
  })
}

function resolvePartitions(disk: SystemMetrics['disk']): DiskPartitionMetrics[] {
  if (disk.partitions && disk.partitions.length > 0) {
    return sortPartitions(disk.partitions)
  }
  if (disk.total > 0) {
    return [
      {
        mountpoint: '/',
        device: '',
        fsType: '',
        role: 'system',
        label: '系统盘',
        total: disk.total,
        used: disk.used,
        free: disk.free,
        usage: disk.usage,
      },
    ]
  }
  return []
}

function DiskPartitionItem({ partition, index, formatBytes }: DiskPartitionItemProps) {
  const isSystem = partition.role === 'system'
  const safeUsage = Number.isFinite(partition.usage) ? Math.max(0, partition.usage) : 0
  const clampedWidth = Math.min(safeUsage, 100)
  const tone = getUsageTone(safeUsage, partition.role)
  const roleLabel = partition.label || (isSystem ? '系统盘' : '数据盘')
  const badgeClass = isSystem
    ? 'shrink-0 whitespace-nowrap text-[11px] px-1.5 py-0.5 bg-purple-100 text-purple-800 dark:bg-purple-950/60 dark:text-purple-200'
    : 'shrink-0 whitespace-nowrap text-[11px] px-1.5 py-0.5 bg-sky-100 text-sky-800 dark:bg-sky-950/60 dark:text-sky-200'
  const itemClass = index > 0 ? 'pt-3 border-t border-border/70 space-y-2' : 'space-y-2'

  return (
    <div data-testid={`disk-partition-${partition.mountpoint}`} className={itemClass}>
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 min-w-0">
          <Badge className={badgeClass}>{roleLabel}</Badge>
          <span className="font-mono text-xs font-semibold truncate">{partition.mountpoint}</span>
          {partition.fsType ? (
            <span className="text-[11px] text-muted-foreground shrink-0 font-mono">
              {partition.fsType}
            </span>
          ) : null}
        </div>
        <span className={`text-base font-bold tabular-nums shrink-0 ${tone.text}`}>
          {safeUsage.toFixed(1)}%
        </span>
      </div>

      <div className="w-full bg-muted rounded-full h-2">
        <div className={`h-2 rounded-full ${tone.bar}`} style={{ width: `${clampedWidth}%` }} />
      </div>

      <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-0.5 text-xs text-muted-foreground">
        <span>已用: {formatBytes(partition.used)}</span>
        <span>可用: {formatBytes(partition.free)}</span>
        <span>总计: {formatBytes(partition.total)}</span>
      </div>
    </div>
  )
}

export function DiskStorageCard({ disk, formatBytes }: DiskStorageCardProps) {
  const partitions = resolvePartitions(disk)
  const systemCount = partitions.filter((p) => p.role === 'system').length
  const dataCount = partitions.filter((p) => p.role === 'data').length

  return (
    <Card className="p-4 h-full flex flex-col">
      <div className="flex flex-wrap items-center justify-between gap-2 mb-4">
        <div className="flex items-center gap-2 min-w-0">
          <HardDrive className="w-5 h-5 text-purple-600 shrink-0" />
          <h3 className="font-semibold">磁盘存储</h3>
        </div>
        <div className="flex items-center gap-1.5 shrink-0">
          <Badge className="shrink-0 whitespace-nowrap text-[11px] px-1.5 py-0.5 bg-purple-100 text-purple-800 dark:bg-purple-950/60 dark:text-purple-200">
            系统盘 {systemCount}
          </Badge>
          {dataCount > 0 ? (
            <Badge className="shrink-0 whitespace-nowrap text-[11px] px-1.5 py-0.5 bg-sky-100 text-sky-800 dark:bg-sky-950/60 dark:text-sky-200">
              数据盘 {dataCount}
            </Badge>
          ) : (
            <span className="text-[11px] text-muted-foreground whitespace-nowrap">
              未检测到独立数据盘
            </span>
          )}
        </div>
      </div>

      {partitions.length === 0 ? (
        <p className="text-sm text-muted-foreground">暂无磁盘分区数据</p>
      ) : (
        <div className="space-y-3">
          {partitions.map((partition, index) => (
            <DiskPartitionItem
              key={`${partition.role}:${partition.mountpoint}:${index}`}
              partition={partition}
              index={index}
              formatBytes={formatBytes}
            />
          ))}
        </div>
      )}
    </Card>
  )
}
