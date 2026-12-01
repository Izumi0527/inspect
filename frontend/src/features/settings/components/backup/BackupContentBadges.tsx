'use client'

import { Badge } from '@/components/ui/badge'
import type { BackupRecord } from '@/features/settings/types/backup.types'

interface BackupContentBadgesProps {
  record: BackupRecord
}

export function BackupContentBadges({ record }: BackupContentBadgesProps) {
  const hasSettings = record.includeSettings ?? true
  const hasDevices = Boolean(record.includeDevices)
  const hasFiles = Boolean(record.includeFiles)
  const hasDatabase = Boolean(record.includeDatabase)
  const isGzip =
    record.compressionType === 'gzip' || record.fileName.toLowerCase().endsWith('.tar.gz')

  const deviceLabel =
    typeof record.deviceCount === 'number' && record.deviceCount > 0
      ? `设备列表 ${record.deviceCount} 台`
      : '设备列表'

  const fileLabel =
    typeof record.configFileCount === 'number' && record.configFileCount > 0
      ? `设备配置 ${record.configFileCount} 份`
      : '设备配置'

  return (
    <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
      {hasSettings && (
        <Badge variant="outline" className="text-[11px] font-normal border-border text-muted-foreground">
          系统配置
        </Badge>
      )}
      {hasDevices && (
        <Badge variant="secondary" className="text-[11px] font-normal">
          {deviceLabel}
        </Badge>
      )}
      {hasFiles && (
        <Badge variant="secondary" className="text-[11px] font-normal">
          {fileLabel}
        </Badge>
      )}
      {hasDatabase && (
        <Badge variant="outline" className="text-[11px] font-normal border-border text-muted-foreground">
          账号快照
        </Badge>
      )}
      {isGzip && (
        <Badge variant="outline" className="text-[11px] font-mono border-border text-muted-foreground">
          GZIP
        </Badge>
      )}
    </div>
  )
}
