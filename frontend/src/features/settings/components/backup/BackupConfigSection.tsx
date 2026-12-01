'use client'

import { SectionHeader } from '@/features/settings/components/shared/SectionHeader'
import { ConfigItem } from '@/features/settings/components/shared/ConfigItem'
import { ConfigInput } from '@/features/settings/components/shared/ConfigInput'
import { ConfigSwitch } from '@/features/settings/components/shared/ConfigSwitch'
import { ConfigSelect } from '@/features/settings/components/shared/ConfigSelect'
import { Button } from '@/components/ui/button'
import { RotateCcw, Save, Settings } from 'lucide-react'
import type { BackupConfig } from '@/features/settings/types/backup.types'

interface BackupActionProps {
  isDirty: boolean
  isSaving: boolean
  onSave: () => void
  onReset: () => void
}

interface Props {
  data: BackupConfig
  onChange: <K extends keyof BackupConfig>(field: K, value: BackupConfig[K]) => void
  actions?: BackupActionProps
}

const MIN_RETENTION_DAYS = 1
const MAX_RETENTION_DAYS = 365

const frequencyOptions = [
  { value: 'daily', label: '每天' },
  { value: 'weekly', label: '每周' },
  { value: 'monthly', label: '每月' },
]

export function BackupConfigSection({ data, onChange, actions }: Props) {
  const handleRetentionDaysChange = (raw: string) => {
    if (raw.trim() === '') {
      onChange('retentionDays', MIN_RETENTION_DAYS)
      return
    }
    const parsed = Number.parseInt(raw, 10)
    if (Number.isNaN(parsed)) return
    const clamped = Math.min(MAX_RETENTION_DAYS, Math.max(MIN_RETENTION_DAYS, parsed))
    onChange('retentionDays', clamped)
  }

  const safeRetentionDays = Number.isFinite(data.retentionDays)
    ? Math.min(MAX_RETENTION_DAYS, Math.max(MIN_RETENTION_DAYS, data.retentionDays))
    : MIN_RETENTION_DAYS

  return (
    <section aria-label="备份策略配置" className="rounded-lg border border-border bg-card p-4">
      <SectionHeader
        title="备份策略配置"
        icon={Settings}
        actions={
          actions ? (
            <div role="group" aria-label="备份策略操作" className="flex flex-wrap items-center gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={actions.onReset}
                disabled={!actions.isDirty || actions.isSaving}
              >
                <RotateCcw className="w-4 h-4 mr-2" />
                重置整页更改
              </Button>
              <Button
                type="button"
                onClick={actions.onSave}
                disabled={!actions.isDirty || actions.isSaving}
              >
                <Save className="w-4 h-4 mr-2" />
                {actions.isSaving ? '保存中...' : '保存整页更改'}
              </Button>
            </div>
          ) : null
        }
      />

      <div className="mt-6 space-y-4">
        <ConfigItem label="启用自动备份">
          <ConfigSwitch
            checked={data.autoBackupEnabled}
            onCheckedChange={(checked) => onChange('autoBackupEnabled', checked)}
          />
        </ConfigItem>

        {data.autoBackupEnabled && (
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
            <ConfigItem label="备份频率" required>
              <ConfigSelect
                value={data.backupFrequency}
                onChange={(value) => onChange('backupFrequency', value as BackupConfig['backupFrequency'])}
                options={frequencyOptions}
              />
            </ConfigItem>

            <ConfigItem
              label="备份时间"
              description="每日备份的执行时间（HH:mm）"
              required
            >
              <ConfigInput
                type="time"
                value={data.backupTime}
                onChange={(value) => onChange('backupTime', value)}
                className="w-full"
              />
            </ConfigItem>
          </div>
        )}

        <div className="pt-4 border-t border-border space-y-4">
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
            <ConfigItem
              label="备份保留天数"
              description="自动删除超过此天数的旧备份（1-365天）"
              required
            >
              <ConfigInput
                type="number"
                value={safeRetentionDays}
                onChange={handleRetentionDaysChange}
                min={MIN_RETENTION_DAYS}
                max={MAX_RETENTION_DAYS}
                className="w-full"
              />
            </ConfigItem>

            <ConfigItem
              label="备份存储路径"
              description="备份文件的存储位置（绝对路径）"
              required
            >
              <ConfigInput
                type="text"
                value={data.backupPath}
                onChange={(value) => onChange('backupPath', value)}
                placeholder="/data/backups"
                className="w-full"
              />
            </ConfigItem>
          </div>
        </div>

        <div className="pt-4 border-t border-border space-y-3">
          <div className="text-sm font-medium text-foreground/90">备份内容</div>

          <div className="bg-muted/40 border border-border rounded-md p-3">
            <p className="text-xs text-muted-foreground">
              系统配置（settings）始终包含在备份中。可按需勾选设备台账、设备配置文件与账号权限快照。
            </p>
          </div>

          <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
            <ConfigItem
              label="包含设备列表"
              description="设备台账与分组树"
            >
              <ConfigSwitch
                checked={data.includeDevices ?? true}
                onCheckedChange={(checked) => onChange('includeDevices', checked)}
              />
            </ConfigItem>

            <ConfigItem
              label="包含设备配置文件"
              description="device_configs/ 网络设备配置"
            >
              <ConfigSwitch
                checked={data.includeFiles}
                onCheckedChange={(checked) => onChange('includeFiles', checked)}
              />
            </ConfigItem>

            <ConfigItem
              label="包含数据库"
              description="账号与角色权限快照"
            >
              <ConfigSwitch
                checked={data.includeDatabase}
                onCheckedChange={(checked) => onChange('includeDatabase', checked)}
              />
            </ConfigItem>
          </div>
        </div>

        <div className="pt-4 border-t border-border">
          <ConfigItem
            label="压缩备份文件"
            description="启用后输出 .tar.gz 归档（含设备配置时自动打包压缩）"
          >
            <ConfigSwitch
              checked={data.compressBackup}
              onCheckedChange={(checked) => onChange('compressBackup', checked)}
            />
          </ConfigItem>
        </div>
      </div>
    </section>
  )
}
