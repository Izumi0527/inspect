'use client'

import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Badge } from '@/components/ui/badge'
import { SectionHeader } from '@/features/settings/components/shared/SectionHeader'
import { EmptyState } from '@/features/settings/components/shared/EmptyState'
import { SettingsConfirmDialog } from '@/features/settings/shell/SettingsConfirmDialog'
import { CreateBackupDialog } from './CreateBackupDialog'
import { RestoreBackupDialog } from './RestoreBackupDialog'
import { BackupContentBadges } from './BackupContentBadges'
import {
  Database,
  Download,
  RotateCcw,
  Trash2,
  Plus,
  CheckCircle,
  XCircle,
  Clock,
  AlertCircle,
  ShieldCheck,
  Sparkles,
} from 'lucide-react'
import type {
  BackupConfig,
  BackupRecord,
  CleanupExpiredBackupsResponse,
  CreateBackupRequest,
  RestoreBackupRequest,
  ValidateBackupResponse,
} from '@/features/settings/types/backup.types'
import { formatDateTimeYMDHMS } from '@/utils/formatters'
import { toast } from 'react-hot-toast'

interface Props {
  config?: BackupConfig
  backups: BackupRecord[]
  totalCount: number
  diskUsage: {
    used: number
    total: number
    percentage: number
  }
  isCreating: boolean
  isRestoring?: boolean
  isDeleting: boolean
  isCleaning?: boolean
  downloadingId?: string | null
  validatingId?: string | null
  onCreateBackup: (request: CreateBackupRequest) => Promise<unknown>
  onDownloadBackup: (backupId: string, fileName: string) => Promise<void>
  onValidateBackup?: (backupId: string) => Promise<ValidateBackupResponse>
  onRestoreBackup: (request: RestoreBackupRequest) => Promise<unknown>
  onDeleteBackup: (backupId: string) => Promise<void>
  onCleanupExpired?: () => Promise<CleanupExpiredBackupsResponse>
}

const DEFAULT_DIALOG_CONFIG = {
  includeDevices: true,
  includeFiles: false,
  includeDatabase: true,
}

function formatFileSize(bytes: number): string {
  if (bytes === 0) return '0 B'
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.floor(Math.log(bytes) / Math.log(k))
  return `${(bytes / Math.pow(k, i)).toFixed(2)} ${sizes[i]}`
}

function formatDuration(seconds: number): string {
  if (seconds < 60) return `${seconds}秒`
  const minutes = Math.floor(seconds / 60)
  const remainingSeconds = seconds % 60
  return `${minutes}分${remainingSeconds}秒`
}

function StatusBadge({ status }: { status: 'success' | 'failed' | 'in_progress' }) {
  const statusMap = {
    success: {
      icon: CheckCircle,
      label: '成功',
      className: 'bg-green-100 text-green-800 border-green-200 dark:bg-green-950/30 dark:text-green-300 dark:border-green-900/50',
    },
    failed: {
      icon: XCircle,
      label: '失败',
      className: 'bg-red-100 text-red-800 border-red-200 dark:bg-red-950/30 dark:text-red-300 dark:border-red-900/50',
    },
    in_progress: {
      icon: Clock,
      label: '进行中',
      className: 'bg-blue-100 text-blue-800 border-blue-200 dark:bg-blue-950/30 dark:text-blue-300 dark:border-blue-900/50',
    },
  }

  const current = statusMap[status] || {
    icon: AlertCircle,
    label: status || '未知',
    className: 'bg-muted text-foreground border-border',
  }
  const { icon: Icon, label, className } = current

  return (
    <Badge variant="outline" className={className}>
      <Icon className="w-3 h-3 mr-1" />
      {label}
    </Badge>
  )
}

