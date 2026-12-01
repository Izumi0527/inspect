import React from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, renderHook, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'react-hot-toast'

import { backupApi } from '@/features/settings/api/backup.api'
import { BackupConfigSection } from '@/features/settings/components/backup/BackupConfigSection'
import { BackupHistorySection } from '@/features/settings/components/backup/BackupHistorySection'
import { BackupManagement } from '@/features/settings/components/backup/BackupManagement'
import { SettingsShellProvider } from '@/features/settings/context/SettingsShellContext'
import { useBackupManagement } from '@/features/settings/hooks/useBackupManagement'
import type { BackupConfig, BackupRecord } from '@/features/settings/types/backup.types'

jest.mock('react-hot-toast', () => {
  const fn = Object.assign(jest.fn(), {
    success: jest.fn(),
    error: jest.fn(),
  })
  return {
    __esModule: true,
    default: fn,
    toast: fn,
  }
})

jest.mock('@/features/settings/api/backup.api', () => ({
  backupApi: {
    getBackupManagement: jest.fn(),
    saveAll: jest.fn(),
    createBackup: jest.fn(),
    restoreBackup: jest.fn(),
    deleteBackup: jest.fn(),
    downloadBackup: jest.fn(),
    validateBackup: jest.fn(),
    cleanupExpiredBackups: jest.fn(),
  },
}))

const mockedApi = backupApi as jest.Mocked<typeof backupApi>

const baseConfig: BackupConfig = {
  autoBackupEnabled: true,
  backupFrequency: 'daily',
  backupTime: '02:00',
  retentionDays: 30,
  backupPath: '/data/backups',
  includeDevices: true,
  includeDatabase: true,
  includeFiles: true,
  compressBackup: true,
}

const fullRecord: BackupRecord = {
  id: 'bk-1',
  fileName: 'settings_backup_20261201_120000.tar.gz',
  filePath: 'settings_backup_20261201_120000.tar.gz',
  fileSize: 20480,
  backupType: 'manual',
  status: 'success',
  createdAt: '2026-12-01T12:00:00Z',
  createdBy: 'admin',
  duration: 4,
  description: '升级前全量快照',
  includeSettings: true,
  includeDevices: true,
  includeDatabase: true,
  includeFiles: true,
  compressionType: 'gzip',
  deviceCount: 12,
  configFileCount: 8,
}

const legacyJsonRecord: BackupRecord = {
  id: 'bk-legacy',
  fileName: 'settings_backup_20260101_020000.json',
  filePath: 'settings_backup_20260101_020000.json',
  fileSize: 4096,
  backupType: 'auto',
  status: 'success',
  createdAt: '2026-01-01T02:00:00Z',
  createdBy: 'system',
  duration: 1,
}

const diskUsage = {
  used: 24576,
  total: 1024 * 1024,
  percentage: 2.3,
}

