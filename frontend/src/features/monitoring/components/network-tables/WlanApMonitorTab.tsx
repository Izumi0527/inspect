'use client'

import { Fragment, useEffect, useMemo, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Download,
  ExternalLink,
  Info,
  RefreshCw,
  Search,
} from 'lucide-react'
import { Pagination } from '@/components/atoms/pagination'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { formatDateTimeYMDHMS } from '@/utils/formatters'
import {
  WLAN_APS_QUERY_KEY,
  WLAN_CONTROLLERS_QUERY_KEY,
  getDeviceWlanAPs,
  listWlanControllers,
} from '../../api/monitoring-network-tables.api'
import {
  buildSafeCsv,
  downloadCsvFile,
  formatSecondsDuration,
  getApStatusBadgeClass,
  normalizeMacSearch,
} from './networkTableHelpers'
import { WlanApRadioPanel } from './WlanApRadioPanel'

export interface WlanApMonitorTabProps {
  activeGroupId: number | null
  onSelectHost: (deviceId: number) => void
}

const DEFAULT_PAGE_SIZE = 20

export function WlanApMonitorTab({ activeGroupId, onSelectHost }: WlanApMonitorTabProps) {
  const queryClient = useQueryClient()
  const [includeAllDevices, setIncludeAllDevices] = useState(false)
  const [selectedControllerId, setSelectedControllerId] = useState<number | null>(null)
  const [search, setSearch] = useState('')
  const [statusFilter, setStatusFilter] = useState<string>('all')
  const [groupFilter, setGroupFilter] = useState<string>('all')
  const [expandedAPMacs, setExpandedAPMacs] = useState<Record<string, boolean>>({})
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE)
  const [isRefreshing, setIsRefreshing] = useState(false)
  const [refreshError, setRefreshError] = useState<string | null>(null)

  const controllersQuery = useQuery({
    queryKey: [WLAN_CONTROLLERS_QUERY_KEY, activeGroupId, includeAllDevices],
    queryFn: () =>
      listWlanControllers({
        groupId: activeGroupId,
        includeAll: includeAllDevices,
      }),
    staleTime: 30_000,
  })

  const controllerList = useMemo(() => controllersQuery.data ?? [], [controllersQuery.data])

  useEffect(() => {
    if (controllerList.length === 0) {
      setSelectedControllerId(null)
      return
    }
    if (
      selectedControllerId === null ||
      !controllerList.some((c) => c.id === selectedControllerId)
    ) {
      setSelectedControllerId(controllerList[0].id)
    }
  }, [controllerList, selectedControllerId])

  const apsQuery = useQuery({
    queryKey: [WLAN_APS_QUERY_KEY, selectedControllerId],
    queryFn: () => getDeviceWlanAPs(selectedControllerId!, false),
    enabled: selectedControllerId !== null,
    staleTime: 60_000,
    retry: 0,
  })

  const payload = apsQuery.data

  useEffect(() => {
    setPage(1)
  }, [selectedControllerId, search, statusFilter, groupFilter, pageSize])

  const handleForceRefresh = async () => {
    if (selectedControllerId === null || isRefreshing) return
    setIsRefreshing(true)
    setRefreshError(null)
    try {
      const fresh = await getDeviceWlanAPs(selectedControllerId, true)
      queryClient.setQueryData([WLAN_APS_QUERY_KEY, selectedControllerId], fresh)
    } catch (err) {
      setRefreshError(err instanceof Error ? err.message : '强制刷新失败，请稍后重试')
    } finally {
      setIsRefreshing(false)
    }
  }

  const filteredAPs = useMemo(() => {
    const list = payload?.aps ?? []
    const rawSearch = search.trim().toLowerCase()
    const macNeedle = normalizeMacSearch(search)
    return list.filter((ap) => {
      if (statusFilter !== 'all' && ap.status_category !== statusFilter) {
        return false
      }
      if (groupFilter !== 'all' && ap.ap_group !== groupFilter) {
        return false
      }
      if (!rawSearch) return true
      const textHit =
        ap.name.toLowerCase().includes(rawSearch) ||
        (ap.ip_address ?? '').toLowerCase().includes(rawSearch) ||
        (ap.model ?? '').toLowerCase().includes(rawSearch) ||
        (ap.serial_number ?? '').toLowerCase().includes(rawSearch) ||
        (ap.ap_group ?? '').toLowerCase().includes(rawSearch)
      const macHit = macNeedle !== '' && normalizeMacSearch(ap.mac_address).includes(macNeedle)
      return textHit || macHit
    })
  }, [payload?.aps, search, statusFilter, groupFilter])

  const totalPages = Math.max(1, Math.ceil(filteredAPs.length / pageSize))
  const safePage = Math.min(page, totalPages)
  const pageStart = (safePage - 1) * pageSize
  const pagedAPs = filteredAPs.slice(pageStart, pageStart + pageSize)

  const toggleExpand = (mac: string) => {
    setExpandedAPMacs((prev) => ({ ...prev, [mac]: !prev[mac] }))
  }

  const handleExportCsv = () => {
    if (!payload) return
    const ctrlSlug = payload.controller.name.replace(/[^\w\u4e00-\u9fa5-]+/g, '_')
    const csv = buildSafeCsv(
      [
        'AP 名称',
        'AP ID',
        'AP IP',
        'AP MAC',
        '型号',
        '序列号',
        'AP 分组',
        '运行状态',
        '在线终端数',
        'CPU 使用率',
        '内存使用率',
        '温度',
        '上线时长',
        '射频数量',
      ],
      filteredAPs.map((ap) => [
        ap.name,
        ap.ap_id ?? '—',
        ap.ip_address || '—',
        ap.mac_address,
        ap.model || '—',
        ap.serial_number || '—',
        ap.ap_group || '—',
        ap.run_state_label,
        ap.online_users,
        ap.cpu_usage !== undefined ? `${ap.cpu_usage}%` : '—',
        ap.memory_usage !== undefined ? `${ap.memory_usage}%` : '—',
        ap.temperature !== undefined ? `${ap.temperature}℃` : '—',
        formatSecondsDuration(ap.online_time_sec),
        ap.radios.length,
      ])
    )
    downloadCsvFile(`${ctrlSlug}-wlan-aps.csv`, csv)
  }

  const onlineRate =
    payload && payload.summary.total_aps > 0
      ? Math.round((payload.summary.online_aps / payload.summary.total_aps) * 100)
      : null

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border bg-card p-3">
        <div className="flex flex-wrap items-center gap-2">
          <Select
            value={selectedControllerId !== null ? String(selectedControllerId) : 'none'}
            onValueChange={(val) => {
              if (val !== 'none') {
                setSelectedControllerId(Number.parseInt(val, 10))
                setStatusFilter('all')
                setGroupFilter('all')
                setExpandedAPMacs({})
              }
            }}
            disabled={controllerList.length === 0}
          >
            <SelectTrigger aria-label="选择无线控制器" className="h-9 w-auto min-w-[220px] gap-2 text-sm">
              <SelectValue placeholder="请选择无线控制器" />
            </SelectTrigger>
            <SelectContent>
              {controllerList.length === 0 ? (
                <SelectItem value="none">暂无推荐无线控制器</SelectItem>
              ) : (
                controllerList.map((ctrl) => (
                  <SelectItem key={ctrl.id} value={String(ctrl.id)}>
                    {`${ctrl.name} (${ctrl.ip_address})`}
                  </SelectItem>
                ))
              )}
            </SelectContent>
          </Select>

          <label className="inline-flex cursor-pointer items-center gap-1.5 px-1 text-xs font-medium text-muted-foreground hover:text-foreground">
            <input
              type="checkbox"
              checked={includeAllDevices}
              onChange={(e) => setIncludeAllDevices(e.target.checked)}
              className="h-3.5 w-3.5 rounded border-input accent-primary"
            />
            <span>显示全部设备</span>
          </label>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="relative">
            <Search className="pointer-events-none absolute left-2.5 top-2.5 h-4 w-4 text-muted-foreground" />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="搜索 AP 名、IP、MAC 或型号..."
              aria-label="搜索无线 AP"
              className="h-9 w-52 rounded-lg border border-input bg-surface-2/50 pl-8 pr-2.5 text-sm text-foreground placeholder:text-muted-foreground focus:outline-none focus:ring-2 focus:ring-ring"
            />
          </div>

          <Select value={statusFilter} onValueChange={setStatusFilter}>
            <SelectTrigger aria-label="按 AP 状态筛选" className="h-9 w-auto gap-2 text-sm">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">全部状态</SelectItem>
              <SelectItem value="online">正常在线</SelectItem>
              <SelectItem value="fault">故障离线</SelectItem>
              <SelectItem value="standby">备机在线</SelectItem>
              <SelectItem value="transitioning">配置/升级中</SelectItem>
            </SelectContent>
          </Select>

          <Select value={groupFilter} onValueChange={setGroupFilter}>
            <SelectTrigger aria-label="按 AP 分组筛选" className="h-9 w-auto gap-2 text-sm">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">全部 AP 组</SelectItem>
              {(payload?.ap_groups ?? []).map((grp) => (
                <SelectItem key={grp} value={grp}>
                  {grp}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>

          <button
            type="button"
            onClick={() => void handleForceRefresh()}
            disabled={selectedControllerId === null || isRefreshing || apsQuery.isFetching}
            className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-xs font-medium text-foreground transition-colors hover:bg-accent disabled:cursor-not-allowed disabled:opacity-50"
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${isRefreshing || apsQuery.isFetching ? 'animate-spin' : ''}`}
            />
            立即刷新
          </button>

          <button
            type="button"
            onClick={handleExportCsv}
            disabled={!payload || filteredAPs.length === 0}
            className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-xs font-medium text-foreground transition-colors hover:bg-accent disabled:cursor-not-allowed disabled:opacity-50"
          >
            <Download className="h-3.5 w-3.5" />
            导出 CSV
          </button>
        </div>
      </div>

      {!includeAllDevices && controllerList.length === 0 && !controllersQuery.isLoading && (
        <div className="flex items-center gap-2 rounded-xl border border-info/30 bg-info-soft/50 px-3.5 py-2.5 text-xs text-info-soft-foreground">
          <Info className="h-4 w-4 shrink-0" />
          <span>
            暂未识别到独立无线控制器（AC）设备。若您使用支持随板 AC 的园区交换机管理 FIT AP，请勾选上方「显示全部设备」后选择对应交换机查询。
          </span>
        </div>
      )}

      {payload && (
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          <div className="rounded-xl border border-border bg-card px-3.5 py-2.5">
            <div className="text-xs text-muted-foreground">纳管 AP 总数 / 在线率</div>
            <div className="mt-1 flex items-baseline gap-2">
              <span className="text-xl font-semibold tabular-nums text-foreground">
                {payload.summary.total_aps}
              </span>
              <span className="text-xs text-muted-foreground tabular-nums">
                在线 {payload.summary.online_aps}
                {onlineRate !== null ? ` (${onlineRate}%)` : ''}
              </span>
            </div>
          </div>
          <div className="rounded-xl border border-border bg-card px-3.5 py-2.5">
            <div className="text-xs text-muted-foreground">异常 / 离线 AP</div>
            <div className="mt-1 flex items-baseline gap-2">
              <span
                className={`text-xl font-semibold tabular-nums ${
                  payload.summary.fault_aps > 0 ? 'text-danger' : 'text-foreground'
                }`}
              >
                {payload.summary.fault_aps}
              </span>
              <span className="text-xs text-muted-foreground tabular-nums">
                备机 {payload.summary.standby_aps} / 过渡 {payload.summary.other_aps}
              </span>
            </div>
          </div>
          <div className="rounded-xl border border-border bg-card px-3.5 py-2.5">
            <div className="text-xs text-muted-foreground">在线无线终端 / 射频</div>
            <div className="mt-1 flex items-baseline gap-2">
              <span className="text-xl font-semibold tabular-nums text-foreground">
                {payload.summary.total_clients}
              </span>
              <span className="text-xs text-muted-foreground tabular-nums">
                活跃射频 {payload.summary.active_radios}/{payload.summary.total_radios}
              </span>
            </div>
          </div>
          <div className="rounded-xl border border-border bg-card px-3.5 py-2.5">
            <div className="flex items-center justify-between text-xs text-muted-foreground">
              <span>控制器快照</span>
              <button
                type="button"
                onClick={() => onSelectHost(payload.controller.id)}
                className="inline-flex items-center gap-1 text-primary hover:underline"
              >
                控制器详情
                <ExternalLink className="h-3 w-3" />
              </button>
            </div>
            <div className="mt-1 flex items-center gap-2 text-xs text-foreground">
              <span className="tabular-nums">{formatDateTimeYMDHMS(payload.collected_at)}</span>
              <span className="rounded bg-surface-2 px-1.5 py-0.5 text-[11px] text-muted-foreground">
                {payload.cached ? '缓存命中' : `${payload.duration_ms}ms`}
              </span>
            </div>
          </div>
        </div>
      )}

      {(refreshError || payload?.error_message) && (
        <div
          role="alert"
          className="flex items-center gap-2 rounded-xl border border-danger/40 bg-danger-soft/60 px-3.5 py-2.5 text-xs text-danger-soft-foreground"
        >
          <AlertTriangle className="h-4 w-4 shrink-0" />
          <span>{refreshError || payload?.error_message}</span>
        </div>
      )}

      {payload?.truncated && (
        <div className="flex items-center gap-2 rounded-xl border border-warning/40 bg-warning-soft/60 px-3.5 py-2 text-xs text-warning-soft-foreground">
          <AlertTriangle className="h-4 w-4 shrink-0" />
          <span>控制器上报的 AP 或射频表项超过 10,000 条安全上限，已自动截断展示。</span>
        </div>
      )}

      <div className="overflow-hidden rounded-xl border border-border bg-card">
        {controllerList.length === 0 && !controllersQuery.isLoading ? (
          <div className="px-4 py-12 text-center text-sm text-muted-foreground">
            请先选择一台无线控制器（或勾选「显示全部设备」选择随板 AC 交换机）
          </div>
        ) : apsQuery.isLoading && !payload ? (
          <div className="px-4 py-12 text-center text-sm text-muted-foreground">
            正在通过 SNMP 实时采集无线控制器 AP 与射频状态...
          </div>
        ) : apsQuery.isError ? (
          <div className="px-4 py-12 text-center text-sm text-danger">
            {apsQuery.error?.message || '无线 AP 监控数据查询失败'}
          </div>
        ) : (
          <>
            <div className="overflow-x-auto">
              <table className="w-full border-collapse text-left text-xs">
                <thead>
                  <tr className="h-8 border-b border-border bg-surface-2 text-muted-foreground">
                    <th className="w-9 px-2.5 font-medium">射频</th>
                    <th className="px-2.5 font-medium">AP 名称 / ID</th>
                    <th className="px-2.5 font-medium">状态</th>
                    <th className="px-2.5 font-medium">IP / MAC 地址</th>
                    <th className="px-2.5 font-medium">型号 / 分组</th>
                    <th className="px-2.5 text-right font-medium">在线终端</th>
                    <th className="px-2.5 text-right font-medium">CPU / 内存</th>
                    <th className="px-2.5 text-right font-medium">温度</th>
                    <th className="px-2.5 text-right font-medium">上线时长</th>
                  </tr>
                </thead>
                <tbody>
                  {pagedAPs.length === 0 ? (
                    <tr>
                      <td colSpan={9} className="px-4 py-10 text-center text-sm text-muted-foreground">
                        {payload && !payload.error_message && payload.summary.total_aps === 0
                          ? '该设备未上报 HUAWEI-WLAN-AP-MIB 纳管 AP 数据'
                          : '暂无匹配的无线 AP 记录'}
                      </td>
                    </tr>
                  ) : (
                    pagedAPs.map((ap) => {
                      const expanded = Boolean(expandedAPMacs[ap.mac_address])
                      return (
                        <Fragment key={ap.mac_address}>
                          <tr className="h-10 border-b border-border/60 transition-colors hover:bg-accent/50">
                            <td className="px-2.5">
                              <button
                                type="button"
                                aria-expanded={expanded}
                                aria-label={`展开 ${ap.name} 射频详情`}
                                onClick={() => toggleExpand(ap.mac_address)}
                                className="inline-flex h-6 w-6 items-center justify-center rounded border border-border bg-surface-2 text-muted-foreground hover:text-foreground"
                              >
                                {expanded ? (
                                  <ChevronDown className="h-3.5 w-3.5" />
                                ) : (
                                  <ChevronRight className="h-3.5 w-3.5" />
                                )}
                              </button>
                            </td>
                            <td className="px-2.5">
                              <div className="font-medium text-foreground">{ap.name}</div>
                              <div className="text-[11px] text-muted-foreground tabular-nums">
                                {ap.ap_id !== undefined ? `AP ID: ${ap.ap_id}` : '—'}
                              </div>
                            </td>
                            <td className="px-2.5 whitespace-nowrap">
                              <span
                                className={`inline-flex rounded px-1.5 py-0.5 text-[11px] font-medium ${getApStatusBadgeClass(ap.status_category)}`}
                              >
                                {ap.run_state_label}
                              </span>
                            </td>
                            <td className="px-2.5">
                              <div className="font-mono tabular-nums text-foreground">
                                {ap.ip_address || '—'}
                              </div>
                              <div className="font-mono text-[11px] tabular-nums text-muted-foreground">
                                {ap.mac_address}
                              </div>
                            </td>
                            <td className="px-2.5">
                              <div className="text-foreground">{ap.model || '—'}</div>
                              <div className="text-[11px] text-muted-foreground">
                                {ap.ap_group || '—'}
                              </div>
                            </td>
                            <td className="px-2.5 text-right font-semibold tabular-nums text-foreground">
                              {ap.online_users}
                            </td>
                            <td className="px-2.5 text-right tabular-nums text-muted-foreground">
                              {ap.cpu_usage !== undefined ? `${ap.cpu_usage}%` : '—'} /{' '}
                              {ap.memory_usage !== undefined ? `${ap.memory_usage}%` : '—'}
                            </td>
                            <td className="px-2.5 text-right tabular-nums text-muted-foreground">
                              {ap.temperature !== undefined ? `${ap.temperature}℃` : '—'}
                            </td>
                            <td className="px-2.5 text-right tabular-nums text-muted-foreground">
                              {formatSecondsDuration(ap.online_time_sec)}
                            </td>
                          </tr>
                          {expanded && (
                            <tr className="border-b border-border/60">
                              <td colSpan={9} className="p-0">
                                <WlanApRadioPanel ap={ap} />
                              </td>
                            </tr>
                          )}
                        </Fragment>
                      )
                    })
                  )}
                </tbody>
              </table>
            </div>

            <Pagination
              currentPage={safePage}
              totalPages={totalPages}
              totalItems={filteredAPs.length}
              pageSize={pageSize}
              onPageChange={setPage}
              onPageSizeChange={setPageSize}
              className="border-t border-border"
            />
          </>
        )}
      </div>
    </div>
  )
}
