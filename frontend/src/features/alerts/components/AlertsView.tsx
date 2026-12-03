import React, { useState, useMemo, useEffect, useCallback, useRef } from 'react'
import { formatTimeHMS } from '@/utils/formatters'
import { toLocalDayBoundaryIso } from '@/utils/dateRangeQuery'
import { useSearchParams } from 'next/navigation'
import { AppLayout } from '@/components/layout'
import {
  useAlerts,
  useAlertStats,
  useAlertFilters,
} from '../hooks/useAlerts'
import { useBatchSelection } from '@/hooks/useBatchSelection'
import { AlertStatsGrid } from './AlertStatsGrid'
import { Alert, AlertFilters, AlertQueryParams, DEFAULT_ALERT_FILTERS } from '../types'
import { AlertFiltersBar } from './AlertFiltersBar'
import { AlertList } from './AlertList'
import { Pagination } from '@/components/atoms/pagination'
import { AlertDetailModal } from './AlertDetailModal'
import { SkeletonCard, SkeletonList } from '@/components/atoms/skeleton'
import { DEFAULT_PAGE_SIZE } from '@/constants/pagination'
import { AlertTimeRangeFilter, AlertTimeRangeFilterValues, ALERT_TIME_RANGE_FILTER_STORAGE_KEY } from './AlertTimeRangeFilter'
import { Card, CardHeader, CardTitle, CardContent } from '@/components/ui/card'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger
} from '@/components/ui/dropdown-menu'
import { Download, RefreshCw, Bell, BellOff, ArrowUpDown, AlertTriangle } from 'lucide-react'
import { exportAlerts } from '../api/alerts.api'
import { usePermission } from '@/lib/contexts/auth-context'
import { Permission } from '@/lib/types/auth.types'
import { useWebSocket, useWebSocketEvent, WebSocketEvents } from '@/lib/websocket'
import { ErrorAlert } from '@/components/atoms/ErrorAlert'
import { CompactPageToolbar, FloatingBatchActionBar, BatchDeleteConfirmModal } from '@/components/shared'
import { matchesAlertExcludeKeywords } from '@/utils/excludeKeywords'

const AUTO_REFRESH_INTERVAL = 30000 // 30秒
const WS_SELF_EVENT_TTL_MS = 5000 // 本端操作后短时间内忽略同ID回推事件，避免重复刷新

const parsePositiveDeviceIdParam = (raw: string | null): string | null => {
  const trimmed = raw?.trim() ?? ''
  if (!/^\d+$/.test(trimmed)) return null
  const parsed = Number(trimmed)
  return Number.isSafeInteger(parsed) && parsed > 0 ? String(parsed) : null
}

function AlertsAccessDenied() {
  return (
    <AppLayout title="告警中心 - 无权限" alertCount={0}>
      <div className="text-center py-12">
        <div className="mb-6">
          <AlertTriangle className="h-16 w-16 text-yellow-500 mx-auto mb-4" />
          <h3 className="text-lg font-semibold text-foreground mb-2">
            无权限访问告警中心
          </h3>
          <p className="text-muted-foreground mb-4">
            当前账号缺少查看告警的权限（{Permission.ALERTS_READ}），请联系管理员开通。
          </p>
          <div className="space-x-3">
            <Button onClick={() => window.history.back()} variant="outline">
              返回上一页
            </Button>
          </div>
        </div>
      </div>
    </AppLayout>
  )
}

