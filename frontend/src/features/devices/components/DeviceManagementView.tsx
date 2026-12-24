import React, { useState, useMemo } from "react";
import { DEFAULT_PAGE_SIZE } from "@/constants/pagination";
import { useSearchParams, useRouter, usePathname } from "next/navigation";
import { useQueryClient } from "@tanstack/react-query";
import { getApiOrigin } from "@/lib/api-client";
import {
  Server,
  Plus,
  Eye,
  Edit,
  AlertTriangle,
  Upload,
  Download,
  Activity,
  FolderTree,
} from "lucide-react";
import {
  Card,
  CardHeader,
  CardTitle,
  CardContent,
  Button,
  Badge,
  Table,
  Column,
  ConfirmModal,
} from "@/components/atoms";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { AppLayout } from "@/components/layout";
import { CompactPageToolbar } from "@/components/shared";
import { DeleteIconButton } from '@/components/shared/DeleteIconButton';
import { FloatingBatchActionBar } from "@/components/shared/FloatingBatchActionBar";
import { BatchDeleteConfirmModal } from "@/components/shared/BatchDeleteConfirmModal";
import { useBatchSelection } from "@/hooks/useBatchSelection";
import { useAuth } from "@/lib/contexts/auth-context";
import toast from "react-hot-toast";

import { Device, DeviceListQuery, DeviceStatus } from "../types";
import { DeviceIcon, StatusBadge } from "./DeviceIcon";
import {
  DEVICE_TYPE_OPTIONS,
  getDeviceTypeLabel,
  isDeviceType,
} from "@/utils/deviceTypes";
import {
  getTopologyRoleLabel,
  normalizeTopologyRole,
} from "@/utils/topologyRoles";
import { DeviceProbeButton } from "./DeviceProbeButton";
import { BulkDeviceImport } from "./BulkDeviceImport";
import { BulkDeviceUpdate } from "./BulkDeviceUpdate";
import { AddDeviceModal } from "./modals/AddDeviceModal";
import { DeviceDetailsModal } from "./modals/DeviceDetailsModal";
import { EditDeviceModal } from "./modals/EditDeviceModal";
import { DeviceGroupModal } from "./DeviceGroupModal";
import {
  useDevices,
  useDeviceFilters,
} from "../hooks/useDevices";
import { useDeleteImpactNotice } from "../hooks/useDeleteImpactNotice";
import {
  fetchDevice,
  fetchDeviceStats,
  updateDevice as updateDeviceApi,
  batchDeleteDevices,
  batchProbeDevices,
  bulkUpdateDevices,
  fetchAllFilteredDevices,
} from "../api/devices.api";
import type { DevicePayload } from "../utils/deviceFormMapper";
import {
  IMPORT_TEMPLATE_EXAMPLE_ROW,
  IMPORT_TEMPLATE_HEADERS,
} from "../utils/deviceImportCsv";
import { summarizeBatchProbe } from "../utils/probeSummary";
import {
  buildMonitoringHostDrawerHref,
  parseDeviceDeepLink,
  stripDeviceDeepLinkParams,
  type DeviceDeepLinkSection,
} from "../utils/deviceDeepLink";

// 批量探测结果 toast 中最多逐台列出的失败条数，其余在列表状态列可见
const PROBE_TOAST_MAX_FAILURES = 5;

const DEVICE_STATUSES: DeviceStatus[] = [
  "online",
  "offline",
  "warning",
  "maintenance",
  "unknown",
];

const DEVICE_REFRESH_INTERVAL_MS = 60_000;
const DEFAULT_API_BASE_URL = getApiOrigin();

const isDeviceStatus = (value: unknown): value is DeviceStatus =>
  typeof value === "string" && (DEVICE_STATUSES as string[]).includes(value);

const formatPercentage = (value: unknown): string => {
  if (typeof value === "number" && Number.isFinite(value)) {
    // 如果值在 0-1 之间（小数格式），转换为百分比
    if (value >= 0 && value < 1) {
      return `${(value * 100).toFixed(1)}%`;
    }
    // 如果值在 1-100 之间（已经是百分比），直接使用
    return `${value.toFixed(1)}%`;
  }
  if (typeof value === "string") {
    const parsed = Number(value);
    if (!Number.isNaN(parsed)) {
      // 如果值在 0-1 之间（小数格式），转换为百分比
      if (parsed >= 0 && parsed < 1) {
        return `${(parsed * 100).toFixed(1)}%`;
      }
      // 如果值在 1-100 之间（已经是百分比），直接使用
      return `${parsed.toFixed(1)}%`;
    }
  }
  return "-";
};

const toAlertCount = (value: unknown): number => {
  if (typeof value === "number" && Number.isFinite(value)) {
    return value;
  }
  if (typeof value === "string") {
    const parsed = Number(value);
    if (!Number.isNaN(parsed)) {
      return parsed;
    }
  }
  return 0;
};

