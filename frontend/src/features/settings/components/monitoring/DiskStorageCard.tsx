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

function resolvePartitions(disk: SystemMetrics['disk']): DiskPartitionMetrics[] {
  if (disk.partitions && disk.partitions.length > 0) {
    return disk.partitions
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

function DiskPartitionItem({ partition, formatBytes }: DiskPartitionItemProps) {
  const isSystem = partition.role === 'system'
  const safeUsage = Number.isFinite(partition.usage) ? Math.max(0, partition.usage) : 0
  const clampedWidth = Math.min(safeUsage, 100)
  const tone = getUsageTone(safeUsage, partition.role)
  const roleLabel = partition.label || (isSystem ? '系统盘' : '数据盘')
  const badgeClass = isSystem
    ? 'shrink-0 bg-purple-100 text-purple-800 dark:bg-purple-950/60 dark:text-purple-200'
    : 'shrink-0 bg-sky-100 text-sky-800 dark:bg-sky-950/60 dark:text-sky-200'

  return (
    <div
      data-testid={`disk-partition-${partition.mountpoint}`}
      className="rounded-lg border border-border bg-muted/20 p-3.5 space-y-2.5"
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <Badge className={badgeClass}>{roleLabel}</Badge>
          <span className="font-mono font-semibold text-sm truncate">
            {partition.mountpoint}
          </span>
          {partition.fsType ? (
            <span className="shrink-0 text-xs px-1.5 py-0.5 rounded bg-muted text-muted-foreground font-mono">
              {partition.fsType}
            </span>
          ) : null}
        </div>
        <span className={`shrink-0 text-lg font-bold tabular-nums ${tone.text}`}>
          {safeUsage.toFixed(1)}%
        </span>
      </div>

      <div className="w-full bg-muted rounded-full h-2.5">
        <div className={`h-2.5 rounded-full ${tone.bar}`} style={{ width: `${clampedWidth}%` }} />
      </div>

      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 text-xs text-muted-foreground">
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
  const gridColsClass =
    partitions.length >= 3
      ? 'grid-cols-1 md:grid-cols-2 lg:grid-cols-3'
      : 'grid-cols-1 md:grid-cols-2'

  return (
    <Card className="p-4">
      <div className="flex flex-wrap items-center justify-between gap-2 mb-4">
        <div className="flex items-center gap-2">
          <HardDrive className="w-5 h-5 text-purple-600" />
          <h2 className="text-lg font-semibold">磁盘存储</h2>
        </div>
        <div className="flex items-center gap-2 text-xs">
          <Badge className="shrink-0 bg-purple-100 text-purple-800 dark:bg-purple-950/60 dark:text-purple-200">
            系统盘 {systemCount}
          </Badge>
          {dataCount > 0 ? (
            <Badge className="shrink-0 bg-sky-100 text-sky-800 dark:bg-sky-950/60 dark:text-sky-200">
              数据盘 {dataCount}
            </Badge>
          ) : (
            <span className="text-muted-foreground">未检测到独立数据盘</span>
          )}
        </div>
      </div>

      {partitions.length === 0 ? (
        <p className="text-sm text-muted-foreground">暂无磁盘分区数据</p>
      ) : (
        <div className={`grid ${gridColsClass} gap-3`}>
          {partitions.map((partition, index) => (
            <DiskPartitionItem
              key={`${partition.role}:${partition.mountpoint}:${index}`}
              partition={partition}
              formatBytes={formatBytes}
            />
          ))}
        </div>
      )}
    </Card>
  )
}
