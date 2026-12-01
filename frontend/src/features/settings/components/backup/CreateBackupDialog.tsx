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
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import type { BackupConfig, CreateBackupRequest } from '@/features/settings/types/backup.types'

interface CreateBackupDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  defaultConfig: Pick<BackupConfig, 'includeDevices' | 'includeFiles' | 'includeDatabase'>
  isSubmitting: boolean
  onConfirm: (request: CreateBackupRequest) => Promise<void>
}

export function CreateBackupDialog({
  open,
  onOpenChange,
  defaultConfig,
  isSubmitting,
  onConfirm,
}: CreateBackupDialogProps) {
  const [includeDevices, setIncludeDevices] = useState(defaultConfig.includeDevices ?? true)
  const [includeFiles, setIncludeFiles] = useState(defaultConfig.includeFiles ?? false)
  const [includeDatabase, setIncludeDatabase] = useState(defaultConfig.includeDatabase ?? true)
  const [description, setDescription] = useState('')

  useEffect(() => {
    if (open) {
      setIncludeDevices(defaultConfig.includeDevices ?? true)
      setIncludeFiles(defaultConfig.includeFiles ?? false)
      setIncludeDatabase(defaultConfig.includeDatabase ?? true)
      setDescription('')
    }
  }, [open, defaultConfig.includeDevices, defaultConfig.includeFiles, defaultConfig.includeDatabase])

  const handleSubmit = async () => {
    const trimmed = description.trim()
    await onConfirm({
      includeDevices,
      includeFiles,
      includeDatabase,
      description: trimmed ? trimmed : undefined,
    })
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>创建手动备份</DialogTitle>
          <DialogDescription>
            选择本次备份包含的模块，系统配置（settings）默认始终包含。
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4 py-2">
          <div className="space-y-3 rounded-md border border-border bg-muted/40 p-3">
            <div className="flex items-start gap-2.5">
              <Checkbox
                id="create-backup-devices"
                checked={includeDevices}
                onCheckedChange={setIncludeDevices}
                disabled={isSubmitting}
              />
              <div className="grid gap-0.5 leading-none">
                <Label htmlFor="create-backup-devices" className="text-sm font-medium text-foreground cursor-pointer">
                  包含设备列表
                </Label>
                <p className="text-xs text-muted-foreground">
                  导出设备台账与分级分组树（凭据以密文保存）
                </p>
              </div>
            </div>

            <div className="flex items-start gap-2.5">
              <Checkbox
                id="create-backup-files"
                checked={includeFiles}
                onCheckedChange={setIncludeFiles}
                disabled={isSubmitting}
              />
              <div className="grid gap-0.5 leading-none">
                <Label htmlFor="create-backup-files" className="text-sm font-medium text-foreground cursor-pointer">
                  包含网络设备配置文件
                </Label>
                <p className="text-xs text-muted-foreground">
                  打包 device_configs/ 目录下的设备配置快照
                </p>
              </div>
            </div>

            <div className="flex items-start gap-2.5">
              <Checkbox
                id="create-backup-database"
                checked={includeDatabase}
                onCheckedChange={setIncludeDatabase}
                disabled={isSubmitting}
              />
              <div className="grid gap-0.5 leading-none">
                <Label htmlFor="create-backup-database" className="text-sm font-medium text-foreground cursor-pointer">
                  包含数据库
                </Label>
                <p className="text-xs text-muted-foreground">
                  导出用户账号与角色权限快照
                </p>
              </div>
            </div>
          </div>

          <div className="space-y-1.5">
            <Label htmlFor="create-backup-description" className="text-sm font-medium text-foreground">
              备份备注
            </Label>
            <Input
              id="create-backup-description"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="可选，例如：版本升级前基线备份"
              maxLength={200}
              disabled={isSubmitting}
            />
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
            onClick={() => void handleSubmit()}
            loading={isSubmitting}
            disabled={isSubmitting}
          >
            确认创建
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