describe('BackupManagement 全套升级交互工作流', () => {
  beforeEach(() => {
    jest.clearAllMocks()
  })

  it('策略区可切换设备列表与设备配置文件开关，并将保留天数约束在 1~365', async () => {
    const user = userEvent.setup()
    const onChange = jest.fn()

    render(<BackupConfigSection data={baseConfig} onChange={onChange} />)

    await user.click(screen.getByRole('switch', { name: '包含设备列表' }))
    expect(onChange).toHaveBeenCalledWith('includeDevices', false)

    await user.click(screen.getByRole('switch', { name: '包含设备配置文件' }))
    expect(onChange).toHaveBeenCalledWith('includeFiles', false)

    const retentionInput = screen.getByDisplayValue('30') as HTMLInputElement
    fireEvent.change(retentionInput, { target: { value: '' } })
    expect(onChange).toHaveBeenCalledWith('retentionDays', 1)

    fireEvent.change(retentionInput, { target: { value: '999' } })
    expect(onChange).toHaveBeenCalledWith('retentionDays', 365)
  })

  it('创建与删除进行中不应无故禁用策略保存按钮', async () => {
    mockedApi.getBackupManagement.mockResolvedValue({
      config: baseConfig,
      backups: [fullRecord],
      totalCount: 1,
      diskUsage,
    })

    let resolveCreate: (() => void) | undefined
    mockedApi.createBackup.mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveCreate = () => resolve(fullRecord)
        })
    )

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    const user = userEvent.setup()
    render(
      <QueryClientProvider client={queryClient}>
        <SettingsShellProvider activeTabKey="backup">
          <BackupManagement />
        </SettingsShellProvider>
      </QueryClientProvider>
    )

    await waitFor(() => {
      expect(screen.getByText('settings_backup_20261201_120000.tar.gz')).toBeInTheDocument()
    })

    // 触发配置脏状态
    await user.click(screen.getByRole('switch', { name: '包含设备列表' }))
    const saveButton = screen.getByRole('button', { name: '保存整页更改' })
    expect(saveButton).toBeEnabled()

    // 打开创建弹窗并提交，进入 creating 挂起态
    await user.click(screen.getByRole('button', { name: '手动备份' }))
    await user.click(screen.getByRole('button', { name: '确认创建' }))

    await waitFor(() => {
      expect(mockedApi.createBackup).toHaveBeenCalled()
    })
    expect(screen.getByRole('button', { name: '保存整页更改', hidden: true })).toBeEnabled()

    await act(async () => {
      resolveCreate?.()
    })

    await waitFor(() => {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    })
    expect(screen.getByRole('button', { name: '保存整页更改' })).toBeEnabled()
  })

  it('支持手动备份弹窗参数定制、模块徽章展示、独立下载/校验与清理过期', async () => {
    const user = userEvent.setup()
    const onCreateBackup = jest.fn().mockResolvedValue(fullRecord)
    const onValidateBackup = jest.fn().mockResolvedValue({ valid: true, issues: [] })
    const onCleanupExpired = jest.fn().mockResolvedValue({ deletedCount: 2, freedBytes: 2048 })

    let resolveDownload: (() => void) | undefined
    const onDownloadBackup = jest.fn().mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          resolveDownload = resolve
        })
    )

    render(
      <BackupHistorySection
        config={baseConfig}
        backups={[fullRecord, legacyJsonRecord]}
        totalCount={2}
        diskUsage={diskUsage}
        isCreating={false}
        isDeleting={false}
        onCreateBackup={onCreateBackup}
        onDownloadBackup={onDownloadBackup}
        onValidateBackup={onValidateBackup}
        onRestoreBackup={jest.fn()}
        onDeleteBackup={jest.fn()}
        onCleanupExpired={onCleanupExpired}
      />
    )

    // 徽章与备注展示
    expect(screen.getByText('升级前全量快照')).toBeInTheDocument()
    expect(screen.getByText('设备列表 12 台')).toBeInTheDocument()
    expect(screen.getByText('设备配置 8 份')).toBeInTheDocument()
    expect(screen.getByText('账号快照')).toBeInTheDocument()
    expect(screen.getByText('GZIP')).toBeInTheDocument()

    // 手动备份弹窗
    await user.click(screen.getByRole('button', { name: '手动备份' }))
    expect(screen.getByRole('dialog')).toBeInTheDocument()

    const descInput = screen.getByLabelText('备份备注')
    await user.type(descInput, '变更前基线')
    await user.click(screen.getByLabelText('包含数据库'))
    await user.click(screen.getByRole('button', { name: '确认创建' }))

    await waitFor(() => {
      expect(onCreateBackup).toHaveBeenCalledWith({
        includeDevices: true,
        includeFiles: true,
        includeDatabase: false,
        description: '变更前基线',
      })
    })

    // 校验按钮
    await user.click(screen.getByLabelText(`校验备份 ${fullRecord.fileName}`))
    await waitFor(() => {
      expect(onValidateBackup).toHaveBeenCalledWith('bk-1')
      expect(toast.success).toHaveBeenCalled()
    })

    // 清理过期按钮
    await user.click(screen.getByRole('button', { name: '清理过期' }))
    await waitFor(() => {
      expect(onCleanupExpired).toHaveBeenCalled()
      expect(toast.success).toHaveBeenCalled()
    })

    // 独立下载状态防连击（仅当前行禁用）
    const downloadBtn1 = screen.getByLabelText(`下载备份 ${fullRecord.fileName}`)
    const downloadBtn2 = screen.getByLabelText(`下载备份 ${legacyJsonRecord.fileName}`)
    await user.click(downloadBtn1)
    expect(downloadBtn1).toBeDisabled()
    expect(downloadBtn2).toBeEnabled()

    await act(async () => {
      resolveDownload?.()
    })
  })

  it('恢复弹窗按备份内容动态启用/禁用模块，且至少勾选一项才能提交', async () => {
    const user = userEvent.setup()
    const onRestoreBackup = jest.fn().mockResolvedValue({ success: true, message: 'ok' })

    const devicesOnlyRecord: BackupRecord = {
      ...fullRecord,
      id: 'bk-dev-only',
      fileName: 'devices_only.tar.gz',
      includeFiles: false,
      configFileCount: 0,
    }

    render(
      <BackupHistorySection
        config={baseConfig}
        backups={[devicesOnlyRecord]}
        totalCount={1}
        diskUsage={diskUsage}
        isCreating={false}
        isDeleting={false}
        onCreateBackup={jest.fn()}
        onDownloadBackup={jest.fn()}
        onRestoreBackup={onRestoreBackup}
        onDeleteBackup={jest.fn()}
      />
    )

    await user.click(screen.getByLabelText(`恢复备份 ${devicesOnlyRecord.fileName}`))
    expect(screen.getByRole('dialog')).toBeInTheDocument()

    const settingsCheckbox = screen.getByLabelText(/恢复系统配置/)
    const devicesCheckbox = screen.getByLabelText(/恢复设备列表与分组/)
    const filesCheckbox = screen.getByLabelText(/恢复网络设备配置文件/)

    expect(settingsCheckbox).toBeChecked()
    expect(devicesCheckbox).toBeChecked()
    expect(filesCheckbox).toBeDisabled()
    expect(screen.getByText(/该备份未包含/)).toBeInTheDocument()

    // 全部取消勾选后确认按钮禁用
    await user.click(settingsCheckbox)
    await user.click(devicesCheckbox)
    expect(screen.getByRole('button', { name: '确认恢复' })).toBeDisabled()

    // 重新勾选设备列表并提交
    await user.click(devicesCheckbox)
    expect(screen.getByRole('button', { name: '确认恢复' })).toBeEnabled()
    await user.click(screen.getByRole('button', { name: '确认恢复' }))

    await waitFor(() => {
      expect(onRestoreBackup).toHaveBeenCalledWith({
        backupId: 'bk-dev-only',
        restoreSettings: false,
        restoreDevices: true,
        restoreFiles: false,
      })
    })
  })

  it('useBackupManagement 保留 includeFiles=true，并在恢复后刷新缓存与展示摘要/警告 Toast', async () => {
    mockedApi.getBackupManagement.mockResolvedValue({
      config: baseConfig,
      backups: [fullRecord],
      totalCount: 1,
      diskUsage,
    })
    mockedApi.restoreBackup.mockResolvedValue({
      success: true,
      message: '备份恢复完成',
      summary: {
        restoredSettings: 5,
        createdDevices: 2,
        updatedDevices: 10,
        restoredGroups: 3,
        credentialsSkipped: 1,
        restoredConfigFiles: 8,
        warnings: ['1 台设备因加密密钥不一致跳过凭据恢复，已保留原凭据'],
      },
    })

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    const invalidateSpy = jest.spyOn(queryClient, 'invalidateQueries')

    const wrapper = ({ children }: { children: React.ReactNode }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    )

    const { result } = renderHook(() => useBackupManagement(), { wrapper })

    await waitFor(() => {
      expect(result.current.config.includeFiles).toBe(true)
      expect(result.current.config.includeDevices).toBe(true)
    })

    await act(async () => {
      await result.current.restoreBackup({
        backupId: 'bk-1',
        restoreSettings: true,
        restoreDevices: true,
        restoreFiles: true,
      })
    })

    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['backupManagement'] })
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['devices'] })
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['device-groups'] })
    expect(toast.success).toHaveBeenCalled()
    expect(toast).toHaveBeenCalledWith(
      expect.stringContaining('跳过凭据'),
      expect.objectContaining({ icon: '⚠️' })
    )
  })
})
