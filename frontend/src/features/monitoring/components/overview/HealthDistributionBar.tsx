'use client'

import { Activity } from 'lucide-react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/atoms'
import { cn } from '@/utils/cn'
import type { HealthDistributionBuckets } from '../../types/zabbix-monitoring.types'

interface HealthDistributionBarProps {
  distribution?: HealthDistributionBuckets
  onSelectBucket?: (status: string) => void
  activeAlertCount?: number
  canReadAlerts?: boolean
  compact?: boolean
  className?: string
}

interface BucketMeta {
  key: keyof HealthDistributionBuckets
  label: string
  statusFilter: string
  barClass: string
  tileActiveClass: string
}

const BUCKET_METAS: readonly BucketMeta[] = [
  { key: 'normal', label: '正常', statusFilter: 'online', barClass: 'bg-success', tileActiveClass: 'border-success/30 bg-success-soft/75 text-success-soft-foreground hover:bg-success-soft' },
  { key: 'elevated', label: '负载偏高', statusFilter: 'warning', barClass: 'bg-warning', tileActiveClass: 'border-warning/30 bg-warning-soft/75 text-warning-soft-foreground hover:bg-warning-soft' },
  { key: 'overloaded', label: '过载', statusFilter: 'critical', barClass: 'bg-danger', tileActiveClass: 'border-danger/30 bg-danger-soft/75 text-danger-soft-foreground hover:bg-danger-soft' },
  { key: 'offline', label: '离线', statusFilter: 'offline', barClass: 'bg-unknown', tileActiveClass: 'border-unknown/30 bg-unknown-soft/75 text-unknown-soft-foreground hover:bg-unknown-soft' },
  { key: 'maintenance', label: '维护中', statusFilter: 'maintenance', barClass: 'bg-info', tileActiveClass: 'border-info/30 bg-info-soft/75 text-info-soft-foreground hover:bg-info-soft' },
]

function formatBucketPct(count: number, total: number): string {
  if (total <= 0 || count <= 0) return '0%'
  const raw = (count / total) * 100
  return Number.isInteger(raw) ? `${raw}%` : `${raw.toFixed(1)}%`
}

function resolveRateColorClass(distribution: HealthDistributionBuckets): string {
  if (distribution.overloaded > 0 || distribution.offline > 0) return 'text-danger'
  if (distribution.elevated > 0) return 'text-warning'
  return 'text-success'
}

interface HealthSpectrumProps {
  distribution: HealthDistributionBuckets
  total: number
  compact: boolean
  onSelectBucket?: (status: string) => void
}

function HealthSpectrumRow({ distribution, total, compact, onSelectBucket }: HealthSpectrumProps) {
  const normalPct = Math.round((distribution.normal / total) * 100)
  const rateColorClass = resolveRateColorClass(distribution)

  return (
    <div className={cn('flex items-center', compact ? 'gap-2.5' : 'gap-4')}>
      <div className="flex shrink-0 items-baseline gap-1.5">
        <span className={cn('font-semibold leading-none tracking-tight tabular-nums', compact ? 'text-xl' : 'text-2xl', rateColorClass)}>
          {normalPct}%
        </span>
        <span className="text-[11px] font-medium text-muted-foreground">健康率</span>
      </div>
      <div
        role="group"
        aria-label="全网健康分布条"
        className={cn('flex flex-1 items-center gap-0.5 overflow-hidden rounded-full bg-surface-2 p-0.5', compact ? 'h-2' : 'h-2.5')}
      >
        {BUCKET_METAS.map((bucket) => {
          const count = distribution[bucket.key]
          if (count <= 0) return null
          const pct = (count / total) * 100
          return (
            <button
              key={bucket.key}
              type="button"
              aria-label={`${bucket.label} ${count} 台`}
              style={{ width: `${pct}%` }}
              onClick={() => onSelectBucket?.(bucket.statusFilter)}
              className={cn('h-full rounded-full transition-opacity hover:opacity-85 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring', bucket.barClass)}
              title={`${bucket.label}: ${count} 台 (${pct.toFixed(1)}%)`}
            />
          )
        })}
      </div>
    </div>
  )
}

