import { useState, useCallback, useEffect } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'react-hot-toast'
import { backupApi } from '../api/backup.api'
import type {
  BackupConfig,
  BackupManagementResponse,
  CleanupExpiredBackupsResponse,
  CreateBackupRequest,
  RestoreBackupRequest,
  RestoreBackupResponse,
  ValidateBackupResponse,
} from '../types/backup.types'

const DEFAULT_BACKUP_CONFIG: BackupConfig = {
  autoBackupEnabled: false,
  backupFrequency: 'daily',
  backupTime: '02:00',
  retentionDays: 30,
  backupPath: '/data/backups',
  includeDevices: true,
  includeDatabase: true,
  includeFiles: false,
  compressBackup: true,
}

function normalizeBackupConfig(serverConfig: BackupConfig): BackupConfig {
  return {
    ...DEFAULT_BACKUP_CONFIG,
    ...serverConfig,
    includeDevices: serverConfig.includeDevices ?? true,
    includeDatabase: serverConfig.includeDatabase ?? true,
    includeFiles: serverConfig.includeFiles ?? false,
    compressBackup: serverConfig.compressBackup ?? true,
  }
}

function formatRestoreSuccessMessage(response: RestoreBackupResponse): string {
  const summary = response.summary
  if (!summary) {
    return response.message || '备份恢复完成'
  }

  const parts: string[] = []
  if (summary.restoredSettings > 0) {
    parts.push(`系统配置 ${summary.restoredSettings} 项`)
  }
  if (summary.restoredGroups > 0) {
    parts.push(`分组 ${summary.restoredGroups} 个`)
  }
  if (summary.createdDevices > 0 || summary.updatedDevices > 0) {
    parts.push(`设备新增 ${summary.createdDevices} / 更新 ${summary.updatedDevices} 台`)
  }
  if (summary.restoredConfigFiles > 0) {
    parts.push(`配置文件 ${summary.restoredConfigFiles} 份`)
  }

  if (parts.length === 0) {
    return response.message || '备份恢复完成'
  }
  return `备份恢复完成：${parts.join('，')}`
}

function notifyRestoreOutcome(response: RestoreBackupResponse): void {
  toast.success(formatRestoreSuccessMessage(response))

  const summary = response.summary
  if (!summary) return

  const warnings = [...(summary.warnings ?? [])]
  if (summary.credentialsSkipped > 0 && warnings.length === 0) {
    warnings.push(`有 ${summary.credentialsSkipped} 台设备凭据因密钥不一致已跳过覆盖`)
  }

  if (warnings.length > 0) {
    const warningText = warnings.join('；')
    const toastFn: unknown = toast
    if (typeof toastFn === 'function') {
      ;(toastFn as (message: string, options?: { icon?: string; duration?: number }) => void)(
        warningText,
        { icon: '⚠️', duration: 6000 }
      )
    } else {
      toast.error(warningText)
    }
  }
}

/**
 * 备份管理 Hook
 * 管理备份配置、历史记录、创建、恢复、校验、清理、删除与下载等操作
 */
export function useBackupManagement() {
  const queryClient = useQueryClient()

  const { data, isLoading, error } = useQuery<BackupManagementResponse>({
    queryKey: ['backupManagement'],
    queryFn: backupApi.getBackupManagement,
    staleTime: 1000 * 60 * 5,
  })

  const [config, setConfig] = useState<BackupConfig>(DEFAULT_BACKUP_CONFIG)
  const [isDirty, setIsDirty] = useState(false)
  const [downloadingId, setDownloadingId] = useState<string | null>(null)
  const [validatingId, setValidatingId] = useState<string | null>(null)

  useEffect(() => {
    if (data?.config) {
      setConfig(normalizeBackupConfig(data.config))
      setIsDirty(false)
    }
  }, [data])

  const updateConfig = useCallback(<K extends keyof BackupConfig>(field: K, value: BackupConfig[K]) => {
    setConfig((prev) => ({ ...prev, [field]: value }))
    setIsDirty(true)
  }, [])

  const saveMutation = useMutation({
    mutationFn: () => backupApi.saveAll(config),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['backupManagement'] })
      setIsDirty(false)
    },
  })

  const createBackupMutation = useMutation({
    mutationFn: (request: CreateBackupRequest) => backupApi.createBackup(request),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['backupManagement'] })
    },
  })

  const restoreBackupMutation = useMutation({
    mutationFn: (request: RestoreBackupRequest) => backupApi.restoreBackup(request),
    onSuccess: (response) => {
      queryClient.invalidateQueries({ queryKey: ['backupManagement'] })
      queryClient.invalidateQueries({ queryKey: ['devices'] })
      queryClient.invalidateQueries({ queryKey: ['device-groups'] })
      queryClient.invalidateQueries({ queryKey: ['monitoring-devices'] })
      notifyRestoreOutcome(response)
    },
  })

  const deleteBackupMutation = useMutation({
    mutationFn: (backupId: string) => backupApi.deleteBackup(backupId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['backupManagement'] })
    },
  })

  const cleanupExpiredMutation = useMutation({
    mutationFn: () => backupApi.cleanupExpiredBackups(),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['backupManagement'] })
    },
  })

  const saveAll = useCallback(async () => {
    await saveMutation.mutateAsync()
  }, [saveMutation])

  const resetAll = useCallback(() => {
    if (data?.config) {
      setConfig(normalizeBackupConfig(data.config))
      setIsDirty(false)
    }
  }, [data])

  const createBackup = useCallback(
    async (request: CreateBackupRequest) => {
      return createBackupMutation.mutateAsync(request)
    },
    [createBackupMutation]
  )

  const restoreBackup = useCallback(
    async (request: RestoreBackupRequest): Promise<RestoreBackupResponse> => {
      return restoreBackupMutation.mutateAsync(request)
    },
    [restoreBackupMutation]
  )

  const deleteBackup = useCallback(
    async (backupId: string) => {
      await deleteBackupMutation.mutateAsync(backupId)
    },
    [deleteBackupMutation]
  )

  const downloadBackup = useCallback(async (backupId: string, fileName: string) => {
    setDownloadingId(backupId)
    try {
      await backupApi.downloadBackup(backupId, fileName)
    } finally {
      setDownloadingId((current) => (current === backupId ? null : current))
    }
  }, [])

  const validateBackup = useCallback(async (backupId: string): Promise<ValidateBackupResponse> => {
    setValidatingId(backupId)
    try {
      return await backupApi.validateBackup(backupId)
    } finally {
      setValidatingId((current) => (current === backupId ? null : current))
    }
  }, [])

  const cleanupExpired = useCallback(async (): Promise<CleanupExpiredBackupsResponse> => {
    return cleanupExpiredMutation.mutateAsync()
  }, [cleanupExpiredMutation])

  return {
    config,
    backups: data?.backups || [],
    totalCount: data?.totalCount || 0,
    diskUsage: data?.diskUsage || { used: 0, total: 0, percentage: 0 },

    isLoading,
    isSaving: saveMutation.isPending,
    isCreating: createBackupMutation.isPending,
    isRestoring: restoreBackupMutation.isPending,
    isDeleting: deleteBackupMutation.isPending,
    isCleaning: cleanupExpiredMutation.isPending,
    downloadingId,
    validatingId,
    isDirty,
    error,

    updateConfig,

    saveAll,
    resetAll,
    createBackup,
    restoreBackup,
    deleteBackup,
    downloadBackup,
    validateBackup,
    cleanupExpired,
  }
}