export const DeviceManagementView: React.FC = () => {
  const searchParams = useSearchParams();
  const router = useRouter();
  const pathname = usePathname();
  const appliedUrlSearchRef = React.useRef(false);
  const appliedDeepLinkKeyRef = React.useRef<string | null>(null);
  const { user } = useAuth();
  const queryClient = useQueryClient();
  // 后端删设备时会把它从巡检策略的目标设备里摘掉，也会清掉它的监控数据；策略列表与监控设备
  // 列表都缓存 5 分钟，不失效会分别表现为：编辑弹窗继续显示「设备-N」、监控中心设备筛选继续
  // 列出已删设备（勾选后请求带上它的 ID）。巡检特性已依赖设备特性，这里只按键名失效、
  // 不反向 import 其 hooks
  const invalidateDeviceDependentCaches = () => {
    queryClient.invalidateQueries({ queryKey: ["inspection", "strategies"] });
    queryClient.invalidateQueries({ queryKey: ["monitoring-devices"] });
  };
  const userPermissions = React.useMemo(
    () => ((user?.permissions ?? []) as unknown as string[]),
    [user?.permissions],
  );
  const canCreateDevice = userPermissions.includes("devices:create");
  const canUpdateDevice = userPermissions.includes("devices:update");
  const canDeleteDevice = userPermissions.includes("devices:delete");
  // 探测默认会写回设备探测状态，只有具备更新权限才允许写回
  const canPersistProbeStatus = canUpdateDevice;

  // 启用轮询：每60秒自动刷新设备数据（包括CPU和内存）
  const {
    devices,
    total,
    loading,
    error,
    errorStatus,
    setError,
    addDevice,
    removeDevice,
    importDevices,
    loadDevices,
  } = useDevices(true, DEVICE_REFRESH_INTERVAL_MS);
  const { filters, updateFilter } = useDeviceFilters();

  // 分页状态
  const [currentPage, setCurrentPage] = useState(1);
  const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE);

  // 搜索防抖：避免每次按键都触发后端请求
  const [debouncedSearch, setDebouncedSearch] = React.useState(
    filters.searchQuery,
  );
  const searchTimerRef = React.useRef<NodeJS.Timeout | null>(null);
  const filterSignature = [
    debouncedSearch,
    filters.statusFilter,
    filters.typeFilter,
  ].join("|");
  const previousFilterSignatureRef = React.useRef(filterSignature);

  // 批量选择
  const batchSelection = useBatchSelection<Device, number>({
    items: devices,
    totalCount: total,
    getId: "id",
    filterDeps: [debouncedSearch, filters.statusFilter, filters.typeFilter],
  });

  const [bulkTargets, setBulkTargets] = useState<Device[]>([]);
  const [selectedDeviceSnapshots, setSelectedDeviceSnapshots] = React.useState<
    Record<number, Device>
  >({});

  // 告警角标统计（从独立API获取，不受分页影响）
  const [summary, setSummary] = React.useState({
    totalAlerts: 0,
  });

  const [deleteModalOpen, setDeleteModalOpen] = useState(false);
  const [addModalOpen, setAddModalOpen] = useState(false);
  const [importModalOpen, setImportModalOpen] = useState(false);
  const [groupModalOpen, setGroupModalOpen] = useState(false);
  const [deviceToDelete, setDeviceToDelete] = useState<Device | null>(null);
  const [viewModalOpen, setViewModalOpen] = useState(false);
  const [editModalOpen, setEditModalOpen] = useState(false);
  const [viewingDevice, setViewingDevice] = useState<Device | null>(null);
  const [editingDevice, setEditingDevice] = useState<Device | null>(null);
  const [viewModalLoading, setViewModalLoading] = useState(false);
  const [editModalLoading, setEditModalLoading] = useState(false);
  const [editFocusSection, setEditFocusSection] = useState<
    DeviceDeepLinkSection | undefined
  >(undefined);
  const [returnToMonitoringDeviceId, setReturnToMonitoringDeviceId] = useState<
    number | null
  >(null);
  const clearDeepLinkUrl = React.useCallback(() => {
    const target = stripDeviceDeepLinkParams(
      new URLSearchParams(searchParams.toString()),
      pathname ?? "/",
    );
    if (target) {
      router.replace(target, { scroll: false });
    }
  }, [pathname, router, searchParams]);
  const clearDeepLinkUrlRef = React.useRef(clearDeepLinkUrl);
  clearDeepLinkUrlRef.current = clearDeepLinkUrl;
  const searchParamsString = searchParams.toString();
  const [bulkDeleteModalOpen, setBulkDeleteModalOpen] = useState(false);
  const [bulkUpdateModalOpen, setBulkUpdateModalOpen] = useState(false);
  const [bulkDeleting, setBulkDeleting] = useState(false);
  const [bulkUpdating, setBulkUpdating] = useState(false);
  const singleDeleteNotice = useDeleteImpactNotice(
    deviceToDelete ? [deviceToDelete.id] : [],
    deleteModalOpen
  );
  const bulkTargetIds = React.useMemo(
    () => bulkTargets.map((d) => d.id),
    [bulkTargets],
  );
  const bulkDeleteNotice = useDeleteImpactNotice(bulkTargetIds, bulkDeleteModalOpen);
  const [bulkProbing, setBulkProbing] = useState(false);
  const [hasLoadedOnce, setHasLoadedOnce] = React.useState(false);

  const resolveSelectedDevices = React.useCallback(async (): Promise<Device[] | null> => {
    if (batchSelection.selectionMode === "explicit") {
      const records = batchSelection.selectedIds
        .map((id) => selectedDeviceSnapshots[id] ?? devices.find((d) => d.id === id))
        .filter((device): device is Device => device !== undefined);
      return records;
    }

    try {
      const serverFilters: DeviceListQuery = {};
      if (debouncedSearch) serverFilters.search = debouncedSearch;
      if (filters.statusFilter && filters.statusFilter !== "all") {
        serverFilters.status = filters.statusFilter;
      }
      if (filters.typeFilter && filters.typeFilter !== "all") {
        serverFilters.device_type = filters.typeFilter;
      }

      const result = await fetchAllFilteredDevices(serverFilters);
      const excludedSet = new Set(batchSelection.excludedIds);
      return result.devices.filter((device) => !excludedSet.has(device.id));
    } catch (err) {
      const message = err instanceof Error ? err.message : "获取筛选设备失败";
      toast.error(message);
      return null;
    }
  }, [
    batchSelection.selectionMode,
    batchSelection.selectedIds,
    batchSelection.excludedIds,
    selectedDeviceSnapshots,
    devices,
    debouncedSearch,
    filters.statusFilter,
    filters.typeFilter,
  ]);

  // 从 URL 查询参数初始化搜索词（Dashboard 顶栏搜索跳转会带上 ?search=xxx）
  React.useEffect(() => {
    if (appliedUrlSearchRef.current) return;
    const initialSearch = searchParams.get("search");
    if (initialSearch) {
      updateFilter("searchQuery", initialSearch);
    }
    appliedUrlSearchRef.current = true;
  }, [searchParams, updateFilter]);

  // 从 URL 查询参数自动打开设备编辑/详情弹窗（支持监控抽屉深链与权限降级）
  React.useEffect(() => {
    const intent = parseDeviceDeepLink(new URLSearchParams(searchParamsString));
    if (!intent) {
      appliedDeepLinkKeyRef.current = null;
      return;
    }
    if (appliedDeepLinkKeyRef.current === intent.key) return;

    appliedDeepLinkKeyRef.current = intent.key;
    let cancelled = false;
    let completed = false;
    const isEditMode = intent.action === "edit" && canUpdateDevice;
    const sourceDeviceId = intent.source === "monitoring" ? intent.deviceId : null;

    if (intent.action === "edit" && !canUpdateDevice) {
      toast.error("当前账号缺少设备编辑权限（devices:update），已切换为只读详情");
    }

    const setModalOpen = isEditMode ? setEditModalOpen : setViewModalOpen;
    const setModalLoading = isEditMode ? setEditModalLoading : setViewModalLoading;
    const setModalDevice = isEditMode ? setEditingDevice : setViewingDevice;
    const errorLabel = isEditMode ? "编辑信息" : "详情";

    setModalOpen(true);
    setModalLoading(true);
    setModalDevice(null);
    setEditFocusSection(isEditMode ? intent.section : undefined);
    setReturnToMonitoringDeviceId(sourceDeviceId);

    void fetchDevice(intent.deviceId)
      .then((latest) => {
        if (cancelled) return;
        completed = true;
        if (latest) {
          setModalDevice(latest);
          return;
        }
        setModalOpen(false);
        setModalDevice(null);
        setEditFocusSection(undefined);
        setReturnToMonitoringDeviceId(null);
        toast.error(`未找到设备 #${intent.deviceId}`);
        clearDeepLinkUrlRef.current();
      })
      .catch(() => {
        if (cancelled) return;
        completed = true;
        setModalOpen(false);
        setModalDevice(null);
        setEditFocusSection(undefined);
        setReturnToMonitoringDeviceId(null);
        toast.error(`加载设备 #${intent.deviceId} ${errorLabel}失败`);
        clearDeepLinkUrlRef.current();
      })
      .finally(() => {
        if (!cancelled) {
          completed = true;
          setModalLoading(false);
        }
      });

    return () => {
      cancelled = true;
      if (!completed && appliedDeepLinkKeyRef.current === intent.key) {
        appliedDeepLinkKeyRef.current = null;
      }
    };
  }, [searchParamsString, canUpdateDevice]);

  React.useEffect(() => {
    if (searchTimerRef.current) clearTimeout(searchTimerRef.current);
    searchTimerRef.current = setTimeout(() => {
      setDebouncedSearch(filters.searchQuery);
    }, 350);
    return () => {
      if (searchTimerRef.current) clearTimeout(searchTimerRef.current);
    };
  }, [filters.searchQuery]);

  // 服务端分页/筛选：当筛选条件或分页变化时，请求后端
  React.useEffect(() => {
    const filtersChanged =
      previousFilterSignatureRef.current !== filterSignature;

    if (filtersChanged) {
      previousFilterSignatureRef.current = filterSignature;
      setSelectedDeviceSnapshots({});

      if (currentPage !== 1) {
        setCurrentPage(1);
        return;
      }
    }

    const serverFilters: DeviceListQuery = {
      page: currentPage,
      page_size: pageSize,
    };
    if (debouncedSearch) serverFilters.search = debouncedSearch;
    if (filters.statusFilter && filters.statusFilter !== "all")
      serverFilters.status = filters.statusFilter;
    if (filters.typeFilter && filters.typeFilter !== "all")
      serverFilters.device_type = filters.typeFilter;

    let canceled = false;
    void loadDevices(serverFilters).finally(() => {
      if (!canceled) {
        setHasLoadedOnce(true);
      }
    });
    return () => {
      canceled = true;
    };
  }, [
    filterSignature,
    debouncedSearch,
    filters.statusFilter,
    filters.typeFilter,
    currentPage,
    pageSize,
    loadDevices,
  ]);

  React.useEffect(() => {
    if (batchSelection.selectionMode === "explicit") {
      if (batchSelection.selectedIds.length === 0) {
        setSelectedDeviceSnapshots((prev) =>
          Object.keys(prev).length === 0 ? prev : {},
        );
        return;
      }

      const selectedIdSet = new Set(batchSelection.selectedIds);
      setSelectedDeviceSnapshots((previous) => {
        let changed = false;
        const next: Record<number, Device> = {};

        for (const id of batchSelection.selectedIds) {
          if (previous[id]) {
            next[id] = previous[id];
          }
        }

        for (const device of devices) {
          if (selectedIdSet.has(device.id)) {
            if (next[device.id] !== device) {
              next[device.id] = device;
              changed = true;
            }
          }
        }

        if (!changed) {
          const prevKeys = Object.keys(previous);
          const nextKeys = Object.keys(next);
          if (prevKeys.length !== nextKeys.length) {
            changed = true;
          }
        }

        return changed ? next : previous;
      });
    }
  }, [batchSelection.selectionMode, batchSelection.selectedIds, devices]);

  // 获取统计数据（独立于分页）
  const loadStats = React.useCallback(async () => {
    try {
      const stats = await fetchDeviceStats();
      setSummary({
        totalAlerts: Number(stats.total_alerts ?? 0),
      });
    } catch {
      // 统计获取失败不影响主功能
    }
  }, []);

  React.useEffect(() => {
    loadStats();
  }, [loadStats]);

  React.useEffect(() => {
    const timer = window.setInterval(() => {
      loadStats();
    }, DEVICE_REFRESH_INTERVAL_MS);

    return () => {
      window.clearInterval(timer);
    };
  }, [loadStats]);

  // 分页变化处理
  const handlePageChange = (page: number) => {
    setCurrentPage(page);
  };

  // 批量删除处理
  const handleBulkDelete = async () => {
    if (batchSelection.selectedCount === 0) {
      toast.error("请先选择要删除的设备");
      return;
    }
    const targets = await resolveSelectedDevices();
    if (!targets || targets.length === 0) return;
    setBulkTargets(targets);
    setBulkDeleteModalOpen(true);
  };

  const handleBulkUpdate = async () => {
    if (batchSelection.selectedCount === 0) {
      toast.error("请先选择要更新的设备");
      return;
    }
    const targets = await resolveSelectedDevices();
    if (!targets || targets.length === 0) return;
    setBulkTargets(targets);
    setBulkUpdateModalOpen(true);
  };

  // 统一探测处理（消除 handleBulkProbe 与 handleProbeAll 的重复逻辑）
  const handleProbe = async (deviceIds: number[], label: string) => {
    if (deviceIds.length === 0) {
      toast.error("没有可探测的设备");
      return;
    }

    setBulkProbing(true);
    try {
      const result = await batchProbeDevices(deviceIds, {
        updateStatus: canPersistProbeStatus,
      });
      const summary = summarizeBatchProbe(
        result,
        new Map(devices.map((d) => [d.id, d.name])),
        PROBE_TOAST_MAX_FAILURES,
      );

      const lines = [
        `${label}完成`,
        `探测设备: ${result.probed}台`,
        `ICMP在线: ${summary.onlineCount}台`,
        `SNMP成功: ${summary.snmpSuccessCount}台`,
      ];
      if (summary.missingCount > 0) {
        lines.push(`未返回结果: ${summary.missingCount}台`);
      }
      const hasFailures = summary.failures.length > 0;
      if (hasFailures) {
        lines.push("失败明细:");
        summary.failures.forEach((item) =>
          lines.push(`· ${item.name}: ${item.reason}`),
        );
        if (summary.hiddenFailureCount > 0) {
          lines.push(`· 另有 ${summary.hiddenFailureCount} 台失败，请看列表状态列`);
        }
      }

      // 有失败时用普通 toast 而非成功态，且停留更久以便阅读明细
      if (hasFailures) {
        toast(lines.join("\n"), { duration: 8000, icon: "⚠️" });
      } else {
        toast.success(lines.join("\n"), { duration: 5000 });
      }

      if (canPersistProbeStatus) {
        await loadDevices();
        loadStats();
      }
      if (label === "批量探测") {
        batchSelection.clearSelection();
        setSelectedDeviceSnapshots({});
      }
    } catch (err) {
      const message = err instanceof Error ? err.message : "批量探测失败";
      toast.error(message);
    } finally {
      setBulkProbing(false);
    }
  };

  const handleBulkProbe = async () => {
    if (batchSelection.selectedCount === 0) {
      toast.error("请先选择要探测的设备");
      return;
    }
    const targets = await resolveSelectedDevices();
    if (!targets || targets.length === 0) return;
    setBulkTargets(targets);
    await handleProbe(targets.map((d) => d.id), "批量探测");
  };

  const handleProbeAll = () => handleProbe(devices.map((d) => d.id), "探测");

  const confirmBulkDelete = async () => {
    const ids = bulkTargets.map((d) => d.id);
    if (ids.length === 0) return;

    setBulkDeleting(true);
    try {
      const result = await batchDeleteDevices(ids);
      if (result.success) {
        toast.success(result.message);
      } else {
        const failedPreview = result.failed_items
          ? result.failed_items
              .slice(0, 3)
              .map((item) => `#${item.device_id}`)
              .join("，")
          : "";
        const suffix = failedPreview
          ? `\n失败设备（部分）：${failedPreview}${result.failed_items && result.failed_items.length > 3 ? "…" : ""}`
          : "";
        toast.error(`${result.message}${suffix}`);
      }

      const targetIdSet = new Set(ids);
      const isAllFiltered = batchSelection.selectionMode === "all_filtered";
      const currentPageDeletedCount = devices.filter((d) => targetIdSet.has(d.id)).length;
      if (
        currentPage > 1 &&
        (isAllFiltered || currentPageDeletedCount >= devices.length)
      ) {
        setCurrentPage((prev) => Math.max(1, prev - 1));
      }

      // 即使部分失败也要刷新数据：后端可能已删除部分设备
      batchSelection.clearSelection();
      setSelectedDeviceSnapshots({});
      invalidateDeviceDependentCaches();
      await loadDevices();
      loadStats();
      setBulkDeleteModalOpen(false);
    } catch (err) {
      const message = err instanceof Error ? err.message : "批量删除失败";
      toast.error(message);
      throw err;
    } finally {
      setBulkDeleting(false);
    }
  };

  const confirmBulkUpdate = async (updates: Partial<Device>) => {
    const ids = bulkTargets.map((d) => d.id);
    if (ids.length === 0) return;

    if (Object.keys(updates).length === 0) {
      toast.error("请至少填写一个要更新的字段值");
      return;
    }

    setBulkUpdating(true);
    try {
      const result = await bulkUpdateDevices({
        device_ids: ids,
        updates,
      });

      const succeeded = Number(result.processed_count ?? 0);
      const failed = Number(result.failed_count ?? 0);
      const total = succeeded + failed;

      const errorPreview = (result.errors ?? [])
        .slice(0, 3)
        .map((item) => {
          const idPart =
            typeof item.device_id === "number" ? `#${item.device_id}` : "";
          const namePart =
            typeof item.device_name === "string" && item.device_name.trim()
              ? item.device_name.trim()
              : "";
          const label =
            namePart && idPart ? `${namePart}（${idPart}）` : namePart || idPart;
          return label ? `${label}：${item.error}` : item.error;
        });

      const countsLine =
        total > 0 ? `\n成功：${succeeded} 台\n失败：${failed} 台` : "";
      const errorSuffix =
        errorPreview.length > 0
          ? `\n失败原因（部分）：\n${errorPreview.join("\n")}${(result.errors ?? []).length > 3 ? "\n…" : ""}`
          : "";

      const toastMessage = `${result.message}${countsLine}${failed > 0 ? errorSuffix : ""}`;

      if (result.success) {
        toast.success(toastMessage, { duration: 6000 });
      } else {
        toast.error(toastMessage, { duration: 8000 });
      }

      // 仅当至少有一台设备更新成功时，自动关闭弹窗并清空选择；否则保留现场便于用户修正后重试
      if (succeeded > 0) {
        batchSelection.clearSelection();
        setSelectedDeviceSnapshots({});
        setBulkUpdateModalOpen(false);
        await loadDevices();
        loadStats();
      }
    } catch (error) {
      const message = error instanceof Error ? error.message : "批量更新失败";
      toast.error(message);
      throw error;
    } finally {
      setBulkUpdating(false);
    }
  };

  // 设备操作处理函数
  const handleViewDevice = async (device: Device) => {
    setEditFocusSection(undefined);
    setReturnToMonitoringDeviceId(null);
    setViewModalOpen(true);
    setViewModalLoading(true);
    try {
      const latest = await fetchDevice(device.id);
      setViewingDevice(latest ?? device);
    } catch (error) {
      console.error("查看设备详情失败:", error);
      setViewingDevice(device);
    } finally {
      setViewModalLoading(false);
    }
  };

  const handleEditDevice = async (device: Device) => {
    setEditFocusSection(undefined);
    setReturnToMonitoringDeviceId(null);
    setEditModalOpen(true);
    setEditModalLoading(true);
    try {
      const latest = await fetchDevice(device.id);
      setEditingDevice(latest ?? device);
    } catch (error) {
      console.error("加载设备编辑数据失败:", error);
      setEditingDevice(device);
    } finally {
      setEditModalLoading(false);
    }
  };

  const handleUpdateDevice = async (
    deviceId: number,
    payload: DevicePayload,
  ) => {
    try {
      setEditModalLoading(true);
      await updateDeviceApi(deviceId, payload);
      invalidateDeviceDependentCaches();
      queryClient.invalidateQueries({ queryKey: ["monitoring-host-detail", deviceId] });
      queryClient.invalidateQueries({ queryKey: ["monitoring-hosts"] });
      queryClient.invalidateQueries({ queryKey: ["monitoring-topn"] });
      queryClient.invalidateQueries({ queryKey: ["monitoring-v2"] });
      await loadDevices();
      loadStats();
      toast.success("设备更新成功");
    } catch (error) {
      const message = error instanceof Error ? error.message : "更新设备失败";
      setError(message);
      console.error("更新设备失败:", error);
      toast.error(message);
      throw error;
    } finally {
      setEditModalLoading(false);
    }
  };

  const handleDeleteDevice = (device: Device) => {
    setDeviceToDelete(device);
    setDeleteModalOpen(true);
  };

  const confirmDelete = async () => {
    if (!deviceToDelete) return;

    try {
      await removeDevice(deviceToDelete.id);
      invalidateDeviceDependentCaches();
      setDeviceToDelete(null);
      loadStats();
      toast.success("设备删除成功");
    } catch (err) {
      const message = err instanceof Error ? err.message : "删除设备失败";
      toast.error(message);
      throw err;
    }
  };

  const handleAddDevice = () => {
    setAddModalOpen(true);
  };

  const handleBulkImport = () => {
    setImportModalOpen(true);
  };

  const handleDownloadTemplate = () => {
    const BOM = "\uFEFF"; // UTF-8 BOM - 让 Excel 正确识别 UTF-8 编码
    const csvContent =
      BOM +
      [IMPORT_TEMPLATE_HEADERS.join(","), IMPORT_TEMPLATE_EXAMPLE_ROW.join(",")].join(
        "\r\n",
      );

    const blob = new Blob([csvContent], { type: "text/csv;charset=utf-8;" });
    const link = document.createElement("a");
    link.href = URL.createObjectURL(blob);
    link.download = "设备导入模板.csv";
    link.click();
  };

  // 表格列定义（使用 useMemo 避免每次渲染重建）
  const columns: Column<Device>[] = useMemo(() => [
    {
      key: "name",
      title: "设备名称",
      width: "200px",
      render: (_, record) => (
        <div className="flex items-center gap-1.5">
          <div className="flex-shrink-0 w-6 h-6 rounded-md bg-muted/60 dark:bg-muted flex items-center justify-center">
            <DeviceIcon
              type={record.device_type}
              className="h-4 w-4 text-muted-foreground dark:text-foreground/90"
            />
          </div>
          <div>
            <div className="font-medium text-foreground leading-tight">
              {record.name}
            </div>
            <div className="text-xs text-muted-foreground leading-tight">
              {record.ip}
            </div>
          </div>
        </div>
      ),
    },
    {
      key: "device_type",
      title: "设备类型",
      width: "120px",
      render: (value) =>
        isDeviceType(value) ? getDeviceTypeLabel(value) : "-",
    },
    {
      key: "topology_role",
      title: "拓扑角色",
      width: "110px",
      render: (_, record) => {
        const normalizedRole =
          record.topology_role_manual && normalizeTopologyRole(record.topology_role);
        if (normalizedRole) {
          return (
            <span
              className="inline-flex items-center px-2 py-0.5 rounded-md text-xs font-medium border border-primary/25 bg-primary/10 text-primary dark:border-primary/40 dark:bg-primary/20 dark:text-primary"
              title="手动指定的拓扑角色"
            >
              {getTopologyRoleLabel(normalizedRole)}
            </span>
          );
        }
        return (
          <span
            className="text-xs text-muted-foreground"
            title="未手动指定，由拓扑按类型/名称/链路自动识别"
          >
            自动
          </span>
        );
      },
    },
    {
      key: "status",
      title: "状态",
      width: "140px",
      render: (_, record) => (
        <div className="flex items-center gap-1.5">
          {/* 主状态 */}
          {isDeviceStatus(record.status) ? (
            <StatusBadge status={record.status} />
          ) : (
            <span className="text-muted-foreground">未知</span>
          )}
          {/* 探测状态指示器 */}
          {(record.icmp_status || record.snmp_status) && (
            <div className="flex items-center gap-1 text-xs leading-none">
              {/* ICMP状态 */}
              <span
                className={`inline-flex items-center px-1 py-0.5 rounded ${
                  record.icmp_status === "online"
                    ? "bg-green-100 text-green-700 dark:bg-green-900/30 dark:text-green-400"
                    : "bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-400"
                }`}
                title={`ICMP: ${record.icmp_status === "online" ? "在线" : "离线"}${record.response_time ? ` (${record.response_time.toFixed(1)}ms)` : ""}`}
              >
                ICMP
              </span>
              {/* SNMP状态 */}
              <span
                className={`inline-flex items-center px-1 py-0.5 rounded ${
                  record.snmp_status === "success"
                    ? "bg-green-100 text-green-700 dark:bg-green-900/30 dark:text-green-400"
                    : record.snmp_status === "not_configured"
                      ? "bg-muted/60 text-muted-foreground dark:bg-muted dark:text-muted-foreground"
                      : "bg-yellow-100 text-yellow-700 dark:bg-yellow-900/30 dark:text-yellow-400"
                }`}
                title={`SNMP: ${
                  record.snmp_status === "success"
                    ? "成功"
                    : record.snmp_status === "not_configured"
                      ? "未配置"
                      : "失败"
                }`}
              >
                SNMP
              </span>
            </div>
          )}
        </div>
      ),
    },
    {
      key: "location",
      title: "位置",
      width: "150px",
    },
    {
      key: "cpu_usage",
      title: "CPU使用率",
      width: "120px",
      align: "right",
      render: (value) => (
        <span className="tabular-nums">{formatPercentage(value)}</span>
      ),
    },
    {
      key: "memory_usage",
      title: "内存使用率",
      width: "120px",
      align: "right",
      render: (value) => (
        <span className="tabular-nums">{formatPercentage(value)}</span>
      ),
    },
    {
      key: "alert_count",
      title: "告警数",
      width: "80px",
      align: "right",
      render: (value) => {
        const count = toAlertCount(value);
        return (
          <Badge
            variant={count > 0 ? "error" : "secondary"}
            size="sm"
            className="tabular-nums"
          >
            {count}
          </Badge>
        );
      },
    },
    {
      key: "actions",
      title: "操作",
      width: "160px",
      render: (_, record) => (
        <div className="flex items-center gap-0.5 whitespace-nowrap">
          <DeviceProbeButton
            deviceId={record.id}
            deviceName={record.name}
            size="sm"
            variant="ghost"
            hideLabel
            updateStatus={canPersistProbeStatus}
            onProbeComplete={() => {
              if (canPersistProbeStatus) {
                // 探测完成后刷新设备列表和统计以显示最新状态
                loadDevices();
                loadStats();
              }
            }}
          />
          <Button
            size="sm"
            variant="ghost"
            onClick={() => handleViewDevice(record)}
            aria-label={`查看设备 ${record.name}`}
            title="查看"
            className="px-2"
          >
            <Eye className="h-4 w-4" />
          </Button>
          <Button
            size="sm"
            variant="ghost"
            onClick={() => handleEditDevice(record)}
            disabled={!canUpdateDevice}
            aria-label={`编辑设备 ${record.name}`}
            title={canUpdateDevice ? "编辑" : "需要设备更新权限"}
            className="px-2"
          >
            <Edit className="h-4 w-4" />
          </Button>
          <DeleteIconButton
            onClick={() => handleDeleteDevice(record)}
            disabled={!canDeleteDevice}
            aria-label={`删除设备 ${record.name}`}
            title={canDeleteDevice ? "删除" : "需要设备删除权限"}
            className="px-2"
          />
        </div>
      ),
    },
  ], [canPersistProbeStatus, canUpdateDevice, canDeleteDevice, loadDevices, loadStats]);

  if (error && devices.length === 0 && hasLoadedOnce) {
    if (errorStatus === 403) {
      return (
        <AppLayout title="设备管理 - 无权限">
          <div className="text-center py-12">
            <div className="mb-6">
              <AlertTriangle className="h-16 w-16 text-yellow-500 mx-auto mb-4" />
              <h3 className="text-lg font-semibold text-foreground mb-2">
                无权限访问设备管理
              </h3>
              <p className="text-muted-foreground mb-4">
                {error || "您没有访问该页面的权限，请联系管理员开通权限。"}
              </p>
              <div className="space-x-3">
                <Button onClick={() => window.history.back()} variant="outline">
                  返回上一页
                </Button>
                <Button
                  onClick={() => {
                    setError(null);
                    loadDevices();
                  }}
                >
                  重试加载
                </Button>
              </div>
            </div>
          </div>
        </AppLayout>
      );
    }

    return (
      <AppLayout title="设备管理 - 错误">
        <div className="text-center py-12">
          <div className="mb-6">
            <AlertTriangle className="h-16 w-16 text-red-500 mx-auto mb-4" />
            <h3 className="text-lg font-semibold text-foreground mb-2">
              无法加载设备数据
            </h3>
            <p className="text-muted-foreground mb-4">{error}</p>
            <div className="space-x-3">
              <Button
                onClick={() => window.location.reload()}
                variant="outline"
              >
                刷新页面
              </Button>
              <Button
                onClick={() => {
                  setError(null);
                  loadDevices();
                }}
              >
                重试加载
              </Button>
            </div>
          </div>
          <div className="text-sm text-muted-foreground">
            <p>可能的原因：</p>
            <ul className="mt-2 text-left inline-block">
              <li>
                • 后端服务未启动 (检查 {DEFAULT_API_BASE_URL}/api/v1)
              </li>
              <li>• 网络连接问题</li>
              <li>• 数据库连接失败</li>
            </ul>
          </div>
        </div>
      </AppLayout>
    );
  }

  const isInitialLoading = !hasLoadedOnce;
  const isRefreshing = loading && hasLoadedOnce;

  return (
    <AppLayout title="设备管理" alertCount={summary.totalAlerts}>
      <div className="flex flex-col gap-4 h-full min-h-0">
        {/* 筛选和搜索 */}
        <Card className="flex-1 flex flex-col overflow-hidden min-h-0">
          <CardHeader className="pb-0">
            <div className="flex flex-wrap items-center gap-3">
              <CardTitle>设备列表</CardTitle>
              {isRefreshing && (
                <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                  <Activity className="h-4 w-4 animate-spin" />
                  <span>刷新中</span>
                </div>
              )}
            </div>
          </CardHeader>
          <CardContent className="flex flex-1 flex-col gap-3 overflow-hidden pt-0 min-h-0">
            <CompactPageToolbar
              testIdPrefix="devices-toolbar"
              search={{
                value: filters.searchQuery,
                placeholder: "搜索设备名称、IP或位置...",
                ariaLabel: "搜索设备",
                onChange: (value) => updateFilter("searchQuery", value),
              }}
              filters={
                <div className="flex flex-wrap items-center gap-2">
                  <Select
                    value={filters.statusFilter}
                    onValueChange={(value) => updateFilter("statusFilter", value)}
                  >
                    <SelectTrigger
                      className="h-9 w-auto gap-2 text-sm"
                      aria-label="设备状态筛选"
                    >
                      <SelectValue placeholder="状态" />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="all">状态</SelectItem>
                      <SelectItem value="online">在线</SelectItem>
                      <SelectItem value="offline">离线</SelectItem>
                      <SelectItem value="warning">告警</SelectItem>
                      <SelectItem value="maintenance">维护</SelectItem>
                    </SelectContent>
                  </Select>
                  <Select
                    value={filters.typeFilter}
                    onValueChange={(value) => updateFilter("typeFilter", value)}
                  >
                    <SelectTrigger
                      className="h-9 w-auto gap-2 text-sm"
                      aria-label="设备类型筛选"
                    >
                      <SelectValue placeholder="类型" />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="all">类型</SelectItem>
                      {DEVICE_TYPE_OPTIONS.map((option) => (
                        <SelectItem key={option.value} value={option.value}>
                          {option.label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              }
              secondaryActions={[
                {
                  key: "probe-current-page",
                  label: "探测",
                  icon: bulkProbing ? (
                    <Activity className="h-4 w-4 animate-spin" />
                  ) : (
                    <Activity className="h-4 w-4" />
                  ),
                  variant: "outline",
                  disabled: bulkProbing || devices.length === 0,
                  onClick: handleProbeAll,
                },
                {
                  key: "download-template",
                  label: "下载模板",
                  icon: <Download className="h-4 w-4" />,
                  variant: "outline",
                  onClick: handleDownloadTemplate,
                },
                {
                  key: "manage-groups",
                  label: "分组管理",
                  icon: <FolderTree className="h-4 w-4" />,
                  variant: "outline",
                  onClick: () => setGroupModalOpen(true),
                },
                {
                  key: "bulk-import",
                  label: "批量导入",
                  icon: <Upload className="h-4 w-4" />,
                  variant: "outline",
                  disabled: !canCreateDevice,
                  onClick: handleBulkImport,
                },
              ]}
              primaryActions={[
                {
                  key: "add-device",
                  label: "添加设备",
                  icon: <Plus className="h-4 w-4" />,
                  disabled: !canCreateDevice,
                  onClick: handleAddDevice,
                },
              ]}
            />

            {error && devices.length > 0 && (
              <div className="flex flex-wrap items-center gap-2 rounded-lg border border-border/50 bg-red-50/60 p-3 dark:bg-red-900/15">
                <span className="text-sm text-red-700 dark:text-red-300">
                  发生错误：{error}
                </span>
                <Button
                  variant="outline"
                  onClick={() => {
                    setError(null);
                    loadDevices();
                  }}
                >
                  重试
                </Button>
              </div>
            )}

            {/* 设备表格 */}
            <div className="flex-1 overflow-y-auto min-h-0">
              <Table
                columns={columns}
                data={devices}
                emptyContent={(
                  <div className="text-center py-6">
                    <Server className="h-9 w-9 text-muted-foreground/80 mx-auto mb-2" />
                    <h3 className="text-base font-semibold text-foreground mb-2">
                      暂无设备数据
                    </h3>
                    <p className="text-sm leading-tight text-muted-foreground">
                      {debouncedSearch ||
                      filters.statusFilter !== "all" ||
                      filters.typeFilter !== "all"
                        ? "当前筛选条件下没有找到匹配的设备，请尝试调整筛选条件。"
                        : "系统中还没有添加任何设备,点击上方「添加设备」按钮开始管理您的网络设备。"}
                    </p>
                    {isRefreshing && (
                      <div className="mt-3 flex items-center justify-center gap-1.5 text-xs text-muted-foreground">
                        <Activity className="h-3.5 w-3.5 animate-spin" />
                        <span>正在刷新...</span>
                      </div>
                    )}
                  </div>
                )}
                loading={isInitialLoading}
                rowKey="id"
                size="default"
                className="border-0"
                rowSelection={batchSelection.rowSelection}
                pagination={{
                  current: currentPage,
                  pageSize: pageSize,
                  total: total,
                  onChange: (page) => handlePageChange(page),
                  onPageSizeChange: (nextPageSize) => {
                    // 切换每页条数后回到第 1 页，与全站行为保持一致
                    setPageSize(nextPageSize);
                    setCurrentPage(1);
                  },
                }}
              />
            </div>
          </CardContent>
        </Card>

        {/* 底部悬浮批量操作栏 */}
        <FloatingBatchActionBar
          selectedCount={batchSelection.selectedCount}
          selectionMode={batchSelection.selectionMode}
          totalCount={total}
          isAllCurrentPageSelected={batchSelection.isAllCurrentPageSelected}
          onSelectCurrentPage={batchSelection.selectCurrentPage}
          onSelectAllFiltered={batchSelection.selectAllFiltered}
          onInvertCurrentPage={batchSelection.invertCurrentPage}
          onClearSelection={() => {
            batchSelection.clearSelection();
            setSelectedDeviceSnapshots({});
          }}
          onDelete={canDeleteDevice ? handleBulkDelete : undefined}
          showDelete={canDeleteDevice}
          isDeleting={bulkDeleting}
          extraActions={[
            {
              key: "bulk-update",
              label: "批量更新",
              disabled: bulkUpdating || !canUpdateDevice,
              onClick: handleBulkUpdate,
            },
            {
              key: "bulk-probe",
              label: "批量探测",
              disabled: bulkProbing,
              onClick: handleBulkProbe,
            },
          ]}
        />

        {/* 删除确认对话框 */}
        <ConfirmModal
          isOpen={deleteModalOpen}
          onClose={() => {
            setDeleteModalOpen(false);
            setDeviceToDelete(null);
          }}
          onConfirm={confirmDelete}
          title="删除设备"
          description={`确定要删除设备 "${deviceToDelete?.name}" 吗？此操作不可撤销。${singleDeleteNotice}`}
          confirmText="删除"
          cancelText="取消"
          variant="destructive"
        />

        {/* 批量删除确认对话框 */}
        <BatchDeleteConfirmModal
          isOpen={bulkDeleteModalOpen}
          onClose={() => setBulkDeleteModalOpen(false)}
          onConfirm={confirmBulkDelete}
          isDeleting={bulkDeleting}
          count={bulkTargets.length}
          isAllFiltered={batchSelection.selectionMode === "all_filtered"}
          title="批量删除设备"
          description={`确定要删除选中的 ${bulkTargets.length} 台设备吗？此操作不可撤销。${bulkDeleteNotice}`}
          entityLabel="台设备"
        />

        <BulkDeviceUpdate
          isOpen={bulkUpdateModalOpen}
          onClose={() => setBulkUpdateModalOpen(false)}
          selectedDevices={bulkTargets}
          onBulkUpdate={confirmBulkUpdate}
          isProcessing={bulkUpdating}
        />

        <DeviceDetailsModal
          isOpen={viewModalOpen}
          onClose={() => {
            setViewModalOpen(false);
            setViewingDevice(null);
            setEditFocusSection(undefined);
            setReturnToMonitoringDeviceId(null);
            clearDeepLinkUrl();
          }}
          device={viewingDevice}
          loading={viewModalLoading}
          updateStatus={canPersistProbeStatus}
          canResetHostKey={canUpdateDevice}
          returnToMonitoringHref={
            returnToMonitoringDeviceId
              ? buildMonitoringHostDrawerHref(returnToMonitoringDeviceId)
              : undefined
          }
        />

        <EditDeviceModal
          isOpen={editModalOpen}
          onClose={() => {
            setEditModalOpen(false);
            setEditingDevice(null);
            setEditFocusSection(undefined);
            setReturnToMonitoringDeviceId(null);
            clearDeepLinkUrl();
          }}
          device={editingDevice}
          loading={editModalLoading}
          focusSection={editFocusSection}
          returnToMonitoringHref={
            returnToMonitoringDeviceId
              ? buildMonitoringHostDrawerHref(returnToMonitoringDeviceId)
              : undefined
          }
          onReturnToMonitoring={
            returnToMonitoringDeviceId
              ? () => router.push(buildMonitoringHostDrawerHref(returnToMonitoringDeviceId))
              : undefined
          }
          onSubmit={handleUpdateDevice}
        />

        {/* 添加设备模态框 */}
        <AddDeviceModal
          isOpen={addModalOpen}
          onClose={() => setAddModalOpen(false)}
          onSubmit={async (data) => {
            await addDevice(data);
            loadStats();
          }}
          loading={loading}
        />

        {/* 批量导入模态框 */}
        <BulkDeviceImport
          isOpen={importModalOpen}
          onClose={() => setImportModalOpen(false)}
          onImport={async (data) => {
            const result = await importDevices(data);
            if (result.success && result.imported_count > 0) {
              loadStats();
            }
            return result;
          }}
        />

        {groupModalOpen && (
          <DeviceGroupModal
            isOpen={groupModalOpen}
            onClose={() => setGroupModalOpen(false)}
            canCreate={canCreateDevice}
            canUpdate={canUpdateDevice}
            canDelete={canDeleteDevice}
            onMutated={() => {
              void loadDevices();
              void loadStats();
            }}
          />
        )}
      </div>
    </AppLayout>
  );
};