function HealthTileMatrix({ distribution, total, compact, onSelectBucket }: HealthSpectrumProps) {
  return (
    <div className={cn('grid', compact ? 'grid-cols-5 gap-1.5' : 'grid-cols-2 gap-2 sm:grid-cols-5')}>
      {BUCKET_METAS.map((bucket) => {
        const count = distribution[bucket.key]
        const isActive = count > 0
        return (
          <button
            key={bucket.key}
            type="button"
            onClick={() => onSelectBucket?.(bucket.statusFilter)}
            className={cn(
              'flex flex-col justify-between rounded-lg border text-left transition-colors focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring',
              compact ? 'gap-1 px-2 py-1.5' : 'gap-1.5 px-2.5 py-2',
              isActive ? bucket.tileActiveClass : 'border-border/60 bg-surface-2/40 text-muted-foreground/80 hover:border-border hover:bg-surface-2/70'
            )}
          >
            <span className="inline-flex items-center gap-1.5 truncate text-[11px] font-medium">
              <span className={cn('h-1.5 w-1.5 shrink-0 rounded-full', isActive ? bucket.barClass : 'bg-muted-foreground/40')} aria-hidden="true" />
              <span className="truncate">{bucket.label}</span>
            </span>
            <div className="flex items-baseline justify-between gap-1 tabular-nums">
              <span className={cn('font-semibold leading-none', compact ? 'text-sm' : 'text-base', isActive ? 'text-foreground' : 'text-muted-foreground/80')}>
                {count}
              </span>
              <span className="text-[11px] opacity-80">{formatBucketPct(count, total)}</span>
            </div>
          </button>
        )
      })}
    </div>
  )
}

export function HealthDistributionBar({
  distribution,
  onSelectBucket,
  activeAlertCount,
  canReadAlerts = false,
  compact = false,
  className,
}: HealthDistributionBarProps) {
  if (!distribution) return null

  const total =
    distribution.normal +
    distribution.elevated +
    distribution.overloaded +
    distribution.offline +
    distribution.maintenance

  if (total <= 0) return null
  const hasAlert = typeof activeAlertCount === 'number' && activeAlertCount > 0

  return (
    <Card className={cn('flex h-full w-full flex-col justify-between', className)}>
      <CardHeader className={cn(compact ? 'px-3 pt-3 pb-1.5' : 'pb-2')}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <CardTitle className="flex items-center gap-2 text-sm font-semibold">
              <Activity className="h-4 w-4 text-primary" />
              <span>全网健康与负载分布</span>
            </CardTitle>
            <span className="rounded-full border border-border bg-surface-2 px-2 py-0.5 text-[11px] font-medium text-muted-foreground tabular-nums">
              纳管 {total} 台
            </span>
          </div>
          {canReadAlerts && typeof activeAlertCount === 'number' && (
            <span
              className={cn(
                'inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium tabular-nums',
                hasAlert ? 'border-danger/25 bg-danger-soft text-danger-soft-foreground' : 'border-success/25 bg-success-soft text-success-soft-foreground'
              )}
            >
              <span className={cn('h-1.5 w-1.5 rounded-full', hasAlert ? 'bg-danger' : 'bg-success')} aria-hidden="true" />
              <span>活跃告警 {activeAlertCount}</span>
            </span>
          )}
        </div>
      </CardHeader>

      <CardContent className={cn('flex flex-1 flex-col justify-between', compact ? 'gap-2 px-3 pb-3' : 'gap-3')}>
        <HealthSpectrumRow distribution={distribution} total={total} compact={compact} onSelectBucket={onSelectBucket} />
        <HealthTileMatrix distribution={distribution} total={total} compact={compact} onSelectBucket={onSelectBucket} />
      </CardContent>
    </Card>
  )
}
