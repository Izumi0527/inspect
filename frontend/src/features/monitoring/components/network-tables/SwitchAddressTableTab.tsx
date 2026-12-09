'use client'

import { useEffect, useMemo, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, Download, ExternalLink, RefreshCw, Search } from 'lucide-react'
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
  SWITCH_TABLE_DEVICES_QUERY_KEY,
  SWITCH_TABLES_QUERY_KEY,
  getDeviceSwitchTables,
  listSwitchTableDevices,
} from '../../api/monitoring-network-tables.api'
import {
  buildSafeCsv,
  downloadCsvFile,
  getArpEntryTypeLabel,
  getMacStatusLabel,
  normalizeMacSearch,
} from './networkTableHelpers'

export interface SwitchAddressTableTabProps {
  activeGroupId: number | null
  onSelectHost: (deviceId: number) => void
}

type TableViewMode = 'arp' | 'mac'

const DEFAULT_PAGE_SIZE = 20

export function SwitchAddressTableTab({
  activeGroupId,
  onSelectHost,
}: SwitchAddressTableTabProps) {
  const queryClient = useQueryClient()
  const [includeAllDevices, setIncludeAllDevices] = useState(false)
  const [selectedDeviceId, setSelectedDeviceId] = useState<number | null>(null)
  const [viewMode, setViewMode] = useState<TableViewMode>('arp')
  const [search, setSearch] = useState('')
  const [vlanFilter, setVlanFilter] = useState<string>('all')
  const [typeFilter, setTypeFilter] = useState<string>('all')
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE)
  const [isRefreshing, setIsRefreshing] = useState(false)
  const [refreshError, setRefreshError] = useState<string | null>(null)

  const devicesQuery = useQuery({
    queryKey: [SWITCH_TABLE_DEVICES_QUERY_KEY, activeGroupId, includeAllDevices],
    queryFn: () =>
      listSwitchTableDevices({
        groupId: activeGroupId,
        includeAll: includeAllDevices,
      }),
    staleTime: 30_000,
  })

  const deviceList = useMemo(() => devicesQuery.data ?? [], [devicesQuery.data])

  useEffect(() => {
    if (deviceList.length === 0) {
      setSelectedDeviceId(null)
      return
    }
    if (selectedDeviceId === null || !deviceList.some((d) => d.id === selectedDeviceId)) {
      setSelectedDeviceId(deviceList[0].id)
    }
  }, [deviceList, selectedDeviceId])

  const tablesQuery = useQuery({
    queryKey: [SWITCH_TABLES_QUERY_KEY, selectedDeviceId],
    queryFn: () => getDeviceSwitchTables(selectedDeviceId!, false),
    enabled: selectedDeviceId !== null,
    staleTime: 60_000,
    retry: 0,
  })

  const payload = tablesQuery.data

  useEffect(() => {
    setPage(1)
  }, [selectedDeviceId, viewMode, search, vlanFilter, typeFilter, pageSize])

  const handleForceRefresh = async () => {
    if (selectedDeviceId === null || isRefreshing) return
    setIsRefreshing(true)
    setRefreshError(null)
    try {
      const fresh = await getDeviceSwitchTables(selectedDeviceId, true)
      queryClient.setQueryData([SWITCH_TABLES_QUERY_KEY, selectedDeviceId], fresh)
    } catch (err) {
      setRefreshError(err instanceof Error ? err.message : '强制刷新失败，请稍后重试')
    } finally {
      setIsRefreshing(false)
    }
  }

  const filteredARP = useMemo(() => {
    const list = payload?.arp_entries ?? []
    const rawSearch = search.trim().toLowerCase()
    const macNeedle = normalizeMacSearch(search)
    return list.filter((item) => {
      if (vlanFilter !== 'all' && String(item.vlan_id) !== vlanFilter) {
        return false
      }
      if (typeFilter !== 'all' && item.entry_type !== typeFilter) {
        return false
      }
      if (!rawSearch) return true
      const textHit =
        item.ip_address.toLowerCase().includes(rawSearch) ||
        item.interface_name.toLowerCase().includes(rawSearch) ||
        (item.physical_port ?? '').toLowerCase().includes(rawSearch)
      const macHit = macNeedle !== '' && normalizeMacSearch(item.mac_address).includes(macNeedle)
      return textHit || macHit
    })
  }, [payload?.arp_entries, search, vlanFilter, typeFilter])

  const filteredMAC = useMemo(() => {
    const list = payload?.mac_entries ?? []
    const rawSearch = search.trim().toLowerCase()
    const macNeedle = normalizeMacSearch(search)
    return list.filter((item) => {
      if (vlanFilter !== 'all' && String(item.vlan_id) !== vlanFilter) {
        return false
      }
      if (typeFilter !== 'all' && item.status !== typeFilter) {
        return false
      }
      if (!rawSearch) return true
      const textHit =
        item.port_name.toLowerCase().includes(rawSearch) ||
        (item.ip_addresses ?? []).some((ip) => ip.toLowerCase().includes(rawSearch))
      const macHit = macNeedle !== '' && normalizeMacSearch(item.mac_address).includes(macNeedle)
      return textHit || macHit
    })
  }, [payload?.mac_entries, search, vlanFilter, typeFilter])

  const activeRowsCount = viewMode === 'arp' ? filteredARP.length : filteredMAC.length
  const totalPages = Math.max(1, Math.ceil(activeRowsCount / pageSize))
  const safePage = Math.min(page, totalPages)
  const pageStart = (safePage - 1) * pageSize

  const pagedARP = filteredARP.slice(pageStart, pageStart + pageSize)
  const pagedMAC = filteredMAC.slice(pageStart, pageStart + pageSize)

  const handleExportCsv = () => {
    if (!payload) return
    const deviceSlug = payload.device.name.replace(/[^\w\u4e00-\u9fa5-]+/g, '_')
    if (viewMode === 'arp') {
      const csv = buildSafeCsv(
        ['IP 地址', 'MAC 地址', '所属接口', 'VLAN', '物理接入端口', '表项类型', '可达状态'],
        filteredARP.map((item) => [
          item.ip_address,
          item.mac_address,
          item.interface_name,
          item.vlan_id > 0 ? item.vlan_id : '—',
          item.physical_port || '—',
          getArpEntryTypeLabel(item.entry_type),
          item.state || '—',
        ])
      )
      downloadCsvFile(`${deviceSlug}-arp-table.csv`, csv)
      return
    }
    const csv = buildSafeCsv(
      ['VLAN', 'MAC 地址', '出接口', '关联 IP 地址', '学习状态'],
      filteredMAC.map((item) => [
        item.vlan_id > 0 ? item.vlan_id : '—',
        item.mac_address,
        item.port_name,
        item.ip_addresses?.join('; ') || '—',
        getMacStatusLabel(item.status),
      ])
    )
    downloadCsvFile(`${deviceSlug}-mac-table.csv`, csv)
  }

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border bg-card p-3">
        <div className="flex flex-wrap items-center gap-2">
          <Select
            value={selectedDeviceId !== null ? String(selectedDeviceId) : 'none'}
            onValueChange={(val) => {
              if (val !== 'none') {
                setSelectedDeviceId(Number.parseInt(val, 10))
                setVlanFilter('all')
                setTypeFilter('all')
              }
            }}
            disabled={deviceList.length === 0}
          >
            <SelectTrigger aria-label="选择交换机" className="h-9 w-auto min-w-[220px] gap-2 text-sm">
              <SelectValue placeholder="请选择交换机" />
            </SelectTrigger>
            <SelectContent>
              {deviceList.length === 0 ? (
                <SelectItem value="none">暂无可选交换机</SelectItem>
              ) : (
                deviceList.map((dev) => (
                  <SelectItem key={dev.id} value={String(dev.id)}>
                    {`${dev.name} (${dev.ip_address})`}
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

          <div
            className="inline-flex items-center rounded-lg border border-border bg-surface-2 p-0.5"
            role="group"
            aria-label="地址表视图切换"
          >
            <button
              type="button"
              aria-pressed={viewMode === 'arp'}
              onClick={() => {
                setViewMode('arp')
                setTypeFilter('all')
              }}
              className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                viewMode === 'arp'
                  ? 'bg-card text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              ARP 邻居表
            </button>
            <button
              type="button"
              aria-pressed={viewMode === 'mac'}
              onClick={() => {
                setViewMode('mac')
                setTypeFilter('all')
              }}
              className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                viewMode === 'mac'
                  ? 'bg-card text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              MAC 转发表
            </button>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="relative">
            <Search className="pointer-events-none absolute left-2.5 top-2.5 h-4 w-4 text-muted-foreground" />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="搜索 IP、MAC 或端口..."
              aria-label="搜索 ARP 或 MAC 表项"
              className="h-9 w-52 rounded-lg border border-input bg-surface-2/50 pl-8 pr-2.5 text-sm text-foreground placeholder:text-muted-foreground focus:outline-none focus:ring-2 focus:ring-ring"
            />
          </div>

          <Select value={vlanFilter} onValueChange={setVlanFilter}>
            <SelectTrigger aria-label="按 VLAN 筛选" className="h-9 w-auto gap-2 text-sm">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">全部 VLAN</SelectItem>
              {(payload?.vlans ?? []).map((vlan) => (
                <SelectItem key={vlan} value={String(vlan)}>
                  {`VLAN ${vlan}`}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>

          <Select value={typeFilter} onValueChange={setTypeFilter}>
            <SelectTrigger aria-label="按表项类型筛选" className="h-9 w-auto gap-2 text-sm">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">全部类型</SelectItem>
              {viewMode === 'arp' ? (
                <>
                  <SelectItem value="dynamic">动态</SelectItem>
                  <SelectItem value="static">静态</SelectItem>
                  <SelectItem value="local">本机</SelectItem>
                </>
              ) : (
                <>
                  <SelectItem value="learned">动态学习</SelectItem>
                  <SelectItem value="mgmt">静态/管理</SelectItem>
                  <SelectItem value="self">本机 MAC</SelectItem>
                </>
              )}
            </SelectContent>
          </Select>

          <button
            type="button"
            onClick={() => void handleForceRefresh()}
            disabled={selectedDeviceId === null || isRefreshing || tablesQuery.isFetching}
            className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-xs font-medium text-foreground transition-colors hover:bg-accent disabled:cursor-not-allowed disabled:opacity-50"
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${isRefreshing || tablesQuery.isFetching ? 'animate-spin' : ''}`}
            />
            立即刷新
          </button>

          <button
            type="button"
            onClick={handleExportCsv}
            disabled={!payload || activeRowsCount === 0}
            className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-border bg-card px-3 text-xs font-medium text-foreground transition-colors hover:bg-accent disabled:cursor-not-allowed disabled:opacity-50"
          >
            <Download className="h-3.5 w-3.5" />
            导出 CSV
          </button>
        </div>
      </div>

      {payload && (
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          <div className="rounded-xl border border-border bg-card px-3.5 py-2.5">
            <div className="text-xs text-muted-foreground">ARP 邻居总数</div>
            <div className="mt-1 flex items-baseline gap-2">
              <span className="text-xl font-semibold tabular-nums text-foreground">
                {payload.summary.arp_total}
              </span>
              <span className="text-xs text-muted-foreground tabular-nums">
                动态 {payload.summary.arp_dynamic} / 静态 {payload.summary.arp_static}
              </span>
            </div>
          </div>
          <div className="rounded-xl border border-border bg-card px-3.5 py-2.5">
            <div className="text-xs text-muted-foreground">MAC 地址总数</div>
            <div className="mt-1 flex items-baseline gap-2">
              <span className="text-xl font-semibold tabular-nums text-foreground">
                {payload.summary.mac_total}
              </span>
              <span className="text-xs text-muted-foreground tabular-nums">
                动态 {payload.summary.mac_learned} / 静态 {payload.summary.mac_static}
              </span>
            </div>
          </div>
          <div className="rounded-xl border border-border bg-card px-3.5 py-2.5">
            <div className="text-xs text-muted-foreground">IP-MAC-端口关联数</div>
            <div className="mt-1 flex items-baseline gap-2">
              <span className="text-xl font-semibold tabular-nums text-foreground">
                {payload.summary.matched_count}
              </span>
              <span className="text-xs text-muted-foreground tabular-nums">
                VLAN {payload.summary.vlan_count} 个
              </span>
            </div>
          </div>
          <div className="rounded-xl border border-border bg-card px-3.5 py-2.5">
            <div className="flex items-center justify-between text-xs text-muted-foreground">
              <span>采集快照</span>
              <button
                type="button"
                onClick={() => onSelectHost(payload.device.id)}
                className="inline-flex items-center gap-1 text-primary hover:underline"
              >
                设备详情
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
          <span>单表记录数超过 10,000 条安全上限，已自动截断展示。</span>
        </div>
      )}

      <div className="overflow-hidden rounded-xl border border-border bg-card">
        {deviceList.length === 0 && !devicesQuery.isLoading ? (
          <div className="px-4 py-12 text-center text-sm text-muted-foreground">
            当前分组暂无可识别的交换机设备，可勾选「显示全部设备」查看其他在线设备。
          </div>
        ) : tablesQuery.isLoading && !payload ? (
          <div className="px-4 py-12 text-center text-sm text-muted-foreground">
            正在通过 SNMP 实时采集交换机 ARP/MAC 地址表...
          </div>
        ) : tablesQuery.isError ? (
          <div className="px-4 py-12 text-center text-sm text-danger">
            {tablesQuery.error?.message || '交换机地址表查询失败'}
          </div>
        ) : (
          <>
            <div className="overflow-x-auto">
              {viewMode === 'arp' ? (
                <table className="w-full border-collapse text-left text-xs">
                  <thead>
                    <tr className="h-8 border-b border-border bg-surface-2 text-muted-foreground">
                      <th className="px-3 font-medium">IP 地址</th>
                      <th className="px-3 font-medium">MAC 地址</th>
                      <th className="px-3 font-medium">三层接口</th>
                      <th className="px-3 font-medium">VLAN</th>
                      <th className="px-3 font-medium">关联物理端口</th>
                      <th className="px-3 font-medium">类型</th>
                    </tr>
                  </thead>
                  <tbody>
                    {pagedARP.length === 0 ? (
                      <tr>
                        <td colSpan={6} className="px-4 py-10 text-center text-sm text-muted-foreground">
                          暂无匹配的 ARP 邻居表项
                        </td>
                      </tr>
                    ) : (
                      pagedARP.map((entry, idx) => (
                        <tr
                          key={`${entry.ip_address}-${entry.mac_address}-${idx}`}
                          className="h-9 border-b border-border/60 transition-colors hover:bg-accent/50"
                        >
                          <td className="px-3 font-mono tabular-nums text-foreground">
                            {entry.ip_address}
                          </td>
                          <td className="px-3 font-mono tabular-nums text-foreground">
                            {entry.mac_address}
                          </td>
                          <td className="px-3 font-mono text-muted-foreground">
                            {entry.interface_name || '—'}
                          </td>
                          <td className="px-3 tabular-nums text-foreground">
                            {entry.vlan_id > 0 ? (
                              <span className="rounded bg-surface-2 px-1.5 py-0.5 text-[11px]">
                                VLAN {entry.vlan_id}
                              </span>
                            ) : (
                              '—'
                            )}
                          </td>
                          <td className="px-3 font-mono text-foreground">
                            {entry.physical_port ? (
                              <span className="rounded bg-info-soft px-1.5 py-0.5 text-[11px] text-info-soft-foreground">
                                {entry.physical_port}
                              </span>
                            ) : (
                              <span className="text-muted-foreground">—</span>
                            )}
                          </td>
                          <td className="px-3">
                            <span
                              className={`inline-flex rounded px-1.5 py-0.5 text-[11px] font-medium ${
                                entry.entry_type === 'static'
                                  ? 'bg-info-soft text-info-soft-foreground'
                                  : 'bg-surface-2 text-muted-foreground'
                              }`}
                            >
                              {getArpEntryTypeLabel(entry.entry_type)}
                            </span>
                          </td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              ) : (
                <table className="w-full border-collapse text-left text-xs">
                  <thead>
                    <tr className="h-8 border-b border-border bg-surface-2 text-muted-foreground">
                      <th className="px-3 font-medium">VLAN</th>
                      <th className="px-3 font-medium">MAC 地址</th>
                      <th className="px-3 font-medium">出接口</th>
                      <th className="px-3 font-medium">关联 IP 地址</th>
                      <th className="px-3 font-medium">学习状态</th>
                    </tr>
                  </thead>
                  <tbody>
                    {pagedMAC.length === 0 ? (
                      <tr>
                        <td colSpan={5} className="px-4 py-10 text-center text-sm text-muted-foreground">
                          暂无匹配的 MAC 转发表项
                        </td>
                      </tr>
                    ) : (
                      pagedMAC.map((entry, idx) => (
                        <tr
                          key={`${entry.vlan_id}-${entry.mac_address}-${entry.port_name}-${idx}`}
                          className="h-9 border-b border-border/60 transition-colors hover:bg-accent/50"
                        >
                          <td className="px-3 tabular-nums text-foreground">
                            {entry.vlan_id > 0 ? (
                              <span className="rounded bg-surface-2 px-1.5 py-0.5 text-[11px]">
                                VLAN {entry.vlan_id}
                              </span>
                            ) : (
                              '—'
                            )}
                          </td>
                          <td className="px-3 font-mono tabular-nums text-foreground">
                            {entry.mac_address}
                          </td>
                          <td className="px-3 font-mono text-foreground">{entry.port_name}</td>
                          <td className="px-3 font-mono tabular-nums text-muted-foreground">
                            {entry.ip_addresses && entry.ip_addresses.length > 0
                              ? entry.ip_addresses.join(', ')
                              : '—'}
                          </td>
                          <td className="px-3">
                            <span
                              className={`inline-flex rounded px-1.5 py-0.5 text-[11px] font-medium ${
                                entry.status === 'mgmt'
                                  ? 'bg-info-soft text-info-soft-foreground'
                                  : 'bg-surface-2 text-muted-foreground'
                              }`}
                            >
                              {getMacStatusLabel(entry.status)}
                            </span>
                          </td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              )}
            </div>

            <Pagination
              currentPage={safePage}
              totalPages={totalPages}
              totalItems={activeRowsCount}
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
