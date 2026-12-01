import { API_PREFIX, authorizedDownload, getApiOrigin, httpClient } from '@/lib/api-client'
import type {
  BackupConfig,
  BackupManagementResponse,
  BackupRecord,
  BackupStats,
  CleanupExpiredBackupsResponse,
  CreateBackupRequest,
  RestoreBackupRequest,
  RestoreBackupResponse,
  UpdateBackupConfigRequest,
  ValidateBackupResponse,
} from '../types/backup.types'

/**
 * 备份管理 API
 * 提供备份配置、历史记录、创建、恢复、校验、清理、删除、下载等功能
 */
export const backupApi = {
  /**
   * 获取备份管理数据（配置 + 历史记录 + 磁盘使用情况）
   */
  getBackupManagement: async (): Promise<BackupManagementResponse> => {
    return httpClient.get<BackupManagementResponse>('/settings/backup/management')
  },

  /**
   * 获取备份配置
   */
  getBackupConfig: async (): Promise<BackupConfig> => {
    return httpClient.get<BackupConfig>('/settings/backup/config')
  },

  /**
   * 更新备份配置
   */
  updateBackupConfig: async (data: UpdateBackupConfigRequest): Promise<void> => {
    await httpClient.put('/settings/backup/config', data)
  },

  /**
   * 获取备份历史记录
   */
  getBackupHistory: async (
    page: number = 1,
    pageSize: number = 20
  ): Promise<{
    backups: BackupRecord[]
    totalCount: number
  }> => {
    const response = await httpClient.get<{
      backups: BackupRecord[]
      total_count: number
    }>('/settings/backup/history', {
      params: { page, page_size: pageSize },
    })

    return {
      backups: response.backups,
      totalCount: response.total_count,
    }
  },

  /**
   * 创建备份（手动备份）
   */
  createBackup: async (request: CreateBackupRequest): Promise<BackupRecord> => {
    const payload = {
      includeDevices: request.includeDevices,
      includeFiles: request.includeFiles,
      includeDatabase: request.includeDatabase,
      description: request.description?.trim() ? request.description.trim() : undefined,
    }

    return httpClient.post<BackupRecord>('/settings/backup/create', payload)
  },

  /**
   * 恢复备份
   */
  restoreBackup: async (request: RestoreBackupRequest): Promise<RestoreBackupResponse> => {
    const payload = {
      backupId: request.backupId,
      restoreSettings: request.restoreSettings,
      restoreDevices: request.restoreDevices,
      restoreFiles: request.restoreFiles,
    }

    return httpClient.post<RestoreBackupResponse>('/settings/backup/restore', payload)
  },

  /**
   * 校验备份完整性（SHA256 与归档条目校验）
   */
  validateBackup: async (backupId: string): Promise<ValidateBackupResponse> => {
    return httpClient.post<ValidateBackupResponse>(`/settings/backup/${backupId}/validate`)
  },

  /**
   * 清理已过期的自动清理备份
   */
  cleanupExpiredBackups: async (): Promise<CleanupExpiredBackupsResponse> => {
    return httpClient.post<CleanupExpiredBackupsResponse>('/settings/backup/cleanup')
  },

  /**
   * 删除备份
   */
  deleteBackup: async (backupId: string): Promise<void> => {
    await httpClient.delete(`/settings/backup/${backupId}`)
  },

  /**
   * 下载备份文件
   */
  downloadBackup: async (backupId: string, fileName: string): Promise<void> => {
    const response = await authorizedDownload(
      `${getApiOrigin()}${API_PREFIX}/settings/backup/${backupId}/download`
    )

    if (!response.ok) {
      throw new Error('下载备份文件失败')
    }

    const blob = await response.blob()
    const url = window.URL.createObjectURL(blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = fileName
    document.body.appendChild(anchor)
    anchor.click()
    window.URL.revokeObjectURL(url)
    document.body.removeChild(anchor)
  },

  /**
   * 获取备份统计信息
   */
  getBackupStats: async (): Promise<BackupStats> => {
    const response = await httpClient.get<{
      total_backups: number
      successful_backups: number
      failed_backups: number
      total_size: number
      last_backup_time: string | null
      last_backup_status: 'success' | 'failed' | null
    }>('/settings/backup/stats')

    return {
      totalBackups: response.total_backups,
      successfulBackups: response.successful_backups,
      failedBackups: response.failed_backups,
      totalSize: response.total_size,
      lastBackupTime: response.last_backup_time,
      lastBackupStatus: response.last_backup_status,
    }
  },

  /**
   * 批量保存所有配置（备份配置）
   */
  saveAll: async (config: BackupConfig): Promise<void> => {
    await httpClient.put('/settings/backup/config', config)
  },
}
