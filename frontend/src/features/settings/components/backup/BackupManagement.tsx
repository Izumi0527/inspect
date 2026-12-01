'use client'

import { useCallback } from 'react'
import { useBackupManagement } from '../../hooks/useBackupManagement'
import { BackupConfigSection } from './BackupConfigSection'
import { BackupHistorySection } from './BackupHistorySection'
import { Skeleton } from '@/components/ui/skeleton'
import { AlertCircle } from 'lucide-react'
import { toast } from 'react-hot-toast'
import { useSettingsTabCapabilities } from '@/features/settings/hooks/useSettingsTabCapabilities'
import type { CreateBackupRequest, RestoreBackupRequest } from '@/features/settings/types/backup.types'

export function BackupManagement() {
  const {
    config,
    backups,
    totalCount,
    diskUsage,
    isLoading,
    isSaving,
    isCreating,
    isRestoring,
    isDeleting,
    isCleaning = false,
    downloadingId = null,
    validatingId = null,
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
  } = useBackupManagement()

  const handleSave = useCallback(async () => {
    try {
      await saveAll()
      toast.success('保存成功！备份配置已更新')
    } catch (err) {
      toast.error('保存失败：' + (err as Error).message)
    }
  }, [saveAll])

  const handleReset = useCallback(() => {
    resetAll()
    toast.success('已重置为服务器配置')
  }, [resetAll])

  useSettingsTabCapabilities('backup', {
    dirty: isDirty,
    saving: isSaving,
    blockLeave: Boolean(isDirty || isRestoring),
  })

  const handleCreateBackup = useCallback(
    async (request: CreateBackupRequest) => {
      return createBackup(request)
    },
    [createBackup]
  )

  const handleRestoreBackup = useCallback(
    async (request: RestoreBackupRequest) => {
      return restoreBackup(request)
    },
    [restoreBackup]
  )

  if (isLoading) {
    return (
      <div className="space-y-4 p-4">
        <Skeleton className="h-96 w-full" />
        <Skeleton className="h-96 w-full" />
      </div>
    )
  }

  if (error) {
    return (
      <div className="p-6">
        <div className="bg-destructive/10 border border-destructive/30 rounded-lg p-6 flex items-start space-x-4">
          <AlertCircle className="w-6 h-6 text-destructive flex-shrink-0 mt-0.5" />
          <div>
            <h3 className="text-lg font-semibold text-foreground mb-2">
              加载配置失败
            </h3>
            <p className="text-sm text-muted-foreground">
              {(error as Error).message || '无法连接到服务器，请检查网络连接或稍后重试'}
            </p>
          </div>
        </div>
      </div>
    )
  }

  return (
    <div className="p-4">
      <div className="grid grid-cols-1 gap-4 xl:grid-cols-[minmax(0,1fr)_minmax(0,1.4fr)] xl:items-start">
        <BackupConfigSection
          data={config}
          onChange={updateConfig}
          actions={{
            isDirty: isDirty && !isSaving && !isRestoring,
            isSaving,
            onSave: handleSave,
            onReset: handleReset,
          }}
        />

        <BackupHistorySection
          config={config}
          backups={backups}
          totalCount={totalCount}
          diskUsage={diskUsage}
          isCreating={isCreating}
          isRestoring={isRestoring}
          isDeleting={isDeleting}
          isCleaning={isCleaning}
          downloadingId={downloadingId}
          validatingId={validatingId}
          onCreateBackup={handleCreateBackup}
          onDownloadBackup={downloadBackup}
          onValidateBackup={validateBackup}
          onRestoreBackup={handleRestoreBackup}
          onDeleteBackup={deleteBackup}
          onCleanupExpired={cleanupExpired}
        />
      </div>

      {isRestoring && (
        <div className="fixed inset-0 bg-black/50 flex items-center justify-center z-50">
          <div className="bg-card border border-border rounded-lg p-6 max-w-sm mx-4">
            <div className="flex items-center space-x-3">
              <div className="animate-spin rounded-full h-8 w-8 border-b-2 border-primary" />
              <div>
                <h3 className="text-lg font-semibold text-foreground">正在恢复备份...</h3>
                <p className="text-sm text-muted-foreground mt-1">正在恢复所选模块，请勿关闭页面</p>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