const AlertsViewContent: React.FC = () => {
  const searchParams = useSearchParams()
  const ws = useWebSocket()
  const canUpdateAlerts = usePermission(Permission.ALERTS_UPDATE)
  const canDeleteAlerts = usePermission(Permission.ALERTS_DELETE)
  const urlDeviceId = useMemo(
    () => parsePositiveDeviceIdParam(searchParams.get('device_id')),
    [searchParams],
  )
  const [deviceIdFilter, setDeviceIdFilter] = useState<string | null>(urlDeviceId)
  const [currentPage, setCurrentPage] = useState(1)
  const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE)
  const [timeRangeFilter, setTimeRangeFilter] = useState<AlertTimeRangeFilterValues>({})
  const [selectedAlertId, setSelectedAlertId] = useState<string | null>(null)
  const [autoRefresh, setAutoRefresh] = useState(true)
  const [exporting, setExporting] = useState(false)
  const [lastRefreshed, setLastRefreshed] = useState<Date>(new Date())
  const [sortBy, setSortBy] = useState<'timestamp' | 'severity' | 'status'>('timestamp')
  const [sortOrder, setSortOrder] = useState<'asc' | 'desc'>('desc')
  const [realtimePendingCount, setRealtimePendingCount] = useState(0)
  const [realtimePendingAt, setRealtimePendingAt] = useState<Date | null>(null)
  const [pendingRefreshAfterQueryChange, setPendingRefreshAfterQueryChange] = useState(false)
  const [deleteModalOpen, setDeleteModalOpen] = useState(false)
  const [isDeleting, setIsDeleting] = useState(false)
  const refreshTimerRef = useRef<ReturnType<typeof setInterval> | null>(null)
  const wsSelfEventRef = useRef<Map<string, number>>(new Map())

  const { filters, updateFilter, resetFilters, debouncedExcludeQuery, excludeKeywords } = useAlertFilters()

  // 屏蔽关键字是「视图偏好」而非「用户筛选」：不计入 hasActiveFilters，否则输入屏蔽词后实时刷新会被冻结、
  // 每条噪声告警都会变成「收到 N 条实时更新」提示——噪声只是换了个地方出现。
  const hasActiveFilters = useMemo(() => {
    const hasBasicSearch = String(filters.searchQuery ?? '').trim() !== ''
    const hasBasicSeverity = String(filters.severityFilter ?? '').trim() !== '' && filters.severityFilter !== 'all'
    // 默认视图（活跃）不算用户筛选：否则首屏就会显示「已开启筛选」并关闭实时自动刷新
    const statusValue = String(filters.statusFilter ?? '').trim()
    const hasBasicStatus =
      statusValue !== '' && statusValue !== 'all' && statusValue !== DEFAULT_ALERT_FILTERS.statusFilter

    const hasTimeRange = !!(
      String(timeRangeFilter.dateRange?.start ?? '').trim() ||
      String(timeRangeFilter.dateRange?.end ?? '').trim()
    )

    return hasBasicSearch || hasBasicSeverity || hasBasicStatus || hasTimeRange || Boolean(deviceIdFilter)
  }, [timeRangeFilter, filters.searchQuery, filters.severityFilter, filters.statusFilter, deviceIdFilter])

  const isDefaultActiveView = filters.statusFilter === DEFAULT_ALERT_FILTERS.statusFilter
  const isActiveSearchEmpty =
    String(filters.searchQuery ?? '').trim() !== '' && filters.statusFilter === 'active'

  const queryParams = useMemo(() => {
    const params: AlertQueryParams = {
      page: currentPage,
      pageSize,
      sortBy,
      sortOrder
    }

    if (filters.searchQuery) {
      params.search = filters.searchQuery
    }

    if (debouncedExcludeQuery) {
      params.excludeSearch = debouncedExcludeQuery
    }

    if (filters.severityFilter && filters.severityFilter !== 'all') {
      if (
        filters.severityFilter === 'critical' ||
        filters.severityFilter === 'warning' ||
        filters.severityFilter === 'info'
      ) {
        params.severity = [filters.severityFilter]
      }
    }

    if (filters.statusFilter && filters.statusFilter !== 'all') {
      if (
        filters.statusFilter === 'active' ||
        filters.statusFilter === 'acknowledged' ||
        filters.statusFilter === 'resolved'
      ) {
        params.status = [filters.statusFilter]
      }
    }

    if (timeRangeFilter.dateRange) {
      const startIso = toLocalDayBoundaryIso(timeRangeFilter.dateRange.start, false)
      const endIso = toLocalDayBoundaryIso(timeRangeFilter.dateRange.end, true)
      if (startIso) params.startDate = startIso
      if (endIso) params.endDate = endIso
    }

    if (deviceIdFilter) {
      params.deviceIds = [deviceIdFilter]
    }

    return params
  }, [
    currentPage,
    pageSize,
    filters.searchQuery,
    filters.severityFilter,
    filters.statusFilter,
    debouncedExcludeQuery,
    timeRangeFilter,
    deviceIdFilter,
    sortBy,
    sortOrder,
  ])

  const {
    alerts,
    loading,
    error,
    pagination,
    handleAcknowledgeAlert,
    handleResolveAlert,
    handleDeleteAlert,
    performBulkAction,
    loadAlerts
  } = useAlerts(queryParams)

  const { stats, loading: statsLoading, error: statsError, loadStats } = useAlertStats(debouncedExcludeQuery)

  const batchSelection = useBatchSelection<Alert>({
    items: alerts,
    totalCount: pagination.total,
    getId: (item) => String(item.id),
    filterDeps: [
      filters.searchQuery,
      debouncedExcludeQuery,
      filters.severityFilter,
      filters.statusFilter,
      timeRangeFilter.dateRange?.start,
      timeRangeFilter.dateRange?.end,
      deviceIdFilter,
    ],
    pageDeps: [currentPage, pageSize],
  })

  const selectedAlert = useMemo(
    () => alerts.find(alert => alert.id === selectedAlertId) ?? null,
    [alerts, selectedAlertId]
  )

  // URL 参数中的告警 ID 与设备 ID
  useEffect(() => {
    const alertId = searchParams.get('id')
    if (alertId) setSelectedAlertId(alertId)
  }, [searchParams])

  useEffect(() => {
    setDeviceIdFilter(urlDeviceId)
    setCurrentPage(1)
  }, [urlDeviceId])

  // 自动刷新
  const refreshAll = useCallback(async () => {
    await Promise.all([loadAlerts(), loadStats()])
    setLastRefreshed(new Date())
  }, [loadAlerts, loadStats])

  const clearRealtimePending = useCallback(() => {
    setRealtimePendingCount(0)
    setRealtimePendingAt(null)
  }, [])

  useEffect(() => {
    if (autoRefresh) {
      refreshTimerRef.current = setInterval(refreshAll, AUTO_REFRESH_INTERVAL)
    }
    return () => {
      if (refreshTimerRef.current) clearInterval(refreshTimerRef.current)
    }
  }, [autoRefresh, refreshAll])

  // 手动刷新
  const handleManualRefresh = useCallback(async () => {
    clearRealtimePending()
    await refreshAll()
  }, [clearRealtimePending, refreshAll])

  const markSelfEvent = useCallback((id: string) => {
    const normalizedId = id.trim()
    if (!normalizedId) return
    wsSelfEventRef.current.set(normalizedId, Date.now() + WS_SELF_EVENT_TTL_MS)
  }, [])

  const shouldSkipSelfEventRefresh = useCallback((payload: unknown) => {
    const now = Date.now()
    wsSelfEventRef.current.forEach((expiresAt, key) => {
      if (expiresAt <= now) wsSelfEventRef.current.delete(key)
    })

    if (!payload || typeof payload !== 'object') return false
    const data = payload as Record<string, unknown>
    const candidates: unknown[] = [
      data.id,
      data.alert_id,
      data.alertId,
      (data.alert as Record<string, unknown> | undefined)?.id,
    ]
    const resolvedId = candidates.find((value) => typeof value === 'string' || typeof value === 'number')
    let id = ''
    if (typeof resolvedId === 'string') id = resolvedId.trim()
    if (typeof resolvedId === 'number' && Number.isFinite(resolvedId)) id = String(resolvedId)
    if (!id) return false

    const expiresAt = wsSelfEventRef.current.get(id)
    if (!expiresAt || expiresAt <= now) {
      wsSelfEventRef.current.delete(id)
      return false
    }
    wsSelfEventRef.current.delete(id)
    return true
  }, [])

  // WebSocket 房间订阅：告警推送走 `alerts` 房间。租约由管理器托管——未连接时登记意图、
  // 连接建立后自动重放，页面无需自己监听 connect 事件；卸载只释放本页租约，不影响其他订阅者。
  useEffect(() => ws.subscribeToAlerts(), [ws])

  // WebSocket 实时告警更新
  const handleRealtimeAlertEvent = useCallback((payload: unknown) => {
    // 命中屏蔽词的新告警在事件层直接丢弃：不刷新、不计数、不闪骨架屏，这才是"屏蔽"。
    // alert_update / alert_resolved 事件只带 id + status，不会命中，照常处理。
    if (excludeKeywords.length > 0 && payload && typeof payload === 'object') {
      const data = payload as Record<string, unknown>
      if (matchesAlertExcludeKeywords(data, excludeKeywords)) return
    }

    if (shouldSkipSelfEventRefresh(payload)) return

    // “筛选/分页/关闭自动刷新”场景下不自动刷新列表，避免破坏用户当前视图；改为提示条+手动应用。
    const shouldAutoApply = autoRefresh && !hasActiveFilters && currentPage === 1
    if (shouldAutoApply) {
      void refreshAll()
      return
    }

    setRealtimePendingCount((prev) => prev + 1)
    setRealtimePendingAt(new Date())
    void loadStats()
  }, [autoRefresh, currentPage, excludeKeywords, hasActiveFilters, loadStats, refreshAll, shouldSkipSelfEventRefresh])

  useWebSocketEvent(WebSocketEvents.NEW_ALERT, handleRealtimeAlertEvent)
  useWebSocketEvent(WebSocketEvents.ALERT_UPDATE, handleRealtimeAlertEvent)
  useWebSocketEvent(WebSocketEvents.ALERT_RESOLVED, handleRealtimeAlertEvent)

  const safeRemoveTimeRangeFilterStorage = useCallback(() => {
    if (typeof window === 'undefined') return
    try {
      localStorage.removeItem(ALERT_TIME_RANGE_FILTER_STORAGE_KEY)
    } catch (error) {
      console.warn('清理告警时间范围筛选本地缓存失败:', error)
    }
  }, [])

  const resetTimeRangeFilter = useCallback(() => {
    safeRemoveTimeRangeFilterStorage()
    setTimeRangeFilter({})
  }, [safeRemoveTimeRangeFilterStorage])

  const applyRealtimeUpdates = useCallback(async () => {
    clearRealtimePending()
    await refreshAll()
  }, [clearRealtimePending, refreshAll])

  const requestRefreshAfterQueryChange = useCallback(() => {
    setPendingRefreshAfterQueryChange(true)
  }, [])

  const handleClearFiltersAndView = useCallback(() => {
    clearRealtimePending()
    resetFilters()
    resetTimeRangeFilter()
    setDeviceIdFilter(null)
    setCurrentPage(1)
    requestRefreshAfterQueryChange()
  }, [clearRealtimePending, requestRefreshAfterQueryChange, resetTimeRangeFilter, resetFilters])

  const handleGoToFirstPageAndView = useCallback(() => {
    clearRealtimePending()
    setCurrentPage(1)
    requestRefreshAfterQueryChange()
  }, [clearRealtimePending, requestRefreshAfterQueryChange])

  // 外部触发筛选变更后，等 queryParams 更新到位再执行一次 refreshAll，避免使用旧参数刷新。
  useEffect(() => {
    if (!pendingRefreshAfterQueryChange) return
    setPendingRefreshAfterQueryChange(false)
    void refreshAll()
  }, [pendingRefreshAfterQueryChange, refreshAll])

  // 导出
  const handleExport = useCallback(async () => {
    setExporting(true)
    try {
      await exportAlerts(queryParams)
    } catch {
      // error already logged in exportAlerts
    } finally {
      setExporting(false)
    }
  }, [queryParams])

  const handleAcknowledgeAndRefresh = useCallback(async (id: string, assignee?: string) => {
    markSelfEvent(id)
    await handleAcknowledgeAlert(id, assignee)
    await refreshAll()
  }, [markSelfEvent, handleAcknowledgeAlert, refreshAll])

  const handleResolveAndRefresh = useCallback(async (id: string, comment?: string) => {
    markSelfEvent(id)
    await handleResolveAlert(id, comment)
    await refreshAll()
  }, [markSelfEvent, handleResolveAlert, refreshAll])

  const handleDeleteAndRefresh = useCallback(async (id: string) => {
    markSelfEvent(id)
    await handleDeleteAlert(id)
    await refreshAll()
  }, [markSelfEvent, handleDeleteAlert, refreshAll])

  // 批量操作
  const handleBatchAcknowledge = useCallback(async () => {
    if (!canUpdateAlerts || batchSelection.selectedCount === 0) return
    try {
      if (batchSelection.selectionMode === 'all_filtered') {
        await performBulkAction('acknowledge', {
          selectAllFiltered: true,
          excludeIds: batchSelection.excludedIds,
          filters: queryParams,
        })
      } else {
        await performBulkAction('acknowledge', {
          alertIds: batchSelection.selectedIds,
        })
      }
      batchSelection.clearSelection()
      await refreshAll()
    } catch (err) {
      console.error('批量确认告警失败:', err)
    }
  }, [canUpdateAlerts, batchSelection, performBulkAction, queryParams, refreshAll])

  const handleBatchResolve = useCallback(async () => {
    if (!canUpdateAlerts || batchSelection.selectedCount === 0) return
    try {
      if (batchSelection.selectionMode === 'all_filtered') {
        await performBulkAction('resolve', {
          selectAllFiltered: true,
          excludeIds: batchSelection.excludedIds,
          filters: queryParams,
        })
      } else {
        await performBulkAction('resolve', {
          alertIds: batchSelection.selectedIds,
        })
      }
      batchSelection.clearSelection()
      await refreshAll()
    } catch (err) {
      console.error('批量解决告警失败:', err)
    }
  }, [canUpdateAlerts, batchSelection, performBulkAction, queryParams, refreshAll])

  const handleConfirmBatchDelete = useCallback(async () => {
    if (!canDeleteAlerts || batchSelection.selectedCount === 0) return
    setIsDeleting(true)
    try {
      if (batchSelection.selectionMode === 'all_filtered') {
        await performBulkAction('delete', {
          selectAllFiltered: true,
          excludeIds: batchSelection.excludedIds,
          filters: queryParams,
        })
      } else {
        await performBulkAction('delete', {
          alertIds: batchSelection.selectedIds,
        })
      }
      setDeleteModalOpen(false)
      batchSelection.clearSelection()

      // 若删空当前页且 pagination.page > 1 则回退上一页，并刷新统计数据
      if (currentPage > 1 && alerts.length <= batchSelection.selectedCount) {
        setCurrentPage((prev) => Math.max(1, prev - 1))
      }
      await refreshAll()
    } catch (err) {
      console.error('批量删除告警失败:', err)
    } finally {
      setIsDeleting(false)
    }
  }, [canDeleteAlerts, batchSelection, performBulkAction, queryParams, currentPage, alerts.length, refreshAll])

  // 分页越界自愈（例如筛选或批量删除导致总页数减少）
  const totalPages = useMemo(() => {
    const size = pagination.pageSize || pageSize
    if (size <= 0) return 0
    return Math.ceil(pagination.total / size)
  }, [pagination.pageSize, pagination.total, pageSize])

  useEffect(() => {
    if (totalPages > 0 && currentPage > totalPages) {
      setCurrentPage(totalPages)
      batchSelection.clearSelection()
    }
  }, [batchSelection, currentPage, totalPages])

  // 筛选条件变更时重置页码
  const handleFilterChange = useCallback(
    (key: keyof AlertFilters, value: string) => {
      updateFilter(key, value)
      setCurrentPage(1)
    },
    [updateFilter],
  )

  const handlePageChange = (page: number) => setCurrentPage(page)
  const handlePageSizeChange = (newPageSize: number) => {
    setPageSize(newPageSize)
    setCurrentPage(1)
  }

  const handleSortChange = (field: 'timestamp' | 'severity' | 'status') => {
    if (sortBy === field) {
      setSortOrder(prev => prev === 'asc' ? 'desc' : 'asc')
    } else {
      setSortBy(field)
      setSortOrder('desc')
    }
    setCurrentPage(1)
  }

  const handleTimeRangeFilterChange = useCallback((newFilters: AlertTimeRangeFilterValues) => {
    setTimeRangeFilter(newFilters)
    setCurrentPage(1)
  }, [])

  const handleTimeRangeFilterReset = useCallback(() => {
    resetTimeRangeFilter()
    setCurrentPage(1)
  }, [resetTimeRangeFilter])

  const applyStatFilter = useCallback((options: { severity?: 'all' | 'critical' | 'warning' | 'info'; status?: 'all' | 'active' | 'acknowledged' | 'resolved' }) => {
    clearRealtimePending()

    const { severity, status } = options
    if (severity) {
      updateFilter('severityFilter', severity)
    }
    if (status) {
      updateFilter('statusFilter', status)
    }

    setCurrentPage(1)
  }, [clearRealtimePending, updateFilter])

  const handleStatCardClick = useCallback((card: 'total' | 'critical' | 'warning' | 'info' | 'active' | 'acknowledged' | 'resolved') => {
    switch (card) {
      case 'total':
        applyStatFilter({ severity: 'all', status: 'all' })
        return
      case 'critical':
      case 'warning':
      case 'info':
        applyStatFilter({ severity: card, status: 'active' })
        return
      case 'active':
      case 'acknowledged':
      case 'resolved':
        applyStatFilter({ severity: 'all', status: card })
        return
      default:
        return
    }
  }, [applyStatFilter])

  const handleCloseAlertDetail = () => setSelectedAlertId(null)

  // 格式化最后刷新时间
  const formatLastRefreshed = () => {
    return formatTimeHMS(lastRefreshed)
  }

  return (
    <AppLayout title="告警中心" alertCount={stats?.active ?? 0}>
      <div className="flex flex-col gap-4 h-full min-h-0">
        {/* 统计卡片 */}
        {statsLoading ? (
          <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-5 gap-3">
            <SkeletonCard lines={2} />
            <SkeletonCard lines={2} />
            <SkeletonCard lines={2} />
            <SkeletonCard lines={2} />
            <SkeletonCard lines={2} />
          </div>
        ) : statsError ? (
          <ErrorAlert
            title="统计数据加载失败"
            message="无法加载告警统计数据，请检查网络连接或稍后重试。"
            error={statsError}
            onRetry={loadStats}
            variant="warning"
          />
        ) : stats ? (
          <AlertStatsGrid stats={stats} onCardClick={handleStatCardClick} />
        ) : null}

        {/* 主内容区 */}
        <Card className="flex-1 flex flex-col overflow-hidden min-h-0">
          <CardHeader className="pb-0">
            <div className="flex flex-wrap items-center gap-3">
              <CardTitle>告警列表</CardTitle>
              <span className="text-xs text-muted-foreground">
                最后刷新: {formatLastRefreshed()}
              </span>
              {deviceIdFilter && (
                <span className="inline-flex items-center gap-1.5 rounded-full border border-border bg-muted/50 px-2.5 py-0.5 text-xs text-foreground">
                  <span className="tabular-nums">设备 #{deviceIdFilter}</span>
                  <button
                    type="button"
                    className="text-muted-foreground hover:text-foreground"
                    onClick={() => {
                      setDeviceIdFilter(null)
                      setCurrentPage(1)
                    }}
                  >
                    清除
                  </button>
                </span>
              )}
            </div>
          </CardHeader>

          <CardContent className="flex flex-1 flex-col gap-3 overflow-hidden pt-0 min-h-0">
            <CompactPageToolbar
              testIdPrefix="alerts-toolbar"
              filters={(
                <AlertFiltersBar
                  filters={filters}
                  onFilterChange={handleFilterChange}
                />
              )}
              secondaryActions={[
                {
                  key: 'toggle-auto-refresh',
                  label: autoRefresh ? '自动刷新开' : '自动刷新关',
                  icon: autoRefresh ? (
                    <Bell className="h-4 w-4 text-success" />
                  ) : (
                    <BellOff className="h-4 w-4 text-muted-foreground" />
                  ),
                  variant: 'outline',
                  onClick: () => setAutoRefresh(!autoRefresh),
                },
                {
                  key: 'refresh-alerts',
                  label: '刷新',
                  icon: <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />,
                  disabled: loading,
                  onClick: handleManualRefresh,
                },
              ]}
              primaryActions={[
                {
                  key: 'export-alerts',
                  label: exporting ? '导出中...' : '导出',
                  icon: <Download className="h-4 w-4 mr-2" />,
                  disabled: exporting,
                  onClick: handleExport,
                },
              ]}
              customActions={(
                <>
                  <AlertTimeRangeFilter
                    value={timeRangeFilter}
                    onFilterChange={handleTimeRangeFilterChange}
                    onReset={handleTimeRangeFilterReset}
                  />

                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <Button variant="outline" type="button">
                        <ArrowUpDown className="h-4 w-4 mr-2" />
                        排序
                      </Button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end">
                      <DropdownMenuItem onClick={() => handleSortChange('timestamp')}>
                        按时间 {sortBy === 'timestamp' ? (sortOrder === 'desc' ? '↓' : '↑') : ''}
                      </DropdownMenuItem>
                      <DropdownMenuItem onClick={() => handleSortChange('severity')}>
                        按严重级别 {sortBy === 'severity' ? (sortOrder === 'desc' ? '↓' : '↑') : ''}
                      </DropdownMenuItem>
                      <DropdownMenuItem onClick={() => handleSortChange('status')}>
                        按状态 {sortBy === 'status' ? (sortOrder === 'desc' ? '↓' : '↑') : ''}
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </>
              )}
            />

            {realtimePendingCount > 0 && (
              <div className="flex flex-wrap items-center gap-3 rounded-lg border border-dashed border-border bg-muted/30 p-3 text-sm text-muted-foreground">
                <div className="flex items-center gap-2">
                  <Bell className="h-4 w-4 text-success" />
                  <span className="font-medium text-foreground">
                    收到 {realtimePendingCount} 条实时更新
                  </span>
                </div>
                <div className="text-xs text-muted-foreground">
                  {hasActiveFilters
                    ? '已开启筛选，部分更新可能被隐藏。'
                    : currentPage !== 1
                      ? '当前不在第一页，列表未自动刷新。'
                      : !autoRefresh
                        ? '已关闭自动刷新。'
                        : '列表未自动刷新。'}
                  {realtimePendingAt
                    ? `（最后一条：${formatTimeHMS(realtimePendingAt)}）`
                    : null}
                </div>
                <div className="flex items-center gap-2 ml-auto">
                  <Button variant="outline" size="sm" onClick={() => void applyRealtimeUpdates()}>
                    <RefreshCw className="h-4 w-4 mr-2" />
                    刷新列表
                  </Button>
                  {hasActiveFilters && (
                    <Button variant="ghost" size="sm" onClick={handleClearFiltersAndView}>
                      清空筛选查看
                    </Button>
                  )}
                  {!hasActiveFilters && currentPage !== 1 && (
                    <Button variant="ghost" size="sm" onClick={handleGoToFirstPageAndView}>
                      回到第一页
                    </Button>
                  )}
                  <Button variant="ghost" size="sm" onClick={clearRealtimePending}>
                    忽略
                  </Button>
                </div>
              </div>
            )}

            <div className="flex-1 overflow-y-auto min-h-0">
              {loading ? (
                <SkeletonList count={pageSize} itemHeight="h-16" spacing="space-y-2" />
              ) : error ? (
                <div className="py-6">
                  <ErrorAlert
                    title="告警列表加载失败"
                    message="无法加载告警列表数据，请检查网络连接或稍后重试。"
                    error={error}
                    onRetry={handleManualRefresh}
                  />
                  {hasActiveFilters && (
                    <div className="mt-3 flex items-center gap-2">
                      <Button variant="outline" size="sm" onClick={handleClearFiltersAndView}>
                        清空筛选并重试
                      </Button>
                    </div>
                  )}
                </div>
              ) : alerts.length === 0 ? (
                <div className="text-center py-6">
                  <AlertTriangle className="h-12 w-12 text-muted-foreground/80 mx-auto mb-4" />
                  <h3 className="text-lg font-medium text-foreground mb-2">
                    {hasActiveFilters ? '没有匹配的告警' : isDefaultActiveView ? '暂无活跃告警' : '暂无告警'}
                  </h3>
                  <p className="text-sm text-muted-foreground mb-6">
                    {isActiveSearchEmpty
                      ? '当前仅筛选“活跃”告警，若需查找该设备的历史告警请切换状态为“全部”。'
                      : hasActiveFilters
                        ? '当前筛选条件下没有匹配的告警记录，可尝试清空筛选或调整条件。'
                        : isDefaultActiveView
                          ? '当前没有待处理的告警；已确认或已解决的记录可切换到「全部」查看。'
                          : '当前系统暂无告警记录。'}
                  </p>
                  <div className="flex items-center justify-center gap-2">
                    <Button variant="outline" size="sm" onClick={handleManualRefresh}>
                      <RefreshCw className="h-4 w-4 mr-2" />
                      刷新
                    </Button>
                    {isActiveSearchEmpty && (
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => handleFilterChange('statusFilter', 'all')}
                      >
                        查看全部状态告警
                      </Button>
                    )}
                    {hasActiveFilters && (
                      <Button variant="ghost" size="sm" onClick={handleClearFiltersAndView}>
                        清空筛选
                      </Button>
                    )}
                    {!hasActiveFilters && isDefaultActiveView && (
                      <Button variant="ghost" size="sm" onClick={() => handleFilterChange('statusFilter', 'all')}>
                        查看全部告警
                      </Button>
                    )}
                  </div>
                </div>
              ) : (
                <AlertList
                  alerts={alerts}
                  selectedAlerts={batchSelection.selectedIds}
                  onSelectAlert={(id) => {
                    if (canUpdateAlerts || canDeleteAlerts) {
                      batchSelection.toggleSelect(id)
                    }
                  }}
                  canUpdate={canUpdateAlerts}
                  canDelete={canDeleteAlerts}
                  onAcknowledge={canUpdateAlerts ? handleAcknowledgeAndRefresh : undefined}
                  onResolve={canUpdateAlerts ? handleResolveAndRefresh : undefined}
                  onDelete={canDeleteAlerts ? handleDeleteAndRefresh : undefined}
                />
              )}
              {!error && (
                <div data-slot="table-footer" className="border-t border-border">
                  <Pagination
                    className="px-4"
                    currentPage={currentPage}
                    totalPages={Math.max(1, Math.ceil(pagination.total / pageSize))}
                    totalItems={pagination.total}
                    pageSize={pageSize}
                    onPageChange={handlePageChange}
                    onPageSizeChange={handlePageSizeChange}
                  />
                </div>
              )}
            </div>
          </CardContent>
        </Card>
      </div>

      {selectedAlertId && (
        <AlertDetailModal
          open={!!selectedAlertId}
          alertId={selectedAlertId}
          alert={selectedAlert}
          onClose={handleCloseAlertDetail}
          onAcknowledge={canUpdateAlerts ? handleAcknowledgeAndRefresh : undefined}
          onResolve={canUpdateAlerts ? handleResolveAndRefresh : undefined}
          onDelete={canDeleteAlerts ? handleDeleteAndRefresh : undefined}
        />
      )}

      {/* 底部悬浮批量操作栏 */}
      <FloatingBatchActionBar
        selectedCount={batchSelection.selectedCount}
        selectionMode={batchSelection.selectionMode}
        totalCount={pagination.total}
        isAllCurrentPageSelected={batchSelection.isAllCurrentPageSelected}
        onSelectCurrentPage={batchSelection.selectCurrentPage}
        onSelectAllFiltered={batchSelection.selectAllFiltered}
        onInvertCurrentPage={batchSelection.invertCurrentPage}
        onClearSelection={batchSelection.clearSelection}
        extraActions={
          canUpdateAlerts
            ? [
                {
                  key: 'batch-ack',
                  label: '批量确认',
                  onClick: handleBatchAcknowledge,
                },
                {
                  key: 'batch-resolve',
                  label: '批量解决',
                  onClick: handleBatchResolve,
                },
              ]
            : undefined
        }
        showDelete={canDeleteAlerts}
        onDelete={() => setDeleteModalOpen(true)}
        isDeleting={isDeleting}
      />

      {/* 批量删除二次确认弹窗 */}
      <BatchDeleteConfirmModal
        isOpen={deleteModalOpen}
        onClose={() => setDeleteModalOpen(false)}
        onConfirm={handleConfirmBatchDelete}
        isDeleting={isDeleting}
        count={batchSelection.selectedCount}
        isAllFiltered={batchSelection.selectionMode === 'all_filtered'}
        entityLabel="条告警记录"
      />
    </AppLayout>
  )
}

export const AlertsView: React.FC = () => {
  const canReadAlerts = usePermission(Permission.ALERTS_READ)

  if (!canReadAlerts) {
    return <AlertsAccessDenied />
  }

  return <AlertsViewContent />
}
