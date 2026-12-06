'use client'

import { FolderTree } from 'lucide-react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/atoms'
import { cn } from '@/utils/cn'
import type { GroupSummaryItem } from '../../types/zabbix-monitoring.types'

interface GroupHealthStripProps {
  groups?: GroupSummaryItem[]
  activeGroupId: number | null
  onSelectGroup: (groupId: number | null) => void
  compact?: boolean
  className?: string
}

function resolveGroupStatus(group: GroupSummaryItem) {
  if (group.offline_devices > 0) {
    return { dotClass: 'bg-danger', badgeClass: 'border-danger/25 bg-danger-soft text-danger-soft-foreground', label: `离线 ${group.offline_devices}` }
  }
  if (group.warning_devices > 0) {
    return { dotClass: 'bg-warning', badgeClass: 'border-warning/25 bg-warning-soft text-warning-soft-foreground', label: `告警 ${group.warning_devices}` }
  }
  return { dotClass: 'bg-success', badgeClass: 'border-success/25 bg-success-soft text-success-soft-foreground', label: '运行平稳' }
}

function MetricMiniBar({ label, value }: { label: string; value: number }) {
  const safeValue = Number.isFinite(value) ? value : 0
  const widthPct = Math.min(100, Math.max(0, safeValue))
  const barClass = safeValue >= 85 ? 'bg-danger' : safeValue >= 70 ? 'bg-warning' : 'bg-primary'
  return (
    <div className="space-y-1">
      <div className="flex items-center justify-between gap-1 text-[11px] tabular-nums">
        <span className="text-muted-foreground">{label}</span>
        <span className="font-medium text-foreground">{safeValue.toFixed(1)}%</span>
      </div>
      <div className="h-1.5 w-full overflow-hidden rounded-full bg-surface-2">
        <div className={cn('h-full rounded-full transition-all', barClass)} style={{ width: `${widthPct}%` }} />
      </div>
    </div>
  )
}

function GroupCardButton({
  group,
  isSelected,
  single,
  onSelect,
}: {
  group: GroupSummaryItem
  isSelected: boolean
  single: boolean
  onSelect: () => void
}) {
  const status = resolveGroupStatus(group)
  return (
    <button
      type="button"
      disabled={group.group_id <= 0}
      onClick={onSelect}
      className={cn(
        'flex flex-col justify-between rounded-lg border text-left transition-colors focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-default disabled:opacity-80',
        single ? 'h-full w-full gap-3 p-3' : 'gap-2 px-3 py-2',
        isSelected ? 'border-primary bg-surface-3/60' : 'border-border bg-surface-2/40 hover:bg-surface-2/80'
      )}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <span className={cn('h-2 w-2 shrink-0 rounded-full', status.dotClass)} aria-hidden="true" />
          <span className={cn('truncate text-foreground', single ? 'text-sm font-semibold' : 'text-sm font-medium')}>
            {group.group_name}
          </span>
          {single && (
            <span className={cn('shrink-0 rounded-full border px-2 py-0.5 text-[11px] font-medium', status.badgeClass)}>
              {status.label}
            </span>
          )}
        </div>
        {single && (
          <span className="shrink-0 text-xs font-medium text-muted-foreground tabular-nums">
            在线 {group.online_devices}/{group.total_devices}
          </span>
        )}
      </div>

      {!single && (
        <div className="flex items-center justify-between text-xs text-muted-foreground tabular-nums">
          <span>在线 {group.online_devices}/{group.total_devices}</span>
          <span>{status.label}</span>
        </div>
      )}

      <div className={cn('grid grid-cols-2', single ? 'gap-3' : 'gap-2')}>
        <MetricMiniBar label={single ? '峰值 CPU' : 'CPU'} value={group.max_cpu} />
        <MetricMiniBar label="内存" value={group.max_memory} />
      </div>
    </button>
  )
}

function CompactGroupStrip({
  groups,
  activeGroupId,
  onSelectGroup,
  className,
}: Required<Pick<GroupHealthStripProps, 'groups' | 'activeGroupId' | 'onSelectGroup'>> & { className?: string }) {
  return (
    <section aria-label="设备分组健康速览" className={cn('space-y-1.5', className)}>
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
          <FolderTree className="h-3.5 w-3.5 text-primary" />
          <span>分组速览</span>
        </div>
        {activeGroupId !== null && (
          <button type="button" onClick={() => onSelectGroup(null)} className="text-[11px] font-medium text-primary hover:underline">
            重置为全部分组
          </button>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-1.5">
        {groups.map((group) => {
          const isSelected = activeGroupId === group.group_id && group.group_id > 0
          const status = resolveGroupStatus(group)
          return (
            <button
              key={`${group.group_id}-${group.group_name}`}
              type="button"
              disabled={group.group_id <= 0}
              onClick={() => group.group_id > 0 && onSelectGroup(isSelected ? null : group.group_id)}
              className={cn(
                'inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs transition-colors disabled:cursor-default disabled:opacity-80',
                isSelected ? 'border-primary bg-surface-3 font-medium text-foreground' : 'border-border bg-card text-foreground hover:bg-surface-2'
              )}
            >
              <span className={cn('h-1.5 w-1.5 shrink-0 rounded-full', status.dotClass)} aria-hidden="true" />
              <span className="max-w-28 truncate">{group.group_name}</span>
              <span className="text-[11px] text-muted-foreground tabular-nums">
                {group.online_devices}/{group.total_devices}
              </span>
            </button>
          )
        })}
      </div>
    </section>
  )
}

export function GroupHealthStrip({
  groups = [],
  activeGroupId,
  onSelectGroup,
  compact = false,
  className,
}: GroupHealthStripProps) {
  if (groups.length === 0) return null
  if (compact) {
    return <CompactGroupStrip groups={groups} activeGroupId={activeGroupId} onSelectGroup={onSelectGroup} className={className} />
  }

  const isSingle = groups.length === 1
  return (
    <Card aria-label="设备分组健康速览" className={cn('flex h-full w-full flex-col', className)}>
      <CardHeader className="pb-2">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <CardTitle className="flex items-center gap-2 text-sm font-semibold">
              <FolderTree className="h-4 w-4 text-primary" />
              <span>分组健康速览</span>
            </CardTitle>
            <span className="rounded-full border border-border bg-surface-2 px-2 py-0.5 text-[11px] font-medium text-muted-foreground tabular-nums">
              {groups.length} 组
            </span>
          </div>
          {activeGroupId !== null && (
            <button type="button" onClick={() => onSelectGroup(null)} className="text-xs font-medium text-primary hover:underline">
              重置为全部分组
            </button>
          )}
        </div>
      </CardHeader>
      <CardContent className="flex-1">
        <div className={cn(isSingle ? 'h-full' : 'grid max-h-44 grid-cols-1 gap-2 overflow-y-auto pr-0.5 sm:grid-cols-2')}>
          {groups.map((group) => {
            const isSelected = activeGroupId === group.group_id && group.group_id > 0
            return (
              <GroupCardButton
                key={`${group.group_id}-${group.group_name}`}
                group={group}
                isSelected={isSelected}
                single={isSingle}
                onSelect={() => group.group_id > 0 && onSelectGroup(isSelected ? null : group.group_id)}
              />
            )
          })}
        </div>
      </CardContent>
    </Card>
  )
}