export function BackupHistorySection({
  config,
  backups,
  diskUsage,
  isCreating,
  isRestoring = false,
  isDeleting,
  isCleaning = false,
  downloadingId,
  validatingId,
  onCreateBackup,
  onDownloadBackup,
  onValidateBackup,
  onRestoreBackup,
  onDeleteBackup,
  onCleanupExpired,
}: Props) {
  const [createDialogOpen, setCreateDialogOpen] = useState(false)
  const [restoreTarget, setRestoreTarget] = useState<BackupRecord | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<BackupRecord | null>(null)

  const [localDownloadingId, setLocalDownloadingId] = useState<string | null>(null)
  const [localValidatingId, setLocalValidatingId] = useState<string | null>(null)
  const [localCleaning, setLocalCleaning] = useState(false)
  const [restorePending, setRestorePending] = useState(false)
  const [deletePending, setDeletePending] = useState(false)

  const activeDownloadingId = downloadingId ?? localDownloadingId
  const activeValidatingId = validatingId ?? localValidatingId
  const activeCleaning = isCleaning || localCleaning

  const handleConfirmCreate = async (request: CreateBackupRequest) => {
    try {
      await onCreateBackup(request)
      toast.success('备份创建成功！')
      setCreateDialogOpen(false)
    } catch (err) {
      toast.error('备份创建失败：' + (err as Error).message)
    }
  }

  const handleDownload = async (backupId: string, fileName: string) => {
    setLocalDownloadingId(backupId)
    try {
      await onDownloadBackup(backupId, fileName)
      toast.success('备份下载成功！')
    } catch (err) {
      toast.error('备份下载失败：' + (err as Error).message)
    } finally {
      setLocalDownloadingId((curr) => (curr === backupId ? null : curr))
    }
  }

  const handleValidate = async (backupId: string) => {
    if (!onValidateBackup) return
    setLocalValidatingId(backupId)
    try {
      const result = await onValidateBackup(backupId)
      if (result.valid) {
        toast.success('备份校验通过，归档与摘要完整')
      } else {
        toast.error(`备份校验异常：${result.issues.join('；') || '归档校验未通过'}`)
      }
    } catch (err) {
      toast.error('备份校验失败：' + (err as Error).message)
    } finally {
      setLocalValidatingId((curr) => (curr === backupId ? null : curr))
    }
  }

  const handleCleanup = async () => {
    if (!onCleanupExpired) return
    setLocalCleaning(true)
    try {
      const result = await onCleanupExpired()
      if (result.deletedCount > 0) {
        toast.success(`已清理 ${result.deletedCount} 个过期备份，释放 ${formatFileSize(result.freedBytes)}`)
      } else {
        toast.success('暂无需要清理的过期备份')
      }
    } catch (err) {
      toast.error('清理过期备份失败：' + (err as Error).message)
    } finally {
      setLocalCleaning(false)
    }
  }

  const handleConfirmRestore = async (request: RestoreBackupRequest) => {
    setRestorePending(true)
    try {
      await onRestoreBackup(request)
      setRestoreTarget(null)
    } catch (err) {
      toast.error('备份恢复失败：' + (err as Error).message)
    } finally {
      setRestorePending(false)
    }
  }

  const handleConfirmDelete = async () => {
    if (!deleteTarget) return
    setDeletePending(true)
    try {
      await onDeleteBackup(deleteTarget.id)
      toast.success('备份已删除')
      setDeleteTarget(null)
    } catch (err) {
      toast.error('备份删除失败：' + (err as Error).message)
    } finally {
      setDeletePending(false)
    }
  }

  return (
    <section aria-label="备份历史记录" className="rounded-lg border border-border bg-card p-4">
      <SectionHeader
        title="备份历史记录"
        icon={Database}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              variant="outline"
              onClick={() => void handleCleanup()}
              disabled={activeCleaning || !onCleanupExpired}
            >
              {activeCleaning ? (
                <>
                  <Clock className="w-4 h-4 mr-2 animate-spin" />
                  清理中...
                </>
              ) : (
                <>
                  <Sparkles className="w-4 h-4 mr-2" />
                  清理过期
                </>
              )}
            </Button>
            <Button
              type="button"
              onClick={() => setCreateDialogOpen(true)}
              disabled={isCreating}
            >
              {isCreating ? (
                <>
                  <Clock className="w-4 h-4 mr-2 animate-spin" />
                  创建中...
                </>
              ) : (
                <>
                  <Plus className="w-4 h-4 mr-2" />
                  手动备份
                </>
              )}
            </Button>
          </div>
        }
      />

      <div className="mt-4 mb-4 rounded-lg border border-border bg-muted/40 p-4">
        <div className="flex items-center justify-between mb-2">
          <span className="text-sm font-medium text-foreground/90">磁盘使用情况</span>
          <span className="text-sm text-muted-foreground">
            {formatFileSize(diskUsage.used)} / {formatFileSize(diskUsage.total)}
          </span>
        </div>
        <div className="w-full bg-muted rounded-full h-2.5">
          <div
            className={`h-2.5 rounded-full ${
              diskUsage.percentage > 90
                ? 'bg-red-600'
                : diskUsage.percentage > 70
                  ? 'bg-yellow-500'
                  : 'bg-primary'
            }`}
            style={{ width: `${Math.min(diskUsage.percentage, 100)}%` }}
          />
        </div>
        {diskUsage.percentage > 90 && (
          <div className="mt-2 flex items-center text-xs text-destructive">
            <AlertCircle className="w-4 h-4 mr-1" />
            磁盘空间不足，请及时清理旧备份
          </div>
        )}
      </div>

      {backups.length === 0 ? (
        <EmptyState title="暂无备份记录" icon={Database} />
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-sm">
            <thead>
              <tr className="border-b border-border bg-muted/40">
                <th className="px-4 py-3 text-left font-medium text-foreground/90">文件名与内容</th>
                <th className="px-4 py-3 text-left font-medium text-foreground/90">大小</th>
                <th className="px-4 py-3 text-left font-medium text-foreground/90">类型</th>
                <th className="px-4 py-3 text-left font-medium text-foreground/90">状态</th>
                <th className="px-4 py-3 text-left font-medium text-foreground/90">创建时间</th>
                <th className="px-4 py-3 text-left font-medium text-foreground/90">耗时</th>
                <th className="px-4 py-3 text-left font-medium text-foreground/90">创建者</th>
                <th className="px-4 py-3 text-right font-medium text-foreground/90">操作</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border">
              {backups.map((backup) => {
                const isRowDownloading = activeDownloadingId === backup.id
                const isRowValidating = activeValidatingId === backup.id
                const isRowDeleting = Boolean((isDeleting || deletePending) && deleteTarget?.id === backup.id)

                return (
                  <tr key={backup.id} className="hover:bg-muted/40">
                    <td className="px-4 py-3">
                      <div className="flex items-center">
                        <Database className="w-4 h-4 mr-2 shrink-0 text-muted-foreground/80" />
                        <span className="font-mono text-xs text-foreground">{backup.fileName}</span>
                      </div>
                      <BackupContentBadges record={backup} />
                      {backup.description && (
                        <div className="mt-1 text-xs text-muted-foreground">{backup.description}</div>
                      )}
                      {backup.errorMessage && (
                        <div className="mt-1 text-xs text-destructive">{backup.errorMessage}</div>
                      )}
                    </td>
                    <td className="px-4 py-3 text-muted-foreground">{formatFileSize(backup.fileSize)}</td>
                    <td className="px-4 py-3">
                      <Badge variant={backup.backupType === 'auto' ? 'secondary' : 'outline'}>
                        {backup.backupType === 'auto' ? '自动' : '手动'}
                      </Badge>
                    </td>
                    <td className="px-4 py-3">
                      <StatusBadge status={backup.status} />
                    </td>
                    <td className="px-4 py-3 text-muted-foreground">
                      {formatDateTimeYMDHMS(backup.createdAt)}
                    </td>
                    <td className="px-4 py-3 text-muted-foreground">{formatDuration(backup.duration)}</td>
                    <td className="px-4 py-3 text-muted-foreground">{backup.createdBy}</td>
                    <td className="px-4 py-3">
                      <div className="flex items-center justify-end space-x-1">
                        {backup.status === 'success' && (
                          <>
                            <Button
                              type="button"
                              variant="ghost"
                              size="sm"
                              onClick={() => void handleDownload(backup.id, backup.fileName)}
                              disabled={isRowDownloading}
                              aria-label={`下载备份 ${backup.fileName}`}
                              title="下载备份"
                            >
                              {isRowDownloading ? (
                                <Clock className="w-4 h-4 animate-spin" />
                              ) : (
                                <Download className="w-4 h-4" />
                              )}
                            </Button>
                            <Button
                              type="button"
                              variant="ghost"
                              size="sm"
                              onClick={() => void handleValidate(backup.id)}
                              disabled={isRowValidating || !onValidateBackup}
                              aria-label={`校验备份 ${backup.fileName}`}
                              title="校验备份"
                            >
                              {isRowValidating ? (
                                <Clock className="w-4 h-4 animate-spin" />
                              ) : (
                                <ShieldCheck className="w-4 h-4" />
                              )}
                            </Button>
                            <Button
                              type="button"
                              variant="ghost"
                              size="sm"
                              onClick={() => setRestoreTarget(backup)}
                              disabled={restorePending || isRestoring}
                              aria-label={`恢复备份 ${backup.fileName}`}
                              title="恢复备份"
                            >
                              <RotateCcw className="w-4 h-4" />
                            </Button>
                          </>
                        )}
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          onClick={() => setDeleteTarget(backup)}
                          disabled={isRowDeleting}
                          aria-label={`删除备份 ${backup.fileName}`}
                          title="删除备份"
                        >
                          <Trash2 className={`w-4 h-4 ${isRowDeleting ? 'animate-spin' : ''}`} />
                        </Button>
                      </div>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}

      <CreateBackupDialog
        open={createDialogOpen}
        onOpenChange={setCreateDialogOpen}
        defaultConfig={config ?? DEFAULT_DIALOG_CONFIG}
        isSubmitting={isCreating}
        onConfirm={handleConfirmCreate}
      />

      <RestoreBackupDialog
        open={Boolean(restoreTarget)}
        onOpenChange={(open) => {
          if (!open) setRestoreTarget(null)
        }}
        record={restoreTarget}
        isSubmitting={restorePending || isRestoring}
        onConfirm={handleConfirmRestore}
      />

      <SettingsConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        tone="danger"
        title="确认删除备份？"
        description={
          deleteTarget
            ? `将永久删除备份“${deleteTarget.fileName}”。\n\n此操作不可撤销，请谨慎操作。`
            : '此操作不可撤销，请谨慎操作。'
        }
        confirmText="确认删除"
        cancelText="取消"
        confirmLoading={deletePending || isDeleting}
        confirmDisabled={!deleteTarget}
        onConfirm={() => void handleConfirmDelete()}
      />
    </section>
  )
}
