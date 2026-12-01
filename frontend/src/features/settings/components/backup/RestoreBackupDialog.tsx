'use client'

import { useEffect, useState } from 'react'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Label } from '@/components/ui/label'
import { AlertTriangle } from 'lucide-react'
import type { BackupRecord, RestoreBackupRequest } from '@/features/settings/types/backup.types'

interface RestoreBackupDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  record: BackupRecord | null
  isSubmitting: boolean
  onConfirm: (request: RestoreBackupRequest) => Promise<void>
}

export function RestoreBackupDialog({
  open,
  onOpenChange,
  record,
  isSubmitting,
  onConfirm,
}: RestoreBackupDialogProps) {
  const canRestoreSettings = record?.includeSettings ?? true
  const canRestoreDevices = Boolean(record?.includeDevices)
  const canRestoreFiles = Boolean(record?.includeFiles)

  const [restoreSettings, setRestoreSettings] = useState(true)
  const [restoreDevices, setRestoreDevices] = useState(false)
  const [restoreFiles, setRestoreFiles] = useState(false)

  useEffect(() => {
    if (open && record) {
      setRestoreSettings(record.includeSettings ?? true)
      setRestoreDevices(Boolean(record.includeDevices))
      setRestoreFiles(Boolean(record.includeFiles))
    }
  }, [open, record])

  const hasSelection = restoreSettings || restoreDevices || restoreFiles

  const handleSubmit = async () => {
    if (!record || !hasSelection) return
    await onConfirm({
      backupId: record.id,
      restoreSettings,
      restoreDevices,
      restoreFiles,
    })
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>确认恢复备份？</DialogTitle>
          <DialogDescription>
            {record ? `备份文件：${record.fileName}` : '请选择要恢复的模块'}
          </DialogDescription>
        </DialogHeader>

        {record?.description && (
          <div className="rounded-md border border-border bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
            备注：{record.description}
          </div>
        )}

        <div className="flex items-start gap-2 rounded-md border border-destructive/30 bg-destructive/10 p-3 text-xs text-foreground">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-destructive" />
          <span>所选模块的当前数据将被备份内容覆盖（跨密钥恢复设备时将保留原库有效凭据）。</span>
        </div>

        <div className="space-y-3 rounded-md border border-border bg-card p-3">
          <div className="flex items-start gap-2.5">
            <Checkbox
              id="restore-settings"
              checked={restoreSettings}
              onCheckedChange={setRestoreSettings}
              disabled={!canRestoreSettings || isSubmitting}
            />
            <div className="grid gap-0.5 leading-none">
              <Label htmlFor="restore-settings" className="text-sm font-medium text-foreground cursor-pointer">
                恢复系统配置
              </Label>
              <p className="text-xs text-muted-foreground">
                {canRestoreSettings ? '还原全局系统设置（settings）' : '该备份未包含'}
              </p>
            </div>
          </div>

          <div className="flex items-start gap-2.5">
            <Checkbox
              id="restore-devices"
              checked={restoreDevices}
              onCheckedChange={setRestoreDevices}
              disabled={!canRestoreDevices || isSubmitting}
            />
            <div className="grid gap-0.5 leading-none">
              <Label
                htmlFor="restore-devices"
                className={`text-sm font-medium cursor-pointer ${
                  canRestoreDevices ? 'text-foreground' : 'text-muted-foreground'
                }`}
              >
                恢复设备列表与分组
              </Label>
              <p className="text-xs text-muted-foreground">
                {canRestoreDevices
                  ? typeof record?.deviceCount === 'number'
                    ? `按 IP 幂等恢复设备台账与分组（共 ${record.deviceCount} 台）`
                    : '按 IP 幂等恢复设备台账与分级分组树'
                  : '该备份未包含'}
              </p>
            </div>
          </div>

          <div className="flex items-start gap-2.5">
            <Checkbox
              id="restore-files"
              checked={restoreFiles}
              onCheckedChange={setRestoreFiles}
              disabled={!canRestoreFiles || isSubmitting}
            />
            <div className="grid gap-0.5 leading-none">
              <Label
                htmlFor="restore-files"
                className={`text-sm font-medium cursor-pointer ${
                  canRestoreFiles ? 'text-foreground' : 'text-muted-foreground'
                }`}
              >
                恢复网络设备配置文件
              </Label>
              <p className="text-xs text-muted-foreground">
                {canRestoreFiles
                  ? typeof record?.configFileCount === 'number'
                    ? `还原 device_configs/ 配置快照（共 ${record.configFileCount} 份）`
                    : '还原 device_configs/ 网络设备配置文件'
                  : '该备份未包含'}
              </p>
            </div>
          </div>
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
            disabled={isSubmitting}
          >
            取消
          </Button>
          <Button
            type="button"
            variant="destructive"
            onClick={() => void handleSubmit()}
            loading={isSubmitting}
            disabled={!record || !hasSelection || isSubmitting}
          >
            确认恢复
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
